package sqlite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/version"
)

var quotaTables = map[string]string{
	"history": `SELECT id,version,merged_into_tracker_release_history_id FROM tracker_release_history ORDER BY id`, "links": `SELECT tracker_release_history_id,source_release_history_id FROM tracker_release_history_sources ORDER BY 1,2`, "tombstones": `SELECT identity_key,retention_count FROM tracker_release_history_tombstones ORDER BY 1`, "source": `SELECT id,tag_name FROM source_release_history ORDER BY id`, "aliases": `SELECT id,alias FROM source_release_aliases ORDER BY id`, "alias_obs": `SELECT source_fetch_run_id,source_release_alias_id FROM source_release_alias_run_observations ORDER BY 1,2`, "observations": `SELECT source_fetch_run_id,source_release_history_id FROM source_release_run_observations ORDER BY 1,2`, "current": `SELECT tracker_release_history_id FROM tracker_current_releases ORDER BY 1`, "fk": `PRAGMA foreign_key_check`}

func auditRows(t *testing.T, tx *sql.Tx, q string) string {
	t.Helper()
	rows, e := tx.Query(q)
	if e != nil {
		t.Fatal(e)
	}
	defer rows.Close()
	cols, e := rows.Columns()
	if e != nil {
		t.Fatal(e)
	}
	out := [][]any{}
	for rows.Next() {
		v := make([]any, len(cols))
		p := make([]any, len(cols))
		for i := range v {
			p[i] = &v[i]
		}
		if e = rows.Scan(p...); e != nil {
			t.Fatal(e)
		}
		out = append(out, v)
	}
	if e = rows.Err(); e != nil {
		t.Fatal(e)
	}
	b, e := json.Marshal(out)
	if e != nil {
		t.Fatal(e)
	}
	return string(b)
}
func TestReleasedQuota(t *testing.T) {
	root := os.Getenv("RT_QUOTA_TEST_DB")
	if root == "" {
		t.Skip("use RT_QUOTA_READBACK=1 with compat/run-oracle.sh retention-quota")
	}
	for _, name := range []string{"overlap", "separate", "legacy", "latest-run", "two-sources", "old-current", "uninitialized-current", "stale-selection", "parent-outside-quota"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			dir := filepath.Join(root, name)
			q, e := OpenQueue(ctx, dir)
			if e != nil {
				t.Fatal(e)
			}
			defer q.Close()
			var want struct {
				Channels                                         [][]any
				Protected, Deleted, Links, Sources, Observations int
				Tables                                           map[string]any
			}
			b, e := os.ReadFile(filepath.Join(dir, "expected.json"))
			if e != nil {
				t.Fatal(e)
			}
			if e = json.Unmarshal(b, &want); e != nil {
				t.Fatal(e)
			}
			tx, e := q.db.BeginTx(ctx, nil)
			if e != nil {
				t.Fatal(e)
			}
			defer tx.Rollback()
			var tracker int64
			if e = tx.QueryRow(`SELECT id FROM aggregate_trackers WHERE name='history'`).Scan(&tracker); e != nil {
				t.Fatal(e)
			}
			before := retentionTaskState(t, ctx, tx)
			const inventory = `SELECT tracker_source_id,tag_name,payload,confirmed FROM source_current_candidates ORDER BY 1,2`
			stored := auditRows(t, tx, inventory)
			now := time.Unix(1700000000, 0)
			if name == "overlap" {
				beforeLinks := auditRows(t, tx, quotaTables["links"])
				if _, e = tx.Exec(`SAVEPOINT forced; CREATE TEMP TRIGGER abort_prune BEFORE DELETE ON source_release_history BEGIN SELECT RAISE(ABORT,'forced delete failure'); END`); e != nil {
					t.Fatal(e)
				}
				if _, e = pruneTrackerHistory(ctx, tx, tracker, 1, now); e == nil {
					t.Fatal("fault did not interrupt pruning")
				}
				if _, e = tx.Exec(`ROLLBACK TO forced;RELEASE forced`); e != nil {
					t.Fatal(e)
				}
				if auditRows(t, tx, quotaTables["links"]) != beforeLinks || auditRows(t, tx, quotaTables["tombstones"]) != "[]" {
					t.Fatal("failed cleanup left tombstones or removed links")
				}
			}
			got, e := pruneTrackerHistory(ctx, tx, tracker, 1, now)
			if e != nil {
				t.Fatal(e)
			}
			if before != retentionTaskState(t, ctx, tx) || stored != auditRows(t, tx, inventory) {
				t.Fatal("cleanup changed active work or inventory")
			}
			if len(got.Channels) != len(want.Channels) {
				t.Fatal(got, want.Channels)
			}
			for i, c := range got.Channels {
				if !reflect.DeepEqual([]any{float64(c.Source), c.Key, float64(c.Count)}, want.Channels[i]) {
					t.Fatal(c, want.Channels[i])
				}
			}
			if name == "parent-outside-quota" {
				if got.Deleted != 0 || got.Protected != 2 || auditRows(t, tx, quotaTables["history"]) != `[[1,"1.0",null],[2,"2.0",1],[3,"3.0",null]]` || auditRows(t, tx, quotaTables["fk"]) != "[]" {
					t.Fatal("lost protected canonical endpoint", got)
				}
				for _, copy := range []string{"repaired-frozen", "restored-frozen"} {
					p, e := OpenPreview(ctx, filepath.Join(dir, copy))
					if e != nil {
						t.Fatalf("%s after released repair: %v", copy, e)
					}
					p.Close()
				}
				if p, e := OpenPreview(ctx, filepath.Join(dir, "broken-frozen")); !errors.Is(e, errRelations) {
					if p != nil {
						p.Close()
					}
					t.Fatalf("damaged release must fail preflight: %v", e)
				}
				if _, e = tx.Exec(`UPDATE tasks SET state='succeeded' WHERE kind='recover'`); e != nil {
					t.Fatal(e)
				}
				got, e = pruneTrackerHistory(ctx, tx, tracker, 1, now)
				if e != nil || got.Deleted != 2 || auditRows(t, tx, quotaTables["history"]) != `[[3,"3.0",null]]` {
					t.Fatal(got, e)
				}
				return
			}
			if got.Protected != want.Protected || got.Deleted != want.Deleted || got.Links != want.Links || got.Sources != want.Sources || got.Observations != want.Observations {
				t.Fatal(got, want)
			}
			for k, query := range quotaTables {
				expected, e := json.Marshal(want.Tables[k])
				if e != nil {
					t.Fatal(e)
				}
				if v := auditRows(t, tx, query); v != string(expected) {
					t.Fatalf("%s: %s != %s", k, v, expected)
				}
			}
			repeat, e := pruneTrackerHistory(ctx, tx, tracker, 1, now)
			if e != nil || repeat.Deleted != 0 || repeat.Sources != 0 {
				t.Fatal(repeat, e)
			}
		})
	}
}
func TestQuotaCountsOverlapsAndIsolatesInvalidSource(t *testing.T) {
	item := func(id, source int64, tag string) auditItem {
		return auditItem{id: id, Candidate: version.Candidate{Kind: "container", Tag: tag, Version: tag, Source: source}}
	}
	rows := []auditHistory{{auditItem: item(3, 1, "3.0"), aliases: []auditItem{item(3, 2, "0.1")}}, {auditItem: item(2, 1, "2.0")}, {auditItem: item(1, 1, "1.0")}, {auditItem: item(4, 2, "9.0")}}
	var cs []quotaChannel
	for i, raw := range []string{`{"release_channels":[{"release_channel_key":"all"},{"release_channel_key":"also","include_pattern":"^3"}]}`, `{"release_channels":[{"release_channel_key":"bad","exclude_pattern":"["}]}`} {
		cols, e := channelColumns(raw, int64(i+1))
		if e != nil {
			t.Fatal(e)
		}
		for _, c := range cols {
			cs = append(cs, quotaChannel{c, "container"})
		}
	}
	refs := taskReferences{ids: map[int64]bool{1: true}, artifacts: map[string]bool{}}
	p, e := planAuditQuota(rows, cs, refs, 1)
	if e != nil || !slices.Equal(p.Remove, []int64{2}) || p.Protected != 2 || !slices.Equal(p.Channels, []quotaBucket{{1, "all", 1}, {1, "also", 1}, {2, "bad", 0}}) {
		t.Fatal(p, e)
	}
}
