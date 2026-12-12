package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"os"
	"slices"
	"testing"
)

type protectionCase struct {
	Phase     string
	IDs       []int64  `json:"protected_ids"`
	Artifacts []string `json:"protected_artifacts"`
	Tasks     []struct {
		Kind, State     string
		Payload, Result json.RawMessage
	}
	Merged struct {
		Kept               []string
		Protected, Deleted int
	}
}

func protectionCases(t *testing.T) []protectionCase {
	t.Helper()
	data, e := os.ReadFile("../../../compat/candidates/retention_protection.json")
	if e != nil {
		t.Fatal(e)
	}
	var out []protectionCase
	if e = json.Unmarshal(data, &out); e != nil || len(out) != 3 {
		t.Fatal(e)
	}
	return out
}
func expectRefs(t *testing.T, tx *sql.Tx, c protectionCase) taskReferences {
	t.Helper()
	r, e := activeTaskReferences(t.Context(), tx)
	if e != nil {
		t.Fatal(e)
	}
	if !slices.Equal(slices.Sorted(maps.Keys(r.ids)), c.IDs) || !slices.Equal(slices.Sorted(maps.Keys(r.artifacts)), c.Artifacts) {
		t.Fatalf("%s: protection set changed", c.Phase)
	}
	return r
}
func TestTaskReferencesFromRelease(t *testing.T) {
	for _, c := range protectionCases(t) {
		t.Run(c.Phase, func(t *testing.T) {
			q, _ := newTestQueue(t)
			for i, row := range c.Tasks {
				var result any
				if string(row.Result) != "null" {
					result = string(row.Result)
				}
				execQueue(t, q, `INSERT INTO tasks(kind,resource_key,dedupe_key,target_label,payload,result,state,max_retries,due_at,created_at,updated_at) VALUES(?,?,?,'fixture',?,?,?,0,0,0,0)`, row.Kind, i, i, string(row.Payload), result, row.State)
			}
			tx, e := q.db.BeginTx(t.Context(), nil)
			if e != nil {
				t.Fatal(e)
			}
			defer tx.Rollback()
			expectRefs(t, tx, c)
		})
	}
}
func TestMalformedActiveTaskPreventsRetention(t *testing.T) {
	q, _ := newTestQueue(t)
	execQueue(t, q, `INSERT INTO tasks(kind,resource_key,dedupe_key,target_label,payload,state,max_retries,due_at,created_at,updated_at) VALUES('deploy','large','large','fixture','{"tracker_release_history_id":[9007199254740993]}','queued',0,0,0,0)`)
	tx, e := q.db.BeginTx(t.Context(), nil)
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback()
	r, e := activeTaskReferences(t.Context(), tx)
	if e != nil || !r.ids[9007199254740993] || r.ids[9007199254740992] {
		t.Fatal("lost exact history ID", e)
	}
	if _, e = tx.Exec(`UPDATE tasks SET result='{' WHERE resource_key='large'`); e != nil {
		t.Fatal(e)
	}
	if _, e = activeTaskReferences(t.Context(), tx); e == nil {
		t.Fatal("malformed task data must stop cleanup")
	}
}
func TestReleasedMergedProtection(t *testing.T) {
	dir := os.Getenv("RT_PROTECTION_TEST_DB")
	if dir == "" {
		t.Skip("use RT_PROTECTION_READBACK=1 with compat/run-oracle.sh retention-protection")
	}
	ctx := t.Context()
	q, e := OpenQueue(ctx, dir)
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	t.Run("rollback", func(t *testing.T) {
		const links = `SELECT COUNT(*) FROM tracker_release_history_sources`
		before := 0
		if e := q.db.QueryRow(links).Scan(&before); e != nil {
			t.Fatal(e)
		}
		var reached bool
		e := q.transaction(ctx, func(tx *sql.Tx) error {
			var tracker int64
			if e := tx.QueryRow(`SELECT id FROM aggregate_trackers WHERE name='history'`).Scan(&tracker); e != nil {
				return e
			}
			if _, _, e := pruneMergedHistory(ctx, tx, tracker, taskReferences{}); e == nil {
				t.Fatal("missing protection treated as permission to prune")
			}
			if _, e := tx.Exec(`UPDATE tasks SET state='succeeded' WHERE kind IN ('deploy','recover');UPDATE tracker_release_history SET merged_into_tracker_release_history_id=(SELECT id FROM tracker_release_history WHERE version='3.0') WHERE version='1.0';CREATE TEMP TRIGGER retention_failure BEFORE DELETE ON tracker_release_history BEGIN SELECT RAISE(ABORT,'forced retention failure'); END;`); e != nil {
				return e
			}
			r, e := activeTaskReferences(ctx, tx)
			if e != nil {
				return e
			}
			_, _, e = pruneMergedHistory(ctx, tx, tracker, r)
			reached = true
			return e
		})
		if !reached || e == nil {
			t.Fatalf("rollback injection: %v", e)
		}
		var after int
		if e = q.db.QueryRow(links).Scan(&after); e != nil || after != before {
			t.Fatalf("partial removal after rollback: %d => %d, %v", before, after, e)
		}
		eqQuery(t, q, "1", `SELECT COUNT(*) FROM tasks WHERE kind='deploy' AND state='queued'`)
	})
	for _, c := range protectionCases(t) {
		t.Run(c.Phase, func(t *testing.T) {
			tx, e := q.db.BeginTx(ctx, nil)
			if e != nil {
				t.Fatal(e)
			}
			defer tx.Rollback()
			var tracker int64
			if e = tx.QueryRow(`SELECT id FROM aggregate_trackers WHERE name='history'`).Scan(&tracker); e != nil {
				t.Fatal(e)
			}
			if _, e = tx.Exec(`UPDATE tasks SET state='succeeded' WHERE (target_label='queued' AND ?!='both') OR (target_label='needs_attention' AND ?='settled')`, c.Phase, c.Phase); e != nil {
				t.Fatal(e)
			}
			r := expectRefs(t, tx, c)
			if _, e = tx.Exec(`UPDATE tracker_release_history AS h SET merged_into_tracker_release_history_id=(SELECT id FROM tracker_release_history WHERE aggregate_tracker_id=h.aggregate_tracker_id AND version=CASE h.version WHEN '2.0' THEN '1.0' WHEN '1.0' THEN '3.0' END) WHERE aggregate_tracker_id=? AND version IN ('1.0','2.0')`, tracker); e != nil {
				t.Fatal(e)
			}
			before := retentionTaskState(t, ctx, tx)
			del, prot, e := pruneMergedHistory(ctx, tx, tracker, r)
			if e != nil || del != c.Merged.Deleted || prot != c.Merged.Protected {
				t.Fatalf("pruned %d protected %d, expected %+v: %v", del, prot, c.Merged, e)
			}
			if retentionTaskState(t, ctx, tx) != before {
				t.Fatal("retention mutated tasks")
			}
			var count int
			if e = tx.QueryRow(`SELECT COUNT(*) FROM pragma_foreign_key_check`).Scan(&count); e != nil || count != 0 {
				t.Fatal("foreign key mismatch", e)
			}
			rs, e := tx.Query(`SELECT version FROM tracker_release_history WHERE aggregate_tracker_id=? ORDER BY id`, tracker)
			if e != nil {
				t.Fatal(e)
			}
			defer rs.Close()
			var kept []string
			for rs.Next() {
				var v string
				if e = rs.Scan(&v); e != nil {
					t.Fatal(e)
				}
				kept = append(kept, v)
			}
			if e = rs.Err(); e != nil || !slices.Equal(kept, c.Merged.Kept) {
				t.Fatal(kept, e)
			}
		})
	}
}
func retentionTaskState(t *testing.T, ctx context.Context, tx *sql.Tx) string {
	t.Helper()
	var s string
	e := tx.QueryRowContext(ctx, `SELECT json_group_array(json_array(id,kind,state,payload,result,updated_at) ORDER BY id) FROM tasks`).Scan(&s)
	if e != nil {
		t.Fatal(e)
	}
	return s
}
