package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// The repair keeps plays that Plex's history confirms, removes merged and
// unfinished ones, and restores the finished views they had swallowed.
func TestPlexHistoryRepair(t *testing.T) {
	s, err := openStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	ctx := context.Background()
	day := time.Now().Add(-72 * time.Hour).Truncate(time.Hour)
	ms := func(at time.Time) int64 { return at.UnixMilli() }
	_ = s.setState("plex.live_since", fmt.Sprint(ms(day.Add(-24*time.Hour))))
	_ = s.setState(plexKeysSinceState, fmt.Sprint(ms(day.Add(48*time.Hour))))
	viewerA, _ := s.ensureAccount(ctx, accountInfo{Source: "plex", ExternalID: "1", DisplayName: "viewer-a"}, time.Time{})
	viewerB, _ := s.ensureAccount(ctx, accountInfo{Source: "plex", ExternalID: "77", DisplayName: "viewer-b"}, time.Time{})
	play := func(key string, account int64, item, title string, start time.Time, length time.Duration, status string) {
		fields := playFields{}
		fields.set("status", status)
		fields.set("account_id", account)
		fields.set("media_type", "episode")
		fields.set("item_id", item)
		fields.set("title", title)
		fields.set("media_duration_s", 3000.0)
		fields.set("started_at", start)
		if status == "stopped" {
			fields.set("ended_at", start.Add(length))
		}
		if _, _, err := s.upsertPlay(ctx, "plex", key, fields); err != nil {
			t.Fatal(err)
		}
	}
	play("sess-tv-1", viewerA, "100", "Confirmed", day, 50*time.Minute, "stopped")                // matches a view: kept
	play("sess-tv-2", viewerA, "110", "FROM S4E10", day.Add(2*time.Hour), 8*time.Hour, "stopped") // a merged binge: removed
	play("sess-phone", viewerB, "300", "A Film", day.Add(3*time.Hour), 20*time.Minute, "stopped") // unfinished: removed
	play("sess-x|400|1|123", viewerA, "400", "New key", day, time.Hour, "stopped")                // recorded after the fix: kept
	play("sess-live", viewerA, "500", "Playing now", day.Add(time.Hour), 0, "active")             // still playing: kept

	view := func(key, item, account string, at time.Time) string {
		return fmt.Sprintf(`<Video historyKey="/status/sessions/history/%s" ratingKey="%s" grandparentRatingKey="900" type="episode" title="Ep %s" grandparentTitle="FROM" index="1" parentIndex="4" viewedAt="%d" accountID="%s"/>`, key, item, item, at.Unix(), account)
	}
	history := `<MediaContainer size="5">` +
		view("h5", "110", "1", day.Add(9*time.Hour)) +
		view("h4", "102", "1", day.Add(5*time.Hour)) +
		view("h3", "101", "1", day.Add(3*time.Hour)) +
		view("h1", "100", "1", day.Add(40*time.Minute)) +
		view("h0", "050", "1", day.Add(-48*time.Hour)) + // before the window: ignored
		`</MediaContainer>`
	plex := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/status/sessions/history/all" {
			_, _ = w.Write([]byte(history))
			return
		}
		http.NotFound(w, r)
	}))
	defer plex.Close()
	plexURL, _ := url.Parse(plex.URL)
	app := newApplication(config{plexURL: plexURL, plexToken: "token", timeout: 5 * time.Second})
	newPlexIngester(app, s).repairLiveHistory(ctx)

	var titles []string
	rows, err := s.db.Query(`SELECT title || ':' || origin FROM plays ORDER BY title`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var title string
		_ = rows.Scan(&title)
		titles = append(titles, title)
	}
	rows.Close()
	want := "Confirmed:live,FROM:plex_history,FROM:plex_history,FROM:plex_history,New key:live,Playing now:live"
	if got := strings.Join(titles, ","); got != want {
		t.Fatalf("plays = %s\nwant    %s", got, want)
	}
	if s.getState(plexRepairState) == "" {
		t.Fatal("repair did not record that it ran")
	}
	// It runs once: a second pass changes nothing.
	_, _ = s.db.Exec(`DELETE FROM plays WHERE title = 'Confirmed'`)
	newPlexIngester(app, s).repairLiveHistory(ctx)
	var count int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM plays`).Scan(&count)
	if count != 5 {
		t.Fatalf("second run changed plays: %d left, want 5", count)
	}
}
