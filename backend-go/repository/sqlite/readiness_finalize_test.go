package sqlite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestReleasedReadinessFinalization(t *testing.T) {
	root := os.Getenv("RT_FINALIZE_DIR")
	if root == "" {
		t.Skip("requires readiness-handoff oracle")
	}
	var cases []struct {
		File, Outcome               string
		Task, Run, Executor, Finish int64
		Expected                    map[string]map[string]any
	}
	b, e := os.ReadFile(filepath.Join(root, "final.json"))
	if e != nil {
		t.Fatal(e)
	}
	if json.Unmarshal(b, &cases) != nil || len(cases) != 6 {
		t.Fatal("incomplete oracle")
	}
	for _, v := range cases {
		t.Run(v.Outcome, func(t *testing.T) {
			ctx := t.Context()
			dir := t.TempDir()
			for name, src := range map[string]string{"releases.db": v.File, "system-secrets.json": "system-secrets.json"} {
				b, e := os.ReadFile(filepath.Join(root, src))
				if e != nil {
					t.Fatal(e)
				}
				if e = os.WriteFile(filepath.Join(dir, name), b, 0600); e != nil {
					t.Fatal(e)
				}
			}
			q, e := OpenQueue(ctx, dir)
			if e != nil {
				t.Fatal(e)
			}
			defer q.Close()
			q.now = func() time.Time { return time.Unix(v.Finish, 0) }
			execQueue(t, q, `CREATE TRIGGER fail_intent BEFORE INSERT ON executor_notification_intents BEGIN SELECT RAISE(ABORT,'fixture'); END`)
			if ok, e := q.FinalizeReadiness(ctx); ok || e == nil {
				t.Fatal("injected finalization succeeded")
			}
			eqQuery(t, q, "health_checking", `SELECT status FROM executor_run_history WHERE id=?`, v.Run)
			eqQuery(t, q, "running", `SELECT state FROM tasks WHERE id=?`, v.Task)
			execQueue(t, q, `DROP TRIGGER fail_intent`)
			if ok, e := q.FinalizeReadiness(ctx); !ok || e != nil {
				t.Fatal(ok, e)
			}
			if ok, e := q.FinalizeReadiness(ctx); ok || e != nil {
				t.Fatal("repeated settlement", e)
			}
			for k, query := range map[string]string{"task": "SELECT state,error_code,message,result FROM tasks WHERE id=?", "attempt": "SELECT state,result FROM task_attempts WHERE task_id=?", "run": "SELECT status,message,from_version,to_version,diagnostics FROM executor_run_history WHERE id=?", "executor": "SELECT last_result,last_error,last_version FROM executor_status WHERE executor_id=?", "observation": "SELECT state,outcome FROM deployment_observations WHERE task_id=?", "intent": "SELECT final_result,payload,notify_health_result FROM executor_notification_intents WHERE run_id=?"} {
				id := v.Task
				if k == "run" || k == "intent" {
					id = v.Run
				} else if k == "executor" {
					id = v.Executor
				}
				e = q.transaction(ctx, func(tx *sql.Tx) error {
					m, e := modelRow(ctx, tx, query, id)
					if e != nil {
						return e
					}
					for _, field := range []string{"result", "diagnostics", "payload"} {
						if s, ok := m[field].(string); ok {
							var x any
							if e := json.Unmarshal([]byte(s), &x); e != nil {
								return e
							}
							m[field] = x
						}
					}
					bb, _ := json.Marshal(m)
					var got map[string]any
					json.Unmarshal(bb, &got)
					if !reflect.DeepEqual(got, v.Expected[k]) {
						t.Errorf("%s differs: %v want %v", k, got, v.Expected[k])
						return errors.New("differential mismatch")
					}
					return nil
				})
				if e != nil {
					t.Fatal(e)
				}
			}
		})
	}
}
