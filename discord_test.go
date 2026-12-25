package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDiscordConfig(t *testing.T) {
	const good = "https://discord.com/api/webhooks/123456789012345678/abcdefghijklmnopqrstuvwxyz_ABCDEF-123"
	env := func(values map[string]string) func(string) string {
		return func(key string) string { return values[key] }
	}
	for _, test := range []struct {
		name   string
		values map[string]string
		ok     bool
	}{
		{"unset", map[string]string{}, true},
		{"valid", map[string]string{"DISCORD_WEBHOOK_URL": good, "DISCORD_DATA_DIR": "/data"}, true},
		{"canary host, trailing slash", map[string]string{"DISCORD_WEBHOOK_URL": strings.Replace(good, "discord.com", "canary.discord.com", 1) + "/", "PUSH_DATA_DIR": "/data"}, true},
		{"legacy host", map[string]string{"DISCORD_WEBHOOK_URL": strings.Replace(good, "discord.com", "discordapp.com", 1), "ACTIVITY_DATA_DIR": "/data"}, true},
		{"not discord", map[string]string{"DISCORD_WEBHOOK_URL": "https://example.com/api/webhooks/123456789012345678/abcdefghijklmnopqrstuvwxyz", "DISCORD_DATA_DIR": "/data"}, false},
		{"http", map[string]string{"DISCORD_WEBHOOK_URL": strings.Replace(good, "https", "http", 1), "DISCORD_DATA_DIR": "/data"}, false},
		{"query", map[string]string{"DISCORD_WEBHOOK_URL": good + "?wait=true", "DISCORD_DATA_DIR": "/data"}, false},
		{"no data dir", map[string]string{"DISCORD_WEBHOOK_URL": good}, false},
		{"role not numeric", map[string]string{"DISCORD_WEBHOOK_URL": good, "DISCORD_DATA_DIR": "/data", "DISCORD_MENTION_ROLE_ID": "@everyone"}, false},
		{"interval too short", map[string]string{"DISCORD_WEBHOOK_URL": good, "DISCORD_DATA_DIR": "/data", "DISCORD_STATUS_INTERVAL": "10"}, false},
	} {
		config, err := loadDiscordConfig(env(test.values))
		if (err == nil) != test.ok {
			t.Errorf("%s: err = %v, want ok %t", test.name, err, test.ok)
		}
		if err == nil && config != nil && (config.interval != time.Minute || config.dataDir != "/data") {
			t.Errorf("%s: interval %s, dir %q, want 1m and /data", test.name, config.interval, config.dataDir)
		}
	}
	if strings.Contains(redactedDiscordWebhook("123456789012345678"), "abcdefghij") {
		t.Fatal("redacted webhook shows the token")
	}
}

// fakeDiscord records webhook requests and answers them like Discord.
type fakeDiscord struct {
	mu       sync.Mutex
	requests []fakeDiscordRequest
	answer   func(method, path string, count int) (int, string)
	server   *httptest.Server
}

type fakeDiscordRequest struct {
	Method, Path, Query string
	Body                discordMessage
}

func newFakeDiscord(t *testing.T, answer func(method, path string, count int) (int, string)) (*fakeDiscord, *discordClient) {
	fake := &fakeDiscord{answer: answer}
	fake.server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		raw, _ := io.ReadAll(request.Body)
		var body discordMessage
		_ = json.Unmarshal(raw, &body)
		fake.mu.Lock()
		fake.requests = append(fake.requests, fakeDiscordRequest{request.Method, request.URL.Path, request.URL.RawQuery, body})
		count := len(fake.requests)
		fake.mu.Unlock()
		code, reply := fake.answer(request.Method, request.URL.Path, count)
		writer.WriteHeader(code)
		_, _ = io.WriteString(writer, reply)
	}))
	t.Cleanup(fake.server.Close)
	client := newDiscordClient(fake.server.URL+"/api/webhooks/1/token", "1", "")
	client.wait = func(context.Context, time.Duration) error { return nil }
	return fake, client
}

func (fake *fakeDiscord) all() []fakeDiscordRequest {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	return append([]fakeDiscordRequest(nil), fake.requests...)
}

func TestDiscordAlerts(t *testing.T) {
	fake, client := newFakeDiscord(t, func(string, string, int) (int, string) { return http.StatusOK, `{"id":"1"}` })
	ctx := context.Background()
	down, mention := discordServiceDown("Silo", 61*time.Second)
	if _, err := client.sendAlert(ctx, pushMessage{Discord: down, Mention: mention}); err != nil {
		t.Fatal(err)
	}
	client.roleID = "987654321"
	if _, err := client.sendAlert(ctx, pushMessage{Discord: down, Mention: mention}); err != nil {
		t.Fatal(err)
	}
	playing := discordSessions("Playback", "Silo", []notificationSession{{MediaType: "movie", Title: "@everyone *Heat*"}})
	if _, err := client.sendAlert(ctx, pushMessage{Discord: playing}); err != nil {
		t.Fatal(err)
	}
	requests := fake.all()
	if len(requests) != 3 || requests[0].Query != "wait=true" {
		t.Fatalf("requests = %+v, want 3 POSTs with wait=true", requests)
	}
	if body := requests[0].Body; body.Content != "🔴 **Silo is unavailable** — no response for 61 s." || body.AllowedMentions.Parse == nil || len(body.AllowedMentions.Parse) != 0 || len(body.AllowedMentions.Roles) != 0 {
		t.Fatalf("outage without a role = %+v", body)
	}
	if body := requests[1].Body; !strings.HasPrefix(body.Content, "<@&987654321> 🔴") || len(body.AllowedMentions.Roles) != 1 || body.AllowedMentions.Roles[0] != "987654321" {
		t.Fatalf("outage with a role = %+v, want the role mentioned and allowed", body)
	}
	if body := requests[2].Body; len(body.AllowedMentions.Roles) != 0 || len(body.AllowedMentions.Parse) != 0 || !strings.Contains(body.Content, `@everyone \*Heat\*`) {
		t.Fatalf("playback = %+v, want no mentions allowed and the title escaped", body)
	}
}

func TestDiscordRetriesRateLimitOnce(t *testing.T) {
	fake, client := newFakeDiscord(t, func(_ string, _ string, count int) (int, string) {
		return http.StatusTooManyRequests, `{"retry_after": 1.5}`
	})
	var waited []time.Duration
	client.wait = func(_ context.Context, d time.Duration) error { waited = append(waited, d); return nil }
	status, err := client.sendAlert(context.Background(), pushMessage{Discord: "x"})
	if err != nil || status != http.StatusTooManyRequests || len(fake.all()) != 2 || len(waited) != 1 || waited[0] != 1500*time.Millisecond {
		t.Fatalf("status %d, err %v, %d requests, waited %v; want one retry after 1.5 s, then give up", status, err, len(fake.all()), waited)
	}
}

func TestDiscordDestination(t *testing.T) {
	directory := t.TempDir()
	fake, client := newFakeDiscord(t, func(string, string, int) (int, string) { return http.StatusNotFound, `{"message":"Unknown Webhook"}` })
	service, err := newNotificationService(directory, "", client)
	if err != nil {
		t.Fatal(err)
	}
	device := service.store.Devices[discordDeviceID]
	if service.push || device == nil || device.Kind != "discord" || device.Rules != discordDefaultRules() || device.Rules.Threshold != 90 || device.Rules.Minutes != 5 || device.Rules.Playback {
		t.Fatalf("push %t, discord device %+v; want push off and the Discord defaults", service.push, device)
	}

	// A deleted webhook (404) keeps the destination.
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { service.deliver(ctx); close(done) }()
	service.enqueue(discordDeviceID, pushMessage{Discord: discordTestText})
	for deadline := time.Now().Add(5 * time.Second); len(fake.all()) == 0 && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	if len(fake.all()) != 1 || service.store.Devices[discordDeviceID] == nil {
		t.Fatalf("%d requests, device %v; want one delivery and the device kept", len(fake.all()), service.store.Devices[discordDeviceID])
	}

	// Details never apply to Discord, even if the stored rules say so.
	service.store.Devices[discordDeviceID].Rules.Details = true
	if err := service.save(); err != nil {
		t.Fatal(err)
	}
	reloaded, err := newNotificationService(directory, "", client)
	if err != nil || reloaded.store.Devices[discordDeviceID].Rules.Details {
		t.Fatalf("err %v; details survived a reload", err)
	}
	// Unsetting DISCORD_WEBHOOK_URL drops the destination.
	if dropped, err := newNotificationService(directory, "", nil); err != nil || dropped.store.Devices[discordDeviceID] != nil {
		t.Fatalf("err %v; the Discord device survived without a webhook", err)
	}
}

func TestDiscordSettingsNeverEnableDetails(t *testing.T) {
	_, client := newFakeDiscord(t, func(string, string, int) (int, string) { return http.StatusOK, `{"id":"1"}` })
	service, err := newNotificationService(t.TempDir(), "", client)
	if err != nil {
		t.Fatal(err)
	}
	status, err := newDiscordStatus(&application{}, client, time.Minute, t.TempDir(), []string{"Silo"})
	if err != nil {
		t.Fatal(err)
	}
	app := &application{notifications: service, discordStatus: status}
	rules := discordDefaultRules()
	rules.Details, rules.Playback = true, true
	body, _ := json.Marshal(map[string]any{"action": "save", "rules": rules})
	request := httptest.NewRequest(http.MethodPost, "http://scope.test/api/notifications/discord", strings.NewReader(string(body)))
	request.Header.Set("Origin", "http://scope.test")
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Siloscope-Settings", "1")
	recorder := httptest.NewRecorder()
	app.discordSettingsJSON(recorder, request)
	saved := service.store.Devices[discordDeviceID].Rules
	if recorder.Code != http.StatusOK || saved.Details || !saved.Playback {
		t.Fatalf("status %d, rules %+v; want saved with playback on and details off", recorder.Code, saved)
	}
	if strings.Contains(recorder.Body.String(), "webhooks") || strings.Contains(recorder.Body.String(), "token") {
		t.Fatalf("settings response exposes the webhook: %s", recorder.Body)
	}
}

func TestDiscordOutageAlerts(t *testing.T) {
	_, client := newFakeDiscord(t, func(string, string, int) (int, string) { return http.StatusOK, `{}` })
	service, err := newNotificationService(t.TempDir(), "", client)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	healthy, unhealthy := true, false
	queued := func() []pushMessage {
		var messages []pushMessage
		for {
			select {
			case delivery := <-service.queue:
				messages = append(messages, delivery.Message)
			default:
				return messages
			}
		}
	}
	// A restart that takes 110 seconds raises nothing.
	service.observeService("Silo", "Silo", &healthy, start)
	for at := 10 * time.Second; at <= 2*time.Minute; at += 10 * time.Second {
		service.observeService("Silo", "Silo", &unhealthy, start.Add(at))
	}
	service.observeService("Silo", "Silo", &healthy, start.Add(130*time.Second))
	if messages := queued(); len(messages) != 0 {
		t.Fatalf("an outage under 2 minutes queued %+v", messages)
	}
	// A real outage: down after two minutes, back four minutes after it began.
	for at := 140 * time.Second; at <= 6*time.Minute+20*time.Second; at += 10 * time.Second {
		service.observeService("Silo", "Silo", &unhealthy, start.Add(at))
	}
	service.observeService("Silo", "Silo", &healthy, start.Add(6*time.Minute+20*time.Second))
	messages := queued()
	if len(messages) != 2 || !messages[0].Mention || !strings.HasPrefix(messages[0].Discord, "🔴 **Silo is unavailable**") ||
		!messages[1].Mention || messages[1].Discord != "🟢 **Silo is back** — down for 4 min." {
		t.Fatalf("messages = %+v, want 🔴 then 🟢 down for 4 min, both mentioning", messages)
	}
	if messages[0].Title != "Service unavailable" || messages[1].Body != "Silo is available again." {
		t.Fatalf("push copy changed: %+v", messages)
	}
}

func TestDiscordStatusCard(t *testing.T) {
	var mu sync.Mutex
	patchStatus := http.StatusOK
	posts := 0
	fake, client := newFakeDiscord(t, func(method, _ string, _ int) (int, string) {
		mu.Lock()
		defer mu.Unlock()
		if method == http.MethodPost {
			posts++
			return http.StatusOK, `{"id":"card-` + string(rune('0'+posts)) + `"}`
		}
		return patchStatus, `{}`
	})
	directory := t.TempDir()
	app := &application{}
	status, err := newDiscordStatus(app, client, time.Minute, directory, []string{"Silo"})
	if err != nil {
		t.Fatal(err)
	}
	app.discordStatus = status
	ctx := context.Background()
	start := time.Now()
	status.observe("Silo", true, nil, start)

	status.tick(ctx, start)
	status.tick(ctx, start.Add(time.Minute)) // every tick edits, moving "As of"
	status.observe("Silo", true, []notificationSession{{SessionID: "a", MediaType: "movie", Title: "Heat"}}, start.Add(90*time.Second))
	status.tick(ctx, start.Add(2*time.Minute)) // changed: PATCH
	mu.Lock()
	patchStatus = http.StatusNotFound
	mu.Unlock()
	status.observe("Silo", true, nil, start.Add(150*time.Second))
	status.tick(ctx, start.Add(3*time.Minute)) // deleted: PATCH 404, then POST

	requests := fake.all()
	methods := make([]string, 0, len(requests))
	for _, request := range requests {
		methods = append(methods, request.Method+" "+strings.TrimPrefix(request.Path, "/api/webhooks/1/token"))
	}
	want := "POST |PATCH /messages/card-1|PATCH /messages/card-1|PATCH /messages/card-1|POST "
	if got := strings.Join(methods, "|"); got != want {
		t.Fatalf("requests = %q, want %q", got, want)
	}
	raw, _ := os.ReadFile(filepath.Join(directory, "discord.json"))
	if !strings.Contains(string(raw), `"status_message_id":"card-2"`) {
		t.Fatalf("discord.json = %s, want the reposted card's id", raw)
	}
	asOf := start.Add(2 * time.Minute).Unix()
	if embed := requests[2].Body.Embeds; len(embed) != 1 || embed[0].Title != "" || !strings.HasPrefix(embed[0].Description, fmt.Sprintf("**As of <t:%d:t>** · <t:%d:R>", asOf, asOf)) ||
		!strings.Contains(fieldValue(embed[0], "Now playing"), "Heat · Silo") {
		t.Fatalf("edited card = %+v, want As of the edit's time and Heat playing", requests[2].Body)
	}
}

func TestDiscordCardRecordsBlips(t *testing.T) {
	status, err := newDiscordStatus(&application{}, nil, time.Minute, t.TempDir(), []string{"Silo"})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	status.observe("Silo", true, nil, start)
	status.observe("Silo", false, nil, start.Add(10*time.Second))
	status.observe("Silo", true, nil, start.Add(35*time.Second))
	input := discordCardInput{Sources: []string{"Silo"}, Health: map[string]discordHealth{"Silo": *status.state.Health["Silo"]}, LastOutage: status.state.LastOutage}
	embed := renderStatusCard(input)
	if outage := fieldValue(embed, "Last outage"); !strings.HasSuffix(outage, "lasted 25 s") || embed.Color != discordColorGreen {
		t.Fatalf("last outage %q, colour %x; want a 25 s outage on a green card", outage, embed.Color)
	}
	input.Health["Silo"] = discordHealth{Healthy: false, Since: start}
	if embed := renderStatusCard(input); embed.Color != discordColorRed || !strings.HasPrefix(fieldValue(embed, "Silo"), "🔴 Offline since") {
		t.Fatalf("offline card = %+v", embed)
	}
}

// Nothing sent to Discord names a person, a device or a network.
func TestDiscordShowsTitlesOnly(t *testing.T) {
	raw := `[{"session_id":"s1","username":"alice-user","profile_name":"kids-profile","media_type":"episode","media_title":"Edgemont",
		"series_name":"S.W.A.T. Exiles","season_number":1,"episode_number":8,"play_method":"transcode",
		"client_name":"Living-Room-Client","device_name":"Bob's TV","ip_address":"203.0.113.7","location":"wan","platform":"tizen"},
		{"session_id":"s2","username":"bob-user","media_type":"movie","media_title":"Heat","client_name":"Phone-Client","ip_address":"192.168.1.44"}]`
	var sessions []notificationSession
	if err := json.Unmarshal([]byte(raw), &sessions); err != nil {
		t.Fatal(err)
	}
	cpu, memory := 50.0, 40.0
	input := discordCardInput{Sources: []string{"Silo"}, Health: map[string]discordHealth{"Silo": {Healthy: true, Since: time.Now()}},
		Sessions: map[string][]notificationSession{"Silo": sessions}, CPU: &cpu, Memory: &memory, CPUThreshold: 90, DiskThreshold: 90}
	card, _ := json.Marshal(renderStatusCard(input))
	output := string(card) + discordSessions("Playback", "Silo", sessions) + discordSessions("Transcode", "Silo", sessions[:1])
	for _, private := range []string{"alice-user", "kids-profile", "bob-user", "Living-Room-Client", "Bob's TV", "203.0.113.7", "192.168.1.44", "wan", "tizen", "Phone-Client"} {
		if strings.Contains(output, private) {
			t.Errorf("Discord output contains %q: %s", private, output)
		}
	}
	if !strings.Contains(output, `S.W.A.T. Exiles S01E08 · Edgemont`) || !strings.Contains(output, "1 transcoding") {
		t.Fatalf("output lacks the titles or counts: %s", output)
	}
}

// Silo lists a filesystem once per library path; the card shows it once,
// with each library's share of it, as the System tab does.
func TestDiscordDisksShowLibraryShares(t *testing.T) {
	tib := float64(1 << 40)
	used, total := 6.6*1024, 17.3*1024 // GiB, as Silo reports them
	disks := []notificationDisk{
		{Path: "/media/series", Used: &used, Total: &total},
		{Path: "/media/movies", Used: &used, Total: &total},
		{Path: "/media/anime", Used: &used, Total: &total},
		{Path: "/media/anime-extra", Used: &used, Total: &total},
		{Path: "/media/music", Used: &used, Total: &total},
	}
	libraries := []libraryUsage{
		{ID: "1", Name: "Series", Paths: []string{"/media/series"}, Bytes: int64(3.7 * tib)},
		{ID: "2", Name: "Movies", Paths: []string{"/media/movies"}, Bytes: int64(2.5 * tib)},
		{ID: "3", Name: "Anime", Paths: []string{"/media/anime", "/media/anime-extra"}, Bytes: 134862018150},
		{ID: "4", Name: "YouTube", Paths: []string{"/media/series/youtube"}, Bytes: 4939212390},
		{ID: "5", Name: "Music", Paths: []string{"/media/music"}},
	}
	embed := renderStatusCard(discordCardInput{Disks: discordDisks(disks, libraries), DiskThreshold: 90})
	want := "38% used · 10.7 TiB free\nSeries 21% · Movies 14% · Anime 1% · YouTube <1%"
	if got := fieldValue(embed, "Disks"); got != want {
		t.Fatalf("disks = %q, want %q", got, want)
	}
}

func fieldValue(embed discordEmbed, name string) string {
	for _, field := range embed.Fields {
		if field.Name == name {
			return field.Value
		}
	}
	return ""
}
