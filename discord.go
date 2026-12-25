package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Discord is a second destination for Siloscope's alerts, next to web push,
// plus a status card (discord_status.go), both through one channel webhook.
//
// Privacy: nothing sent to Discord names a person or a device. Alerts and
// the card carry titles, server names and host figures only; never
// usernames, profiles, IP addresses, players, clients or LAN/WAN.

const discordDeviceID = "discord"

// discordWebhookPattern accepts Discord's webhook URLs, with the legacy
// discordapp.com host and the ptb./canary. clients.
var discordWebhookPattern = regexp.MustCompile(`^https://(?:(?:ptb|canary)\.)?discord(?:app)?\.com/api/webhooks/([0-9]{5,30})/([A-Za-z0-9_-]{20,200})$`)

// parseDiscordWebhook validates a webhook URL and returns it without a
// trailing slash, and its id for logging.
func parseDiscordWebhook(raw string) (string, string, error) {
	raw = strings.TrimSuffix(strings.TrimSpace(raw), "/")
	match := discordWebhookPattern.FindStringSubmatch(raw)
	if match == nil {
		return "", "", errors.New("DISCORD_WEBHOOK_URL must be a Discord webhook URL: https://discord.com/api/webhooks/<id>/<token>")
	}
	return raw, match[1], nil
}

// redactedDiscordWebhook is how the webhook appears in logs: never the token.
func redactedDiscordWebhook(id string) string {
	return "discord webhook …/" + id + "/***"
}

type discordClient struct {
	webhook string // validated, without query
	id      string
	roleID  string // pinged on outage and recovery alerts only; empty for none
	client  *http.Client
	// wait sleeps before a rate-limit retry; tests replace it.
	wait func(context.Context, time.Duration) error
}

func newDiscordClient(webhook, id, roleID string) *discordClient {
	return &discordClient{webhook: webhook, id: id, roleID: roleID,
		client: &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		wait:   sleepContext}
}

// discordMessage is a webhook message. AllowedMentions is always sent, so a
// title containing @everyone or a role mention pings nobody.
type discordMessage struct {
	Content         string                 `json:"content,omitempty"`
	Embeds          []discordEmbed         `json:"embeds,omitempty"`
	AllowedMentions discordAllowedMentions `json:"allowed_mentions"`
}

type discordAllowedMentions struct {
	Parse []string `json:"parse"`
	Roles []string `json:"roles,omitempty"`
}

type discordEmbed struct {
	Title       string         `json:"title,omitempty"`
	Description string         `json:"description,omitempty"`
	Color       int            `json:"color"`
	Fields      []discordField `json:"fields"`
}

type discordField struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Inline bool   `json:"inline,omitempty"`
}

// request sends one webhook request and returns the status and body. A 429
// is retried once after Discord's retry_after (JSON) or Retry-After header.
func (c *discordClient) request(ctx context.Context, method, path string, payload any) (int, []byte, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, err
	}
	target := c.webhook + path
	if method == http.MethodPost {
		target += "?wait=true"
	}
	for attempt := 0; ; attempt++ {
		request, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(raw))
		if err != nil {
			return 0, nil, err
		}
		request.Header.Set("Content-Type", "application/json")
		response, err := c.client.Do(request)
		if err != nil {
			// The error text can contain the URL, and with it the token.
			var urlError *url.Error
			if errors.As(err, &urlError) {
				err = urlError.Err
			}
			return 0, nil, err
		}
		body, _ := io.ReadAll(io.LimitReader(response.Body, 64<<10))
		response.Body.Close()
		if response.StatusCode != http.StatusTooManyRequests || attempt > 0 {
			return response.StatusCode, body, nil
		}
		if err := c.wait(ctx, discordRetryAfter(response.Header, body)); err != nil {
			return response.StatusCode, body, err
		}
	}
}

// discordRetryAfter reads how long Discord asks to wait, capped at 30 s.
func discordRetryAfter(header http.Header, body []byte) time.Duration {
	var payload struct {
		RetryAfter float64 `json:"retry_after"`
	}
	seconds := 1.0
	if json.Unmarshal(body, &payload) == nil && payload.RetryAfter > 0 {
		seconds = payload.RetryAfter
	} else if value, err := strconv.ParseFloat(header.Get("Retry-After"), 64); err == nil && value > 0 {
		seconds = value
	}
	return min(time.Duration(seconds*float64(time.Second)), 30*time.Second)
}

// sendAlert posts one alert. Only outage and recovery messages may ping the
// configured role.
func (c *discordClient) sendAlert(ctx context.Context, message pushMessage) (int, error) {
	text, mention := discordText(message)
	payload := discordMessage{Content: text, AllowedMentions: discordAllowedMentions{Parse: []string{}}}
	if mention && c.roleID != "" {
		payload.Content = "<@&" + c.roleID + "> " + text
		payload.AllowedMentions.Roles = []string{c.roleID}
	}
	status, _, err := c.request(ctx, http.MethodPost, "", payload)
	return status, err
}

// discordEscaper escapes Discord markdown so titles show as written.
var discordEscaper = strings.NewReplacer(`\`, `\\`, "*", `\*`, "_", `\_`, "~", `\~`, "|", `\|`, ">", `\>`, "`", "\\`", "#", `\#`, "[", `\[`, "]", `\]`)

func escapeDiscord(text string) string {
	return discordEscaper.Replace(strings.TrimSpace(text))
}

// discordDuration is a short human duration: "61 s", "4 min", "2 h 5 min".
func discordDuration(d time.Duration) string {
	switch {
	case d < 90*time.Second:
		return fmt.Sprintf("%d s", int(max(d, 0).Round(time.Second)/time.Second))
	case d < 90*time.Minute:
		return fmt.Sprintf("%d min", int(d.Round(time.Minute)/time.Minute))
	default:
		d = d.Round(time.Minute)
		return fmt.Sprintf("%d h %d min", int(d/time.Hour), int(d%time.Hour/time.Minute))
	}
}

// Discord text for each alert, set where the alert is raised. The push copy
// (Title, Body) is separate and unchanged.

func discordServiceDown(label string, unavailable time.Duration) (string, bool) {
	return fmt.Sprintf("🔴 **%s is unavailable** — no response for %s.", escapeDiscord(label), discordDuration(unavailable)), true
}

func discordServiceUp(label string, down time.Duration) (string, bool) {
	if down <= 0 {
		return fmt.Sprintf("🟢 **%s is back**.", escapeDiscord(label)), true
	}
	return fmt.Sprintf("🟢 **%s is back** — down for %s.", escapeDiscord(label), discordDuration(down)), true
}

func discordCPUHigh(percent float64, threshold, minutes int) string {
	return fmt.Sprintf("⚠️ **CPU at %.0f%%** — above %d%% for %d min.", percent, threshold, minutes)
}

func discordCPURecovered(percent float64) string {
	return fmt.Sprintf("✅ CPU back to %.0f%%.", percent)
}

func discordDiskHigh(label string, percent float64) string {
	return fmt.Sprintf("💾 **Disk %s at %.0f%%**.", escapeDiscord(label), percent)
}

// discordSessions lists started or transcoding titles, never who or where.
func discordSessions(kind, source string, sessions []notificationSession) string {
	icon, verb := "▶️", "Started"
	if kind == "Transcode" {
		icon, verb = "🔁", "Transcoding"
	}
	titles := make([]string, 0, 3)
	for _, session := range sessions {
		if len(titles) == 3 {
			break
		}
		titles = append(titles, escapeDiscord(session.titleText()))
	}
	text := fmt.Sprintf("%s %s on %s: %s", icon, verb, escapeDiscord(source), strings.Join(titles, ", "))
	if more := len(sessions) - len(titles); more > 0 {
		text += fmt.Sprintf(" +%d more", more)
	}
	return text
}

const discordTestText = "🧪 Siloscope test message"

// discordText is the Discord text for an alert, and whether it may ping
// the role. Alerts carry their own Discord text; anything else falls back
// to its push title, escaped.
func discordText(message pushMessage) (string, bool) {
	if message.Discord != "" {
		return message.Discord, message.Mention
	}
	if message.Tag == "test" {
		return discordTestText, false
	}
	return escapeDiscord(message.Title), false
}

// titleText is a session's title: the movie, or "Series S01E02 · Episode".
// It never includes the user, profile or device.
func (session notificationSession) titleText() string {
	title := strings.TrimSpace(session.Title)
	switch strings.ToLower(strings.TrimSpace(session.MediaType)) {
	case "episode", "tv", "show", "series":
		series := strings.TrimSpace(session.Series)
		episode := strings.TrimSpace(session.EpisodeName)
		if series == "" {
			series, episode = title, ""
		} else if episode == "" && title != series {
			episode = title
		}
		text := series
		if session.Season != nil && session.Episode != nil {
			text += fmt.Sprintf(" S%02dE%02d", *session.Season, *session.Episode)
		}
		if episode != "" {
			text += " · " + episode
		}
		title = text
	}
	if title == "" {
		title = "Unknown title"
	}
	if runes := []rune(title); len(runes) > 120 {
		title = string(runes[:120]) + "…"
	}
	return title
}

// discordDefaultRules are the Discord destination's rules until changed in
// Settings: outages, sustained CPU above 90% and full disks, without
// playback alerts. Details never apply to Discord.
func discordDefaultRules() notificationRules {
	return notificationRules{ServiceDown: true, CPU: true, Threshold: 90, Minutes: 5, Cooldown: 30, Recovery: true, Disk: true, DiskThreshold: 90}
}

func logDiscordStatus(what string, status int, err error) {
	if err != nil {
		log.Printf("discord %s failed: %v", what, err)
	} else if status == http.StatusNotFound {
		log.Printf("discord %s failed: webhook deleted (HTTP 404); check DISCORD_WEBHOOK_URL", what)
	} else if status < 200 || status >= 300 {
		log.Printf("discord %s failed: HTTP %d", what, status)
	}
}

type discordConfig struct {
	client   *discordClient
	interval time.Duration
	dataDir  string
}

var discordRolePattern = regexp.MustCompile(`^[0-9]{5,30}$`)

// loadDiscordConfig reads the DISCORD_* settings. It returns nil when
// DISCORD_WEBHOOK_URL is unset, and an error for any invalid value.
func loadDiscordConfig(getenv func(string) string) (*discordConfig, error) {
	raw := strings.TrimSpace(getenv("DISCORD_WEBHOOK_URL"))
	if raw == "" {
		return nil, nil
	}
	webhook, id, err := parseDiscordWebhook(raw)
	if err != nil {
		return nil, err
	}
	roleID := strings.TrimSpace(getenv("DISCORD_MENTION_ROLE_ID"))
	if roleID != "" && !discordRolePattern.MatchString(roleID) {
		return nil, errors.New("DISCORD_MENTION_ROLE_ID must be a Discord role ID (digits only)")
	}
	interval := 60
	if value := strings.TrimSpace(getenv("DISCORD_STATUS_INTERVAL")); value != "" {
		interval, err = strconv.Atoi(value)
		if err != nil || interval < 30 || interval > 600 {
			return nil, errors.New("DISCORD_STATUS_INTERVAL must be a number of seconds from 30 to 600")
		}
	}
	directory := firstNonEmpty(strings.TrimSpace(getenv("DISCORD_DATA_DIR")), strings.TrimSpace(getenv("PUSH_DATA_DIR")), strings.TrimSpace(getenv("ACTIVITY_DATA_DIR")))
	if directory == "" {
		return nil, errors.New("DISCORD_DATA_DIR is required when DISCORD_WEBHOOK_URL is set (or set PUSH_DATA_DIR or ACTIVITY_DATA_DIR)")
	}
	return &discordConfig{client: newDiscordClient(webhook, id, roleID), interval: time.Duration(interval) * time.Second, dataDir: directory}, nil
}

// discordSettingsJSON serves Settings → Notifications → Discord. It never
// returns the webhook URL.
func (app *application) discordSettingsJSON(writer http.ResponseWriter, request *http.Request) {
	writer.Header().Set("Content-Type", "application/json")
	writer.Header().Set("Cache-Control", "no-store")
	service, status := app.notifications, app.discordStatus
	enabled := service != nil && service.discord != nil && status != nil
	respond := func() {
		payload := struct {
			Enabled              bool               `json:"enabled"`
			Rules                *notificationRules `json:"rules,omitempty"`
			MentionRoleSet       bool               `json:"mention_role_set"`
			StatusMessagePresent bool               `json:"status_message_present"`
		}{Enabled: enabled}
		if enabled {
			service.mu.Lock()
			if device := service.store.Devices[discordDeviceID]; device != nil {
				rules := device.Rules
				payload.Rules = &rules
			}
			service.mu.Unlock()
			payload.MentionRoleSet = service.discord.roleID != ""
			payload.StatusMessagePresent = status.messagePresent()
		}
		_ = json.NewEncoder(writer).Encode(payload)
	}
	if request.Method == http.MethodGet {
		respond()
		return
	}
	if !sameOriginSettingsRequest(request) {
		writeJSONError(writer, http.StatusForbidden, "Same-origin request required")
		return
	}
	if !enabled {
		writeJSONError(writer, http.StatusServiceUnavailable, "Discord is not configured on this server")
		return
	}
	var input struct {
		Action string             `json:"action"`
		Rules  *notificationRules `json:"rules"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(writer, request.Body, 4<<10))
	decoder.DisallowUnknownFields()
	var extra any
	if decoder.Decode(&input) != nil || decoder.Decode(&extra) != io.EOF {
		writeJSONError(writer, http.StatusBadRequest, "Invalid request")
		return
	}
	switch input.Action {
	case "save":
		if input.Rules == nil || !input.Rules.valid() {
			writeJSONError(writer, http.StatusBadRequest, "Invalid notification rules")
			return
		}
		rules := *input.Rules
		rules.Details = false // Discord never gets usernames or clients
		if rules.DiskThreshold == 0 {
			rules.DiskThreshold = 90
		}
		service.mu.Lock()
		device := service.store.Devices[discordDeviceID]
		if device == nil {
			service.mu.Unlock()
			writeJSONError(writer, http.StatusServiceUnavailable, "Discord is not configured on this server")
			return
		}
		previous := *device
		device.applyRules(rules)
		if err := service.save(); err != nil {
			*device = previous
			service.mu.Unlock()
			writeJSONError(writer, http.StatusInternalServerError, "Notification settings could not be saved")
			return
		}
		service.mu.Unlock()
	case "test":
		service.mu.Lock()
		device := service.store.Devices[discordDeviceID]
		if device == nil {
			service.mu.Unlock()
			writeJSONError(writer, http.StatusServiceUnavailable, "Discord is not configured on this server")
			return
		}
		if time.Since(device.LastTest) < 30*time.Second {
			service.mu.Unlock()
			writeJSONError(writer, http.StatusTooManyRequests, "Wait 30 seconds before another test")
			return
		}
		device.LastTest = time.Now()
		service.mu.Unlock()
		if !service.enqueue(discordDeviceID, pushMessage{Title: "Siloscope", Body: "Test message", Tag: "test", Discord: discordTestText}) {
			writeJSONError(writer, http.StatusServiceUnavailable, "Notification queue is busy")
			return
		}
	case "repost":
		status.requestRepost()
	default:
		writeJSONError(writer, http.StatusBadRequest, "Unknown action")
		return
	}
	respond()
}
