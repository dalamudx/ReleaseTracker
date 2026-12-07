package sqlite

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/readiness"
)

func TestReleasedReadinessRecheck(t *testing.T) {
	root := os.Getenv("RT_FINALIZE_DIR")
	if root == "" {
		t.Skip("requires readiness-handoff oracle")
	}
	var v struct {
		At                 float64
		Parent, Child, Run int64
		Sample, Expected   fields
	}
	read := func(name string) []byte {
		t.Helper()
		b, e := os.ReadFile(filepath.Join(root, name))
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	if err := json.Unmarshal(read("recheck.json"), &v); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"resume", "changed_parent", "abort_parent_update"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			for name, src := range map[string]string{"releases.db": "recheck.db", "system-secrets.json": "system-secrets.json"} {
				if err := os.WriteFile(filepath.Join(dir, name), read(src), 0600); err != nil {
					t.Fatal(err)
				}
			}
			ctx := t.Context()
			q, err := OpenQueue(ctx, dir)
			if err != nil {
				t.Fatal(err)
			}
			defer q.Close()
			q.now = func() time.Time { return time.Unix(0, int64(v.At*1e9)) }
			execQueue(t, q, `INSERT INTO executor_run_history(id,executor_id,status,started_at,created_at,diagnostics) SELECT id+1,executor_id,'success',started_at,created_at,'{"newer":true}' FROM executor_run_history WHERE id=?`, v.Run)
			if _, err := q.RecoverExpired(ctx, true); err != nil {
				t.Fatal(err)
			}
			if c, err := q.Claim(ctx, "recover", time.Minute, 1); err != nil || c != nil {
				t.Fatal("observation reclaimed", err, c)
			}
			original := func() string {
				t.Helper()
				var s string
				if e := q.db.QueryRow(`SELECT json_array(state,attempts,json_extract(result,'$.health_check')) FROM tasks WHERE id=?`, v.Parent).Scan(&s); e != nil {
					t.Fatal(e)
				}
				return s
			}()
			if mode == "abort_parent_update" {
				execQueue(t, q, `CREATE TRIGGER reject_recheck BEFORE UPDATE ON tasks WHEN NEW.kind='deploy' BEGIN SELECT RAISE(ABORT,'fixture');END`)
			}
			calls := 0
			ok, err := q.ObserveReadiness(ctx, func(context.Context, readiness.Object, readiness.Object) (readiness.Object, error) {
				calls++
				if mode == "changed_parent" {
					execQueue(t, q, `UPDATE deployment_observations SET state='waiting' WHERE task_id=?`, v.Parent)
				}
				return v.Sample, nil
			})
			if calls != 1 || ok != (mode == "resume") || (err != nil) != (mode == "abort_parent_update") {
				t.Fatal(calls, ok, err)
			}
			eqQuery(t, q, original, `SELECT json_array(state,attempts,json_extract(result,'$.health_check')) FROM tasks WHERE id=?`, v.Parent)
			eqQuery(t, q, `success:{"newer":true}`, `SELECT status||':'||diagnostics FROM executor_run_history WHERE id=?`, v.Run+1)
			if !ok {
				eqQuery(t, q, "pending", `SELECT json_extract(result,'$.health_check.outcome') FROM tasks WHERE id=?`, v.Child)
				eqQuery(t, q, "1", `SELECT result IS NULL OR result='{}' FROM deployment_observations WHERE task_id=?`, v.Child)
				return
			}
			for _, query := range []struct {
				sql string
				id  int64
			}{{`SELECT json_extract(result,'$.health_recheck') FROM tasks WHERE id=?`, v.Parent}, {`SELECT json_extract(result,'$.health_check') FROM tasks WHERE id=?`, v.Child}, {`SELECT json_extract(diagnostics,'$.health_recheck') FROM executor_run_history WHERE id=?`, v.Run}, {`SELECT result FROM deployment_observations WHERE task_id=?`, v.Child}} {
				var raw string
				var got fields
				if e := q.db.QueryRow(query.sql, query.id).Scan(&raw); e != nil {
					t.Fatal(e)
				}
				if e := json.Unmarshal([]byte(raw), &got); e != nil || !reflect.DeepEqual(got, v.Expected) {
					t.Fatalf("got %v want %v", got, v.Expected)
				}
			}
		})
	}
}
