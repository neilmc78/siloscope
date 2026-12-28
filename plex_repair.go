package main

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"
)

// Before plays got one key per playback (plexPlayKey), a live Plex play was
// keyed by the Plex session id, which an app keeps for everything it plays
// until it closes. A later play on the same app then updated the earlier
// play's row: its title, person and item changed, its start stayed, and the
// earlier play was lost.
//
// repairLiveHistory runs once. Of the live Plex plays recorded under the old
// keys it keeps those that match a finished view in Plex's history (same
// person and item, seen during the play, and no longer than one play of it
// could take), deletes the rest, and adds the finished views no kept play
// covers. Unfinished plays aren't in Plex's history, so they go too: the
// owner chose that over keeping rows that might be damaged.

const (
	plexRepairState    = "plex.history.repaired"
	plexKeysSinceState = "plex.keys_v2_since" // when plays first got plexPlayKey keys
)

type plexRepairPlay struct {
	id            int64
	accountID     int64
	itemID        string
	started, ends int64 // unix ms
	duration      float64
	matched       bool
}

type plexRepairView struct {
	item      plexHistoryItem
	accountID int64
	viewedAt  int64 // unix ms
	matched   bool
}

// plausible reports whether a play spans no longer than one viewing of its
// item could: a merged row runs from one play's start to a later one's end.
func (play plexRepairPlay) plausible() bool {
	limit := 4 * time.Hour
	if play.duration > 0 {
		length := time.Duration(play.duration * float64(time.Second))
		limit = max(length*3/2, length+2*time.Hour)
	}
	return play.ends >= play.started && time.Duration(play.ends-play.started)*time.Millisecond <= limit
}

func (ingest *plexIngester) repairLiveHistory(ctx context.Context) {
	s := ingest.store
	if s.getState(plexRepairState) != "" {
		return
	}
	liveSince, _ := strconv.ParseInt(s.getState("plex.live_since"), 10, 64)
	keysSince, _ := strconv.ParseInt(s.getState(plexKeysSinceState), 10, 64)
	if liveSince == 0 || keysSince == 0 {
		_ = s.setState(plexRepairState, strconv.FormatInt(time.Now().UnixMilli(), 10))
		return
	}

	// Plex's finished views from a day before live recording began until the
	// new keys, newest first.
	var views []*plexRepairView
	cutoff := liveSince - 24*time.Hour.Milliseconds()
reading:
	for start := 0; ctx.Err() == nil; start += plexHistoryPage {
		items, err := ingest.historyPage(ctx, start)
		if err != nil {
			ingest.noteError(fmt.Errorf("Plex history repair paused: %w", err))
			return
		}
		for _, item := range items {
			viewed := item.ViewedAt * 1000
			if item.ViewedAt == 0 || viewed >= keysSince {
				continue
			}
			if viewed < cutoff {
				break reading
			}
			views = append(views, &plexRepairView{item: item, accountID: ingest.historyAccount(ctx, item), viewedAt: viewed})
		}
		if len(items) < plexHistoryPage {
			break
		}
	}
	if ctx.Err() != nil {
		return
	}

	plays, err := s.oldLivePlexPlays(ctx, keysSince)
	if err != nil {
		ingest.noteError(err)
		return
	}
	matchPlexRepair(plays, views)

	var remove []int64
	for _, play := range plays {
		if !play.matched {
			remove = append(remove, play.id)
		}
	}
	if err := s.deletePlays(ctx, remove); err != nil {
		ingest.noteError(err)
		return
	}
	restored := 0
	for _, view := range views {
		if view.matched || view.viewedAt < liveSince {
			continue // covered by a kept play, or by the first history import
		}
		if err := ingest.recordHistoryItem(ctx, view.item); err != nil {
			ingest.noteError(err)
			return
		}
		restored++
	}
	_ = s.setState(plexRepairState, strconv.FormatInt(time.Now().UnixMilli(), 10))
	log.Printf("plex history repair: kept %d plays that match Plex's history, removed %d, restored %d finished views", len(plays)-len(remove), len(remove), restored)
}

// matchPlexRepair pairs each plausible play with one finished view of the
// same item by the same person, seen between its start and end (with ten
// minutes either side for clock and polling slack).
func matchPlexRepair(plays []*plexRepairPlay, views []*plexRepairView) {
	const slack = 10 * 60 * 1000
	for _, play := range plays {
		if play.accountID == 0 || play.itemID == "" || !play.plausible() {
			continue
		}
		for _, view := range views {
			if view.matched || view.accountID != play.accountID || view.item.RatingKey != play.itemID {
				continue
			}
			if view.viewedAt >= play.started-slack && view.viewedAt <= play.ends+slack {
				view.matched, play.matched = true, true
				break
			}
		}
	}
}

// oldLivePlexPlays are the finished live Plex plays keyed the old way: by a
// Plex session id rather than plexPlayKey, started before the new keys.
func (s *store) oldLivePlexPlays(ctx context.Context, before int64) ([]*plexRepairPlay, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, COALESCE(account_id, 0), COALESCE(item_id, ''), started_at,
			COALESCE(ended_at, updated_at), COALESCE(media_duration_s, 0), session_key
		FROM plays WHERE source = 'plex' AND origin = 'live' AND status = 'stopped' AND started_at < ?`, before)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var plays []*plexRepairPlay
	for rows.Next() {
		play := &plexRepairPlay{}
		var key string
		if err := rows.Scan(&play.id, &play.accountID, &play.itemID, &play.started, &play.ends, &play.duration, &key); err != nil {
			return nil, err
		}
		if strings.Contains(key, "|") {
			continue // already a plexPlayKey
		}
		plays = append(plays, play)
	}
	return plays, rows.Err()
}

// deletePlays removes plays (their events go with them) in one transaction.
func (s *store) deletePlays(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	statement, err := tx.PrepareContext(ctx, `DELETE FROM plays WHERE id = ?`)
	if err != nil {
		return err
	}
	defer statement.Close()
	for _, id := range ids {
		if _, err := statement.ExecContext(ctx, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}
