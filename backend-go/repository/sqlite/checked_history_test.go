package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// Projection-only fixtures assert transaction boundaries independently of worker outcome formatting.
func (q *Queue) publishFetch(ctx context.Context, c Claim, runs []sourceRun) (bool, error) {
	var published bool
	e := q.transaction(ctx, func(tx *sql.Tx) error {
		now := q.now()
		p, e := ownedFetch(ctx, tx, c, now)
		if e != nil {
			return e
		}
		_, published, e = publishFetchTx(ctx, tx, c, p, runs, now)
		if e != nil {
			return e
		}
		return q.checkFetchCommit(ctx, tx, c)
	})
	return published && e == nil, e
}
func TestReleasedCheckedHistory(t *testing.T) {
	dir := os.Getenv("RT_TRACKER_HISTORY_DB")
	if dir == "" {
		t.Skip("requires released scheduler history oracle")
	}
	var cases []struct {
		Phase, Stamp string
		Tracker      int64
		Sources      []struct {
			Source, Run int64
			Items       []selection.Candidate
			Written     map[string]int64
		}
		Tables map[string][]map[string]any
	}
	raw, e := os.ReadFile(filepath.Join(dir, "checks.json"))
	if e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal(raw, &cases); e != nil || len(cases) != 11 {
		t.Fatal(len(cases), e)
	}
	ctx := t.Context()
	for _, s := range cases {
		t.Run(s.Phase, func(t *testing.T) {
			q, e := OpenQueue(ctx, filepath.Join(dir, "check-"+s.Phase))
			if e != nil {
				t.Fatal(e)
			}
			defer q.Close()
			e = q.transaction(ctx, func(tx *sql.Tx) error {
				var runs []sourceRun
				for _, input := range s.Sources {
					r := sourceRun{id: input.Run, source: input.Source}
					if input.Items != nil {
						var kind string
						h := checkedHistory{}
						if e := tx.QueryRowContext(ctx, `SELECT source_type,source_rank FROM aggregate_tracker_sources WHERE id=?`, r.source).Scan(&kind, &h.rank); e != nil {
							return e
						}
						var e error
						h.items, e = checkedHistoryItems(ctx, tx, r.source, kind, input.Items, input.Written)
						if e != nil {
							return e
						}
						r.history = &h
					}
					runs = append(runs, r)
				}
				slices.Reverse(runs)
				if e := reconcileCheckedHistory(ctx, tx, s.Tracker, runs, s.Stamp); e != nil {
					return e
				}
				if s.Phase == "primary-change" {
					fixed := 0
					for _, row := range s.Tables["tracker_release_history"] {
						if row["identity_key"] == "b2" && row["merged_into_tracker_release_history_id"] != nil {
							row["merged_into_tracker_release_history_id"] = nil
							fixed++
						}
					}
					if fixed != 1 {
						t.Fatal("missing released cycle")
					}
				}
				for _, table := range []string{"tracker_release_history", "tracker_release_history_sources"} {
					compareAuditTable(t, tx, table, s.Tables[table])
				}
				return nil
			})
			if e != nil {
				t.Fatal(e)
			}
		})
	}
}
