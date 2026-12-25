package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// The Discord status card: one webhook message, posted once and edited in
// place, showing whether Silo (and Plex) are up, host load, disks and what
// is playing. Like alerts, it shows titles and never who is watching.
//
// Every unhealthy-to-healthy change is recorded as the last outage, however
// short, so a quick restart shows on the card without raising an alert.

const (
	discordNowPlayingMax = 5
	discordColorGreen    = 0x2ecc71
	discordColorAmber    = 0xf1c40f
	discordColorRed      = 0xe74c3c
)

type discordHealth struct {
	Healthy bool      `json:"healthy"`
	Since   time.Time `json:"since"`
}

type discordOutage struct {
	Source string    `json:"source"`
	Start  time.Time `json:"start"`
	End    time.Time `json:"end"`
}

// discordCardState is kept in discord.json so a Siloscope restart keeps the
// card and the "since" times.
type discordCardState struct {
	MessageID  string                    `json:"status_message_id,omitempty"`
	Health     map[string]*discordHealth `json:"health,omitempty"`
	LastOutage *discordOutage            `json:"last_outage,omitempty"`
}

type discordStatus struct {
	app      *application
	client   *discordClient
	interval time.Duration
	path     string
	sources  []string // "Silo", and "Plex" when it is configured
	repost   chan struct{}

	mu         sync.Mutex
	state      discordCardState
	sessions   map[string][]notificationSession
	disks      []notificationDisk
	disksAt    time.Time
	loggedErrs map[string]bool
}

func newDiscordStatus(app *application, client *discordClient, interval time.Duration, directory string, sources []string) (*discordStatus, error) {
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, err
	}
	status := &discordStatus{app: app, client: client, interval: interval, path: filepath.Join(directory, "discord.json"), sources: sources,
		repost: make(chan struct{}, 1), sessions: map[string][]notificationSession{}, loggedErrs: map[string]bool{}}
	raw, err := os.ReadFile(status.path)
	if err == nil {
		if err := json.Unmarshal(raw, &status.state); err != nil {
			return nil, errors.New("invalid discord.json")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if status.state.Health == nil {
		status.state.Health = map[string]*discordHealth{}
	}
	return status, nil
}

// saveLocked writes discord.json atomically. Callers hold mu.
func (status *discordStatus) saveLocked() {
	raw, err := json.Marshal(status.state)
	if err == nil {
		var file *os.File
		if file, err = os.CreateTemp(filepath.Dir(status.path), ".discord-*"); err == nil {
			defer os.Remove(file.Name())
			if _, err = file.Write(raw); err == nil {
				err = file.Sync()
			}
			if closeErr := file.Close(); err == nil {
				err = closeErr
			}
			if err == nil {
				err = os.Rename(file.Name(), status.path)
			}
		}
	}
	if err != nil {
		log.Printf("discord status could not be saved: %v", err)
	}
}

// observe records a server's health and sessions from each activity poll.
func (status *discordStatus) observe(source string, available bool, sessions []notificationSession, now time.Time) {
	status.mu.Lock()
	defer status.mu.Unlock()
	if available {
		status.sessions[source] = sessions
	} else {
		delete(status.sessions, source)
	}
	health := status.state.Health[source]
	if health != nil && health.Healthy == available {
		return
	}
	if health != nil && available && !health.Healthy {
		status.state.LastOutage = &discordOutage{Source: source, Start: health.Since, End: now}
	}
	status.state.Health[source] = &discordHealth{Healthy: available, Since: now}
	status.saveLocked()
}

func (status *discordStatus) observeDisks(disks []notificationDisk, sampledAt time.Time) {
	status.mu.Lock()
	defer status.mu.Unlock()
	status.disks, status.disksAt = disks, sampledAt
}

// requestRepost forgets the card, so the next tick posts a new one.
func (status *discordStatus) requestRepost() {
	status.mu.Lock()
	status.state.MessageID = ""
	status.saveLocked()
	status.mu.Unlock()
	select {
	case status.repost <- struct{}{}:
	default:
	}
}

func (status *discordStatus) messagePresent() bool {
	status.mu.Lock()
	defer status.mu.Unlock()
	return status.state.MessageID != ""
}

func (app *application) runDiscordStatus(ctx context.Context) {
	status := app.discordStatus
	// Let the first activity poll and resource sample land first.
	if sleepContext(ctx, 15*time.Second) != nil {
		return
	}
	ticker := time.NewTicker(status.interval)
	defer ticker.Stop()
	for {
		status.tick(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-status.repost:
		}
	}
}

// tick posts the card, or edits it. Each edit moves its "As of" time, so
// every tick edits: a message's own timestamp is fixed when it is posted.
func (status *discordStatus) tick(ctx context.Context, now time.Time) {
	input := status.app.discordCardInput(ctx, now)
	payload := discordMessage{Embeds: []discordEmbed{renderStatusCard(input)}, AllowedMentions: discordAllowedMentions{Parse: []string{}}}

	status.mu.Lock()
	messageID := status.state.MessageID
	status.mu.Unlock()
	if messageID != "" {
		code, _, err := status.client.request(ctx, http.MethodPatch, "/messages/"+messageID, payload)
		if err == nil && code == http.StatusNotFound {
			messageID = "" // deleted in Discord: post a new card
		} else if err != nil || code < 200 || code >= 300 {
			status.logOnce("edit", code, err)
			return
		}
	}
	if messageID == "" {
		code, body, err := status.client.request(ctx, http.MethodPost, "", payload)
		var posted struct {
			ID string `json:"id"`
		}
		if err != nil || code < 200 || code >= 300 || json.Unmarshal(body, &posted) != nil || posted.ID == "" {
			status.logOnce("post", code, err)
			return
		}
		messageID = posted.ID
	}
	status.mu.Lock()
	if status.state.MessageID != messageID {
		status.state.MessageID = messageID
		status.saveLocked()
	}
	status.loggedErrs = map[string]bool{}
	status.mu.Unlock()
}

// logOnce logs each kind of failure once until the card updates again.
func (status *discordStatus) logOnce(what string, code int, err error) {
	key := fmt.Sprintf("%s:%d:%t", what, code, err != nil)
	status.mu.Lock()
	logged := status.loggedErrs[key]
	status.loggedErrs[key] = true
	status.mu.Unlock()
	if !logged {
		logDiscordStatus("status card "+what, code, err)
	}
}

// discordCardInput is everything the card shows, gathered for one render.
type discordCardInput struct {
	Now           time.Time
	Sources       []string
	Health        map[string]discordHealth
	LastOutage    *discordOutage
	CPU, Memory   *float64
	Download      *float64 // bits per second
	Upload        *float64
	Disks         []discordDisk
	Sessions      map[string][]notificationSession
	LastWatched   string
	LastWatchedAt time.Time
	CPUThreshold  int
	DiskThreshold int
}

type discordDisk struct {
	Label     string // the disk's role or mount, shown when there are several
	Percent   float64
	FreeGiB   float64
	Libraries []discordLibraryShare // largest first
}

type discordLibraryShare struct {
	Name    string
	Percent float64 // of the disk's total
}

func (app *application) discordCardInput(ctx context.Context, now time.Time) discordCardInput {
	status := app.discordStatus
	input := discordCardInput{Now: now, Sources: status.sources, Health: map[string]discordHealth{}, Sessions: map[string][]notificationSession{},
		CPUThreshold: 90, DiskThreshold: 90}
	status.mu.Lock()
	for source, health := range status.state.Health {
		input.Health[source] = *health
	}
	if status.state.LastOutage != nil {
		outage := *status.state.LastOutage
		input.LastOutage = &outage
	}
	for source, sessions := range status.sessions {
		input.Sessions[source] = sessions
	}
	disks, disksAt := status.disks, status.disksAt
	status.mu.Unlock()

	if service := app.notifications; service != nil {
		service.mu.Lock()
		if device := service.store.Devices[discordDeviceID]; device != nil {
			input.CPUThreshold, input.DiskThreshold = device.Rules.Threshold, device.Rules.DiskThreshold
		}
		service.mu.Unlock()
	}
	app.history.mu.RLock()
	if count := len(app.history.samples); count > 0 {
		sample := app.history.samples[count-1]
		if age := now.Sub(time.UnixMilli(sample.Timestamp)); age >= 0 && age <= 15*time.Second {
			input.CPU, input.Memory, input.Download, input.Upload = sample.CPU, sample.Memory, sample.Download, sample.Upload
		}
	}
	app.history.mu.RUnlock()
	if age := now.Sub(disksAt); age >= 0 && age <= 2*time.Minute {
		app.libraryUsage.mu.RLock()
		libraries := app.libraryUsage.libraries
		app.libraryUsage.mu.RUnlock()
		input.Disks = discordDisks(disks, libraries)
	}
	if app.store != nil {
		input.LastWatched, input.LastWatchedAt = app.store.lastWatched(ctx)
	}
	return input
}

// discordDisks groups the media disks by filesystem (Silo lists one per
// library path) and works out each library's share of it, as the System
// tab does: library bytes over the disk's total, which Silo gives in GiB.
func discordDisks(disks []notificationDisk, libraries []libraryUsage) []discordDisk {
	trim := func(path string) string { return strings.ToLower(strings.TrimRight(path, "/")) }
	var result []*discordDisk
	byKey := map[string]*discordDisk{}
	counted := map[string]map[string]bool{}
	for _, disk := range disks {
		if disk.Stale || disk.Unavailable || disk.Scratch || disk.Used == nil || disk.Total == nil || *disk.Total <= 0 || math.IsNaN(*disk.Used) || math.IsNaN(*disk.Total) {
			continue
		}
		key := fmt.Sprintf("%g/%g", *disk.Used, *disk.Total)
		group := byKey[key]
		if group == nil {
			group = &discordDisk{Label: firstNonEmpty(disk.Role, filepath.Base(strings.TrimRight(disk.Path, "/")), "Disk"),
				Percent: math.Min(100, math.Max(0, *disk.Used / *disk.Total * 100)), FreeGiB: math.Max(0, *disk.Total-*disk.Used)}
			byKey[key], counted[key] = group, map[string]bool{}
			result = append(result, group)
		}
		mount := trim(disk.Path)
		if mount == "" {
			continue
		}
		for _, library := range libraries {
			if counted[key][library.ID+"\x00"+library.Name] || library.Bytes <= 0 {
				continue
			}
			for _, raw := range library.Paths {
				path := trim(raw)
				if path == mount || strings.HasPrefix(path, mount+"/") || strings.HasPrefix(mount, path+"/") {
					counted[key][library.ID+"\x00"+library.Name] = true
					group.Libraries = append(group.Libraries, discordLibraryShare{Name: library.Name,
						Percent: math.Min(100, float64(library.Bytes)/(1<<30) / *disk.Total * 100)})
					break
				}
			}
		}
	}
	disksOut := make([]discordDisk, 0, len(result))
	for _, group := range result {
		sort.SliceStable(group.Libraries, func(i, j int) bool { return group.Libraries[i].Percent > group.Libraries[j].Percent })
		disksOut = append(disksOut, *group)
	}
	return disksOut
}

// lastWatched is the most recently finished play, as a title.
func (s *store) lastWatched(ctx context.Context) (string, time.Time) {
	var mediaType, title, series, episodeTitle string
	var season, episode sql.NullInt64
	var ended int64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(media_type, ''), COALESCE(title, ''), COALESCE(series_title, ''), COALESCE(episode_title, ''),
			season_number, episode_number, ended_at
		FROM plays WHERE status = 'stopped' AND ended_at IS NOT NULL ORDER BY ended_at DESC LIMIT 1`).
		Scan(&mediaType, &title, &series, &episodeTitle, &season, &episode, &ended)
	if err != nil {
		return "", time.Time{}
	}
	session := notificationSession{MediaType: mediaType, Title: title, Series: series, EpisodeName: episodeTitle}
	if series != "" || episode.Valid {
		session.MediaType = "episode"
	}
	if season.Valid && episode.Valid {
		seasonNumber, episodeNumber := int(season.Int64), int(episode.Int64)
		session.Season, session.Episode = &seasonNumber, &episodeNumber
	}
	return session.titleText(), time.UnixMilli(ended)
}

// renderStatusCard builds the card's embed. It only reads titles and server
// names from sessions: never users or devices.
func renderStatusCard(input discordCardInput) discordEmbed {
	// Embed titles don't render Discord timestamps, so the time leads the
	// description, in each viewer's own time zone, with how long ago.
	embed := discordEmbed{Description: fmt.Sprintf("**As of <t:%d:t>** · <t:%d:R>", input.Now.Unix(), input.Now.Unix()), Color: discordColorGreen}
	amber := false
	for _, source := range input.Sources {
		value := "⚪ Waiting for the first check"
		if health, ok := input.Health[source]; ok {
			if health.Healthy {
				value = fmt.Sprintf("🟢 Online since <t:%d:R>", health.Since.Unix())
			} else {
				value = fmt.Sprintf("🔴 Offline since <t:%d:R>", health.Since.Unix())
				embed.Color = discordColorRed
			}
		}
		embed.Fields = append(embed.Fields, discordField{Name: source, Value: value, Inline: true})
	}
	outage := "None recorded"
	if input.LastOutage != nil {
		outage = fmt.Sprintf("<t:%d:f>, lasted %s", input.LastOutage.Start.Unix(), discordDuration(input.LastOutage.End.Sub(input.LastOutage.Start)))
		if len(input.Sources) > 1 {
			outage = escapeDiscord(input.LastOutage.Source) + " · " + outage
		}
	}
	embed.Fields = append(embed.Fields, discordField{Name: "Last outage", Value: outage})

	host := "—"
	if input.CPU != nil {
		parts := []string{fmt.Sprintf("CPU %.0f%%", *input.CPU)}
		if input.Memory != nil {
			parts = append(parts, fmt.Sprintf("RAM %.0f%%", *input.Memory))
		}
		if input.Download != nil && input.Upload != nil {
			parts = append(parts, fmt.Sprintf("↓ %s ↑ %s", discordRate(*input.Download), discordRate(*input.Upload)))
		}
		host = strings.Join(parts, " · ")
		amber = amber || *input.CPU >= float64(input.CPUThreshold)
	}
	embed.Fields = append(embed.Fields, discordField{Name: "Host", Value: host})
	if len(input.Disks) > 0 {
		var lines []string
		for _, disk := range input.Disks {
			line := fmt.Sprintf("%.0f%% used · %s free", disk.Percent, discordSize(disk.FreeGiB))
			if len(input.Disks) > 1 {
				line = escapeDiscord(disk.Label) + ": " + line
			}
			lines = append(lines, line)
			if len(disk.Libraries) > 0 {
				shares := make([]string, 0, len(disk.Libraries))
				for _, library := range disk.Libraries {
					shares = append(shares, escapeDiscord(library.Name)+" "+discordPercent(library.Percent))
				}
				lines = append(lines, strings.Join(shares, " · "))
			}
			amber = amber || disk.Percent >= float64(input.DiskThreshold)
		}
		embed.Fields = append(embed.Fields, discordField{Name: "Disks", Value: strings.Join(lines, "\n")})
	}

	playing, transcoding := 0, 0
	var lines []string
	for _, source := range input.Sources {
		for _, session := range input.Sessions[source] {
			playing++
			if session.transcoding() {
				transcoding++
			}
			if len(lines) < discordNowPlayingMax {
				lines = append(lines, escapeDiscord(session.titleText())+" · "+source)
			}
		}
	}
	streams := fmt.Sprintf("%d playing", playing)
	if transcoding > 0 {
		streams += fmt.Sprintf(" (%d transcoding)", transcoding)
	}
	embed.Fields = append(embed.Fields, discordField{Name: "Streams", Value: streams})
	nowPlaying := "Nothing playing"
	if len(lines) > 0 {
		nowPlaying = strings.Join(lines, "\n")
		if more := playing - len(lines); more > 0 {
			nowPlaying += fmt.Sprintf("\n+%d more", more)
		}
	}
	embed.Fields = append(embed.Fields, discordField{Name: "Now playing", Value: nowPlaying})
	if input.LastWatched != "" {
		embed.Fields = append(embed.Fields, discordField{Name: "Last watched", Value: fmt.Sprintf("%s · <t:%d:R>", escapeDiscord(input.LastWatched), input.LastWatchedAt.Unix())})
	}
	if amber && embed.Color == discordColorGreen {
		embed.Color = discordColorAmber
	}
	return embed
}

// discordSize formats GiB like the System tab: TiB from 1024 GiB.
func discordSize(gib float64) string {
	if gib >= 1024 {
		return fmt.Sprintf("%.1f TiB", gib/1024)
	}
	if gib >= 100 {
		return fmt.Sprintf("%.0f GiB", gib)
	}
	return fmt.Sprintf("%.1f GiB", gib)
}

// discordPercent shows a share, with "<1%" for a sliver.
func discordPercent(percent float64) string {
	if percent > 0 && percent < 0.5 {
		return "<1%"
	}
	return fmt.Sprintf("%.0f%%", percent)
}

// discordRate formats bits per second as Mbps.
func discordRate(bitsPerSecond float64) string {
	mbps := bitsPerSecond / 1e6
	if mbps < 10 {
		return fmt.Sprintf("%.1f Mbps", mbps)
	}
	return fmt.Sprintf("%.0f Mbps", mbps)
}
