package sqlite

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/version"
	"slices"
)

// Keep the eligible display candidates from this successful source run, not its entire tag inventory.
type checkedHistory struct {
	rank  int64
	items []historyChoice
}
type historyChoice struct {
	key         string
	release     selection.Candidate
	id          int64
	contributes bool
}

func preferHistory(next, prior selection.Candidate) bool {
	if next.Kind != "container" {
		return true
	}
	priority := func(c selection.Candidate) int {
		return displayPriority(version.Candidate{Version: c.Version, Tag: c.Tag})
	}
	return priority(next) >= priority(prior)
}
func checkedHistoryItems(ctx context.Context, tx *sql.Tx, source int64, kind string, in []selection.Candidate, written map[string]int64) ([]historyChoice, error) {
	var items []historyChoice
	index := map[string]int{}
	var keys []string
	for _, c := range in {
		if c.Kind != "" && c.Kind != kind {
			return nil, errors.New("history_source_mismatch")
		}
		c.Kind = kind
		k, e := auditHistoryKey(kind, c)
		if e != nil {
			return nil, e
		}
		i, ok := index[k]
		if !ok {
			index[k] = len(items)
			items = append(items, historyChoice{key: k, release: c, contributes: written[k] != 0})
			keys = append(keys, k)
		} else if preferHistory(c, items[i].release) {
			items[i].release = c
		}
	}
	if len(items) == 0 {
		return nil, nil
	}
	b, e := json.Marshal(keys)
	if e != nil {
		return nil, e
	}
	rows, e := tx.QueryContext(ctx, `SELECT immutable_key,id FROM source_release_history WHERE tracker_source_id=? AND immutable_key IN (SELECT value FROM json_each(?))`, source, string(b))
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var id int64
		if e = rows.Scan(&k, &id); e != nil {
			return nil, e
		}
		i := index[k]
		items[i].id = id
		items[i].contributes = true
	}
	return items, rows.Err()
}

// Ordinary history uses checked sources in (rank,id) order. Correlated observations can also
// refer to retained evidence from other sources; merging audit rows never authorizes publishing them.
func reconcileCheckedHistory(ctx context.Context, tx *sql.Tx, parent int64, runs []sourceRun, stamp string) error {
	var successful []sourceRun
	for _, r := range runs {
		var status string
		if e := tx.QueryRowContext(ctx, `SELECT status FROM source_fetch_runs WHERE tracker_source_id=? AND id=?`, r.source, r.id).Scan(&status); e != nil {
			return e
		}
		switch status {
		case "success":
			if r.history == nil {
				return errors.New("missing_checked_history")
			}
			successful = append(successful, r)
		case "failed", "partial":
		default:
			return errors.New("unfinished_source_run")
		}
	}
	slices.SortFunc(successful, func(a, b sourceRun) int {
		return cmp.Or(cmp.Compare(a.history.rank, b.history.rank), cmp.Compare(a.source, b.source))
	})
	correlated, e := correlatedHistoryCandidates(ctx, tx, parent)
	if e != nil {
		return e
	}
	linked := map[int64]bool{}
	for _, g := range correlated {
		if len(g.Sources) > 1 {
			for _, id := range g.History {
				linked[id] = true
			}
		}
	}
	type group struct {
		display selection.Candidate
		primary *historyChoice
		support []int64
	}
	var groups []*group
	byKey := map[string]*group{}
	for _, r := range successful {
		for i := range r.history.items {
			c := &r.history.items[i]
			g := byKey[c.key]
			if g == nil {
				g = &group{display: c.release}
				byKey[c.key] = g
				groups = append(groups, g)
			} else if preferHistory(c.release, g.display) {
				g.display = c.release
			}
			if c.contributes {
				if g.primary == nil {
					g.primary = c
				} else if c.id != 0 {
					g.support = append(g.support, c.id)
				}
			}
		}
	}
	for _, g := range groups {
		if g.primary == nil || g.primary.id == 0 || linked[g.primary.id] {
			continue
		}
		g.display.Kind = g.primary.release.Kind
		if _, _, e = upsertTrackerHistory(ctx, tx, parent, g.display, g.primary.id, g.support, stamp); e != nil {
			return e
		}
	}
	for _, g := range correlated {
		if len(g.Sources) < 2 {
			continue
		}
		var supporting []int64
		for _, h := range g.History {
			if h != g.Primary {
				supporting = append(supporting, h)
			}
		}
		id, _, e := upsertTrackerHistory(ctx, tx, parent, g.Release, g.Primary, supporting, stamp)
		if e != nil {
			return e
		}
		if id != 0 {
			if e = mergeTrackerHistory(ctx, tx, parent, id, g.History, g.Release.Digest, stamp); e != nil {
				return e
			}
		}
	}
	return nil
}
