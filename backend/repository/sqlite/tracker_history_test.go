package sqlite

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend/domain/selection"
)

func TestTrackerHistoryScope(t *testing.T) {
	q, _ := newTestQueue(t)
	ctx := t.Context()
	execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(71,'one','now','now'),(72,'other','now','now');INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,created_at,updated_at) VALUES(10,71,'git','github','now','now');INSERT INTO source_fetch_runs(id,tracker_source_id,trigger_mode,started_at,status,created_at) VALUES(30,10,'manual','now','running','now')`)
	c := selection.Candidate{Kind: "github", Release: discovery.Release{Tag: "v1", Version: "1", Name: "One"}}
	var sid, id int64
	if err := q.transaction(ctx, func(tx *sql.Tx) error {
		ids, e := appendSourceHistory(ctx, tx, 10, 30, []selection.Candidate{c}, "now")
		if e != nil {
			return e
		}
		sid = ids["1"]
		id, _, e = upsertTrackerHistory(ctx, tx, 71, c, sid, nil, "now")
		return e
	}); err != nil {
		t.Fatal(err)
	}
	for _, wrong := range []func(*sql.Tx) error{
		func(tx *sql.Tx) error { _, _, err := upsertTrackerHistory(ctx, tx, 72, c, sid, nil, "now"); return err },
		func(tx *sql.Tx) error { return mergeTrackerHistory(ctx, tx, 72, id, []int64{sid}, nil, "now") },
		func(tx *sql.Tx) error { return mergeTrackerHistory(ctx, tx, 71, id+9, []int64{sid}, nil, "now") },
	} {
		if e := q.transaction(ctx, wrong); e == nil {
			t.Fatal("accepted foreign history")
		}
	}
	execQueue(t, q, `INSERT INTO tracker_release_history(id,aggregate_tracker_id,identity_key,immutable_key,version,primary_source_release_history_id,merged_into_tracker_release_history_id,created_at) VALUES (40,71,'moving','moving','2',?,?, 'now'),(41,71,'older','older','3',?,40,'now')`, sid, id, sid)
	if err := checkBaseline(ctx, q.db); err != nil {
		t.Fatalf("valid chain: %v", err)
	}
	execQueue(t, q, `UPDATE tracker_release_history SET aggregate_tracker_id=72 WHERE id=40`)
	var count int
	if err := q.db.QueryRowContext(ctx, `SELECT count(*) FROM (`+invalidHistoryMergesSQL+`)`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("foreign parent and descendant: %d, %v", count, err)
	}
	execQueue(t, q, `UPDATE tracker_release_history SET aggregate_tracker_id=71 WHERE id=40`)
	execQueue(t, q, `UPDATE tracker_release_history SET merged_into_tracker_release_history_id=id WHERE id=?`, id)
	if e := checkBaseline(ctx, q.db); !errors.Is(e, errMerge) {
		t.Fatal(e)
	}
}

func TestReleasedTrackerHistory(t *testing.T) {
	dir := os.Getenv("RT_TRACKER_HISTORY_DB")
	if dir == "" {
		t.Skip("set RT_TRACKER_HISTORY_DB to run tracker-history readback")
	}
	ctx := t.Context()
	var steps []struct {
		Kind, Phase, Stamp string
		Args               struct {
			Parent     int64
			Source     int64
			Bound      map[int64]*string
			Runs       map[int64]int64
			Observed   string
			Items      []selection.Candidate
			Item       selection.Candidate
			Primary    int64   `json:"primary_source_release_history_id"`
			Supporting []int64 `json:"supporting_source_release_history_ids"`
			SourceType string  `json:"source_type"`
			Aggregate  int64   `json:"aggregate_tracker_id"`
			Canonical  int64   `json:"canonical_tracker_release_history_id"`
			Sources    []int64 `json:"source_history_ids"`
			Digest     *string `json:"artifact_digest"`
		}
		Tracker    int64
		Correlated []correlatedHistory
		Tables     map[string][]map[string]any
		Previous   []map[string]any
		Result     []any
	}
	data, e := os.ReadFile(filepath.Join(dir, "steps.json"))
	if e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal(data, &steps); e != nil || len(steps) < 6 {
		t.Fatal(len(steps), e)
	}
	divergences := 0
	refusedCyclicProjection := 0
	for i, s := range steps {
		t.Run(fmt.Sprintf("%d/%s/%s", i, s.Phase, s.Kind), func(t *testing.T) {
			q, e := OpenQueue(ctx, filepath.Join(dir, strconv.Itoa(i)))
			if s.Kind == "projection" && s.Phase == "primary-change" {
				if q != nil {
					q.Close()
				}
				if !errors.Is(e, errMerge) {
					t.Fatalf("expected released cyclic history rejection, got %v", e)
				}
				refusedCyclicProjection++
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			defer q.Close()
			err := q.transaction(ctx, func(tx *sql.Tx) error {
				before := retentionTaskState(t, ctx, tx)
				if s.Kind == "projection" || s.Kind == "partial-state" && s.Phase == "partial-failure" {
					published, e := publishCheckedProjection(ctx, tx, s.Tracker, s.Args.Runs, s.Stamp)
					if e != nil {
						return e
					}
					if published != (s.Kind == "projection") {
						t.Fatal("unexpected publish decision", published, s.Phase)
					}
				}
				if s.Kind == "partial-state" {
					for id, want := range s.Args.Bound {
						p, init, e := boundSelection(ctx, tx, id, "stable")
						if e != nil || !init || want == nil && p != nil || want != nil && (p == nil || p["version"] != *want) {
							t.Fatal(id, p, init, want, e)
						}
					}
				}
				if s.Kind == "observations" {
					ids, e := replaceSourceObservations(ctx, tx, s.Tracker, s.Args.Source, s.Args.Items, s.Args.Observed, s.Stamp)
					if e != nil {
						return e
					}
					if len(ids) != len(s.Result) {
						t.Fatal(ids, s.Result)
					}
					for j, id := range ids {
						if float64(id) != s.Result[j] {
							t.Fatal(ids, s.Result)
						}
					}
				}
				if s.Kind == "rebuild" {
					if err := rebuildCanonical(ctx, tx, s.Tracker, s.Stamp); err != nil {
						return err
					}
				}
				got, e := correlatedHistoryCandidates(ctx, tx, s.Tracker)
				if e != nil {
					return e
				}
				actual, err := json.Marshal(got)
				if err != nil {
					return err
				}
				expected, err := json.Marshal(s.Correlated)
				if err != nil {
					return err
				}
				if !bytes.Equal(actual, expected) {
					t.Fatalf("correlations: got %s; released %s", actual, expected)
				}
				a := s.Args
				switch s.Kind {
				case "correlations", "rebuild", "observations", "projection", "partial-state": // No tracker audit write.
				case "upsert":
					a.Item.Kind = a.SourceType
					id, fresh, e := upsertTrackerHistory(ctx, tx, a.Parent, a.Item, a.Primary, a.Supporting, s.Stamp)
					if e != nil {
						return e
					}
					if len(s.Result) != 2 || float64(id) != s.Result[0] || fresh != s.Result[1] {
						t.Fatal(id, fresh, s.Result)
					}
				case "merge":
					if e := mergeTrackerHistory(ctx, tx, a.Aggregate, a.Canonical, a.Sources, a.Digest, s.Stamp); e != nil {
						return e
					}
					for _, row := range s.Tables["tracker_release_history"] {
						if row["id"] == float64(a.Canonical) && row["merged_into_tracker_release_history_id"] != nil {
							if s.Phase != "primary-change" || row["identity_key"] != "b2" {
								t.Fatal("unexplained difference", row)
							}
							row["merged_into_tracker_release_history_id"] = nil
							divergences++
						}
					}
				default:
					t.Fatal(s.Kind)
				}
				for table := range s.Tables {
					want := s.Tables[table]
					if s.Kind == "projection" && table == "tracker_channel_selections" {
						// Requested sources match the released refresh; untouched ones must match the input.
						scoped := make([]map[string]any, 0, len(want))
						for _, row := range want {
							if _, ok := s.Args.Runs[int64(row["tracker_source_id"].(float64))]; ok {
								scoped = append(scoped, row)
							}
						}
						for _, row := range s.Previous {
							if _, ok := s.Args.Runs[int64(row["tracker_source_id"].(float64))]; !ok {
								scoped = append(scoped, row)
							}
						}
						sort.SliceStable(scoped, func(i, j int) bool {
							a, b := scoped[i], scoped[j]
							if a["aggregate_tracker_id"] != b["aggregate_tracker_id"] {
								return a["aggregate_tracker_id"].(float64) < b["aggregate_tracker_id"].(float64)
							}
							return a["tracker_source_id"].(float64) < b["tracker_source_id"].(float64)
						})
						want = scoped
					}
					if s.Kind == "projection" && s.Phase == "third-only" && table == "tracker_current_releases" {
						var current string
						if e := tx.QueryRow(`SELECT group_concat(version) FROM tracker_current_releases WHERE aggregate_tracker_id=?`, s.Tracker).Scan(&current); e != nil || current != "1.0" {
							t.Fatal("unrelated check published A", current, e)
						}
						for key, version := range map[string]string{"left": "", "right": "1.0", "third": "1.0"} {
							var id int64
							if e := tx.QueryRow(`SELECT id FROM aggregate_tracker_sources WHERE aggregate_tracker_id=? AND source_key=?`, s.Tracker, key).Scan(&id); e != nil {
								t.Fatal(e)
							}
							target, initialized, e := boundSelection(ctx, tx, id, "stable")
							if e != nil || !initialized || str(target["version"]) != version {
								t.Fatal(key, target, initialized, e)
							}
						}
						continue
					}
					compareAuditTable(t, tx, table, want)
				}
				if before != retentionTaskState(t, ctx, tx) {
					t.Fatal("changed protected work")
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if err = checkBaseline(ctx, q.db); err != nil {
				t.Fatal(err)
			}
		})
	}
	if refusedCyclicProjection != 1 {
		t.Fatal("missing released cyclic projection")
	}
	if divergences != 1 {
		t.Fatalf("unexpected number of corrected merge roots: %d", divergences)
	}
	for _, bad := range []string{"cycle", "restored-cycle"} {
		path := filepath.Join(dir, bad)
		p, e := OpenPreview(ctx, path)
		if p != nil {
			p.Close()
		}
		if !errors.Is(e, errMerge) {
			t.Fatal(bad, e)
		}
		q, e := OpenQueue(ctx, path)
		if q != nil {
			q.Close()
		}
		if !errors.Is(e, errMerge) {
			t.Fatal(bad, e)
		}
	}
}
