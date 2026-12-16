package sqlite

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/dalamudx/ReleaseTracker/backend/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/taskmgmt"
	"github.com/gin-gonic/gin"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/usecase/readiness"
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
	for _, mode := range []string{"resume", "claim", "changed_parent", "abort_parent_update"} {
		t.Run(mode, func(t *testing.T) {
			v := v
			dir := t.TempDir()
			file := "recheck.db"
			if mode == "claim" {
				file = "before-recheck.db"
			}
			for name, src := range map[string]string{"releases.db": file, "system-secrets.json": "system-secrets.json"} {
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
			if mode == "claim" {
				q.now = func() time.Time { return time.Unix(0, int64((v.At-1)*1e9)) }
				// Start with the released queue row, then exercise deduplication and creation through the real administrator route.
				token := fixtureApprover(t, q)
				router := gin.New()
				controller.RegisterTaskCommands(router, q)
				post := func(id int64, token string, status int) taskmgmt.Receipt {
					t.Helper()
					req := httptest.NewRequest("POST", fmt.Sprintf("/api/tasks/%d/recheck", id), nil)
					req.Header.Set("Authorization", "Bearer "+token)
					rr := httptest.NewRecorder()
					router.ServeHTTP(rr, req)
					if rr.Code != status {
						t.Fatalf("recheck: %d %s", rr.Code, rr.Body.String())
					}
					var r taskmgmt.Receipt
					if status == 202 {
						if err := json.Unmarshal(rr.Body.Bytes(), &r); err != nil {
							t.Fatal(err)
						}
					}
					return r
				}
				post(v.Parent, "invalid", 401)
				execQueue(t, q, `UPDATE settings SET value='78' WHERE key='system.admin_user_id'`)
				post(v.Parent, token, 403)
				execQueue(t, q, `UPDATE settings SET value='77' WHERE key='system.admin_user_id'`)
				post(-1, token, 409)
				post(v.Child, token, 409)
				r := post(v.Parent, token, 202)
				if r.ID != v.Child || r.State != "queued" {
					t.Fatal("failed to join released recheck", r)
				}
				var releasedPayload string
				if e := q.db.QueryRow(`SELECT payload FROM tasks WHERE id=?`, v.Child).Scan(&releasedPayload); e != nil {
					t.Fatal(e)
				}
				execQueue(t, q, `UPDATE tasks SET state='cancelled' WHERE id=?`, v.Child)
				r = post(v.Parent, token, 202)
				if r.ID <= v.Child || r.State != "queued" {
					t.Fatal("missing fresh recheck", r)
				}
				eqQuery(t, q, releasedPayload, `SELECT payload FROM tasks WHERE id=?`, r.ID)
				if post(v.Parent, token, 202) != r {
					t.Fatal("duplicate recheck")
				}
				v.Child = r.ID
				c, e := q.Claim(ctx, "recover", time.Minute, 1)
				if c == nil || c.ID != v.Child || e != nil {
					t.Fatal("no recheck claim", e)
				}
				stale := *c
				stale.Owner = "expired-owner"
				if err := q.BeginReadinessRecheck(ctx, stale); err == nil {
					t.Fatal("accepted stale lease")
				}
				execQueue(t, q, `UPDATE executors SET name=name||'-changed' WHERE id=(SELECT json_extract(payload,'$.executor_id') FROM tasks WHERE id=?)`, c.ID)
				if err := q.BeginReadinessRecheck(ctx, *c); err != errPayloadChanged {
					t.Fatal("accepted a different executor configuration", err)
				}
				execQueue(t, q, `UPDATE executors SET name=substr(name,1,length(name)-8) WHERE id=(SELECT json_extract(payload,'$.executor_id') FROM tasks WHERE id=?)`, c.ID)
				execQueue(t, q, `CREATE TRIGGER reject_recheck_handoff BEFORE INSERT ON deployment_observations BEGIN SELECT RAISE(ABORT,'fixture');END`)
				if e = q.BeginReadinessRecheck(ctx, *c); e == nil {
					t.Fatal("handoff survived rejected insert")
				}
				eqQuery(t, q, "0:0", `SELECT attempts||':'||(SELECT count(*) FROM task_attempts WHERE task_id=tasks.id) FROM tasks WHERE id=?`, c.ID)
				execQueue(t, q, `DROP TRIGGER reject_recheck_handoff`)
				if e = q.BeginReadinessRecheck(ctx, *c); e != nil {
					t.Fatal(e)
				}
				if e = q.BeginReadinessRecheck(ctx, *c); e == nil {
					t.Fatal("spent recheck claim reused")
				}
				eqQuery(t, q, "1:1", `SELECT attempts||':'||(json_type(result,'$.mutation_started') IS NULL) FROM tasks WHERE id=?`, c.ID)
				q.now = func() time.Time { return time.Unix(0, int64(v.At*1e9)) }
			}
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
			if calls != 1 || ok != (mode == "resume" || mode == "claim") || (err != nil) != (mode == "abort_parent_update") {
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
			if mode == "claim" {
				if err := q.Close(); err != nil {
					t.Fatal(err)
				}
				reopened, err := OpenQueue(ctx, dir)
				if err != nil {
					t.Fatal(err)
				}
				defer reopened.Close()
				reopened.now = func() time.Time { return time.Unix(int64(v.At)+30, 0) }
				if _, err = reopened.RecoverExpired(ctx, true); err != nil {
					t.Fatal(err)
				}
				if ok, err := reopened.ObserveReadiness(ctx, func(context.Context, readiness.Object, readiness.Object) (readiness.Object, error) {
					return fields{"outcome": "unhealthy", "services": []any{}}, nil
				}); !ok || err != nil {
					t.Fatal("reopened recheck", ok, err)
				}
				if ok, err := reopened.FinalizeReadiness(ctx); !ok || err != nil {
					t.Fatal("recheck settlement", ok, err)
				}
				eqQuery(t, reopened, "failed:1", `SELECT state||':'||attempts FROM tasks WHERE id=?`, v.Child)
				eqQuery(t, reopened, original, `SELECT json_array(state,attempts,json_extract(result,'$.health_check')) FROM tasks WHERE id=?`, v.Parent)
				eqQuery(t, reopened, "0", `SELECT count(*) FROM executor_notification_intents WHERE final_result LIKE 'readiness_%'`)
			}
		})
	}
}

func TestReadinessRecheckChain(t *testing.T) {
	ctx := t.Context()
	q, token, _ := runExecutorFixture(t)
	now := time.Now()
	q.now = func() time.Time { return now }
	execQueue(t, q, `INSERT INTO executor_run_history(id,executor_id,started_at,finished_at,status,created_at) VALUES(1,1,'2026-01-01T00:00:00','2026-01-01T00:10:00','failed','now');
INSERT INTO executor_status(executor_id,last_result,updated_at) VALUES(1,'failed','now');
INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,payload,state,max_retries,attempts,due_at,created_at,updated_at,result) VALUES
(1,'deploy','readiness:1','original','demo','{"executor_id":1}','failed',0,1,0,0,0,'{"run_id":1,"mutation_complete":true,"health_check":{"outcome":"timeout"}}'),
(2,'deploy','deployment-mutations','next','demo','{"executor_id":1}','queued',0,0,0,0,0,NULL);
INSERT INTO deployment_observations(task_id,run_id,executor_id,resource_scope,executor_config,verification,finalization,started_at,deadline,due_at,state,outcome)
VALUES(1,1,1,'*','{"id":1,"deployment_environment_type":"docker","target_ref":{"mode":"container"}}','{"source":"original"}','{"status":"success"}',0,60,0,'completed','timeout')`)
	check := func(from int64, outcome string, legacy bool) int64 {
		t.Helper()
		r, err := q.RecheckReadiness(ctx, token, from)
		if err != nil {
			t.Fatal(err)
		}
		eqQuery(t, q, "1", `SELECT json_extract(payload,'$.observation_task_id') FROM tasks WHERE id=?`, r.ID)
		if legacy {
			execQueue(t, q, `UPDATE tasks SET payload=json_set(payload,'$.observation_task_id',?) WHERE id=?`, from, r.ID)
			execQueue(t, q, `UPDATE deployment_observations SET verification='{"source":"intermediate"}' WHERE task_id=?`, from)
		}
		if joined, err := q.RecheckReadiness(ctx, token, 1); err != nil || joined != r {
			t.Fatal("duplicate queued check", joined, err)
		}
		if err := q.BeginReadinessRecheck(ctx, *take(t, q, "recover", 1, r.ID)); err != nil {
			t.Fatal(err)
		}
		if joined, err := q.RecheckReadiness(ctx, token, from); err != nil || joined.ID != r.ID || joined.State != "running" {
			t.Fatal("duplicate running check", joined, err)
		}
		eqQuery(t, q, "1:1", `SELECT json_extract(t.payload,'$.observation_task_id')||':'||json_extract(o.finalization,'$.recheck_of') FROM tasks t JOIN deployment_observations o ON o.task_id=t.id WHERE t.id=?`, r.ID)
		for range 3 {
			ok, err := q.ObserveReadiness(ctx, func(_ context.Context, _ fields, v fields) (fields, error) {
				if v["source"] != "original" {
					t.Fatal("reused intermediate evidence")
				}
				return fields{"outcome": outcome, "services": []any{}}, nil
			})
			if !ok || err != nil {
				t.Fatal("probe", ok, err)
			}
			if done, err := q.FinalizeReadiness(ctx); err != nil {
				t.Fatal(err)
			} else if done {
				return r.ID
			}
			now = now.Add(20 * time.Second)
		}
		t.Fatal("check did not settle")
		return 0
	}
	first := check(1, "unsupported", false)
	second := check(first, "superseded", true)
	eqQuery(t, q, "failed:readiness_unsupported", `SELECT state||':'||error_code FROM tasks WHERE id=?`, first)
	eqQuery(t, q, "needs_attention", `SELECT state FROM tasks WHERE id=?`, second)
	take(t, q, "deploy", 1, 0)
	// An older run on the same executor must keep its independent lock.
	execQueue(t, q, `INSERT INTO executor_run_history(id,executor_id,started_at,finished_at,status,created_at) VALUES(-1,1,'2025-01-01T00:00:00','2025-01-01T00:10:00','failed','then');
INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,payload,state,max_retries,attempts,due_at,created_at,updated_at,result)
SELECT 50,kind,'readiness:50','other','demo',payload,state,0,1,0,0,0,json_set(result,'$.run_id',-1) FROM tasks WHERE id=?;
INSERT INTO deployment_observations(task_id,run_id,executor_id,resource_scope,executor_config,verification,finalization,started_at,deadline,due_at,state,outcome)
VALUES(50,-1,1,'*','{}','{}','{}',0,10,0,'blocked','unsupported')`, second)
	// Simulate duplicate blocked rows left by an older server.
	execQueue(t, q, `UPDATE tasks SET state='needs_attention' WHERE id=?`, first)
	for range 2 {
		if _, err := q.RecoverExpired(ctx, true); err != nil {
			t.Fatal(err)
		}
		eqQuery(t, q, "2", `SELECT count(*) FROM tasks WHERE state='needs_attention'`)
	}
	check(second, "unhealthy", false)
	take(t, q, "deploy", 1, 0)
	check(first, "healthy", false)
	eqQuery(t, q, "succeeded:timeout:healthy", `SELECT state||':'||json_extract(result,'$.initial_readiness_failure.outcome')||':'||json_extract(result,'$.health_recheck.outcome') FROM tasks WHERE id=1`)
	eqQuery(t, q, "success:4", `SELECT status||':'||json_array_length(diagnostics,'$.health_rechecks') FROM executor_run_history WHERE id=1`)
	eqQuery(t, q, "50", `SELECT group_concat(id) FROM tasks WHERE state='needs_attention'`)
	take(t, q, "deploy", 1, 0)
	execQueue(t, q, `UPDATE tasks SET state='failed' WHERE id=50`)
	if _, err := q.RecheckReadiness(ctx, token, first); err != taskmgmt.ErrReadinessRecheck {
		t.Fatal("reopened a successful deployment", err)
	}
	take(t, q, "deploy", 1, 2)
}
