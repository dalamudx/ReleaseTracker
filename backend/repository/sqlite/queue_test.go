package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func point[T any](v T) *T { return &v }
func newTestQueue(t *testing.T) (*Queue, string) {
	t.Helper()
	dir, _ := schemaFixture(t, true)
	q, e := OpenQueue(t.Context(), dir)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { q.Close() })
	return q, dir
}
func addWork(t *testing.T, q *Queue, in EnqueueRequest, at time.Time) int64 {
	t.Helper()
	id, e := q.Enqueue(t.Context(), in, at)
	if e != nil {
		t.Fatal(e)
	}
	return id
}
func taskReq(kind, resource, payload string) EnqueueRequest {
	mode := "automatic"
	if kind == "deploy" {
		mode = "manual"
	} // Queue plumbing cases do not have automatic desired-state evidence.
	return EnqueueRequest{Kind: kind, ResourceKey: resource, DedupeKey: kind + resource, Label: "test", TriggerMode: mode, Payload: json.RawMessage(payload)}
}
func execQueue(t *testing.T, q *Queue, s string, args ...any) {
	t.Helper()
	if _, e := q.db.ExecContext(t.Context(), s, args...); e != nil {
		t.Fatal(e)
	}
}
func eqQuery(t *testing.T, q *Queue, want string, s string, args ...any) {
	t.Helper()
	var got string
	if e := q.db.QueryRowContext(t.Context(), s, args...).Scan(&got); e != nil || got != want {
		t.Fatalf("wanted %q got %q err=%v", want, got, e)
	}
}
func take(t *testing.T, q *Queue, kind string, cap int, want int64) *Claim {
	t.Helper()
	c, e := q.Claim(t.Context(), kind, time.Minute, cap)
	if e != nil || want == 0 && c != nil || want != 0 && (c == nil || c.ID != want) {
		t.Fatalf("claim want=%d got=%+v err=%v", want, c, e)
	}
	return c
}
func plan(t *testing.T, q *Queue, id int64) {
	t.Helper()
	execQueue(t, q, `INSERT INTO deployment_plans(task_id,executor_id,target_id,fingerprint,identity_key,evidence_hash,summary,state,reason,created_at,expires_at) VALUES(?,1,'x','x','x','x','{}','approved','test',0,100)`, id)
}

func TestQueueAtomicCompetitionAndRestart(t *testing.T) {
	q, dir := newTestQueue(t)
	q2, e := OpenQueue(t.Context(), dir)
	if e != nil {
		t.Fatal(e)
	}
	defer q2.Close()
	now := time.Unix(100, 0)
	clock := func() time.Time { return now }
	q.now = clock
	q2.now = clock
	req := taskReq("fetch", "tracker:1", `{"z":[1, "中文💡"],"a":0.00001}`)
	req.TriggerKey = point("delivery-1")
	id := addWork(t, q, req, now)
	eqQuery(t, q, `{"a": 1e-05, "z": [1, "\u4e2d\u6587\ud83d\udca1"]}`, `SELECT payload FROM tasks WHERE id=?`, id)
	if x := addWork(t, q2, req, now); x != id {
		t.Fatal("duplicate delivery")
	}
	req.TriggerKey = nil
	if x := addWork(t, q2, req, now); x != id {
		t.Fatal("duplicate scan")
	}
	start := make(chan struct{})
	type result struct {
		c *Claim
		e error
	}
	out := make(chan result, 2)
	for _, w := range []*Queue{q, q2} {
		go func() { <-start; c, e := w.Claim(t.Context(), "fetch", time.Minute, 1); out <- result{c, e} }()
	}
	close(start)
	var owner *Claim
	for range 2 {
		v := <-out
		if v.e != nil {
			t.Fatal(v.e)
		}
		if v.c != nil {
			if owner != nil || v.c.ID != id {
				t.Fatal("two workers claimed one row")
			}
			owner = v.c
		}
	}
	if owner == nil {
		t.Fatal("no claim")
	}
	if n, e := q.StartAttempt(t.Context(), *owner); e != nil || n != 1 {
		t.Fatal(n, e)
	}
	if n, e := q.StartAttempt(t.Context(), *owner); e != nil || n != 0 {
		t.Fatal(n, e)
	}
	req.JoinRunning = true
	if x := addWork(t, q, req, now); x != id {
		t.Fatal("manual join missed running work")
	}
	req.JoinRunning = false
	event := addWork(t, q, req, now)
	if event == id {
		t.Fatal("events may not join in-flight scan")
	}
	if ok, e := q.Cancel(t.Context(), id, now); ok || e != nil {
		t.Fatal("cancelled a running task", e)
	}
	if ok, e := q.Heartbeat(t.Context(), *owner, time.Minute); e != nil || !ok {
		t.Fatal(ok, e)
	}
	now = now.Add(time.Minute)
	if ok, e := q.Heartbeat(t.Context(), *owner, time.Minute); ok || e != nil {
		t.Fatal("resurrected expired owner", e)
	}
	if ok, e := q.Finish(t.Context(), *owner, Completion{State: "succeeded"}); ok || e != nil {
		t.Fatal("expired owner settled", e)
	}
	q.Close()
	q2.Close()
	r, e := OpenQueue(t.Context(), dir)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	r.now = clock
	eqQuery(t, r, "4", `SELECT COUNT(*) FROM task_triggers`)
	if n, e := r.RecoverExpired(t.Context(), false); n != 1 || e != nil {
		t.Fatal(n, e)
	}
	eqQuery(t, r, "interrupted", `SELECT state FROM task_attempts WHERE task_id=?`, id)
	eqQuery(t, r, "retry_wait", `SELECT state FROM tasks WHERE id=?`, id)
	req.TriggerKey = point("delivery-1")
	if x := addWork(t, r, req, now); x != id {
		t.Fatal("lost durable trigger")
	}
	take(t, r, "fetch", 1, event)
	eqQuery(t, r, "0", `SELECT COUNT(*) FROM pragma_foreign_key_check`)
}

func TestQueueSupersedeCancelAndRollback(t *testing.T) {
	q, _ := newTestQueue(t)
	now := time.Unix(0, 0)
	r := taskReq("fetch", "scope", `{"n":1}`)
	r.TriggerKey = point("original")
	stale := addWork(t, q, r, now)
	plan(t, q, stale)
	r.TriggerKey = nil
	r.Payload = json.RawMessage(`{"n":2}`)
	mixed := addWork(t, q, r, now)
	r.TriggerMode = "manual"
	addWork(t, q, r, now)
	r.TriggerMode = "automatic"
	r.SupersedePending = true
	r.Payload = json.RawMessage(`{"n":3}`)
	fresh := addWork(t, q, r, now)
	eqQuery(t, q, "superseded", `SELECT state FROM deployment_plans WHERE task_id=?`, stale)
	eqQuery(t, q, "queued", `SELECT state FROM tasks WHERE id=?`, mixed)
	r.TriggerKey = point("original")
	r.Payload = json.RawMessage(`{"n":1}`)
	id := addWork(t, q, r, now)
	if id == stale {
		t.Fatal("superseded trigger did not rearm")
	}
	eqQuery(t, q, "superseded", `SELECT state FROM tasks WHERE id=?`, fresh)
	plan(t, q, id)
	if ok, e := q.Cancel(t.Context(), id, now); !ok || e != nil {
		t.Fatal(ok, e)
	}
	eqQuery(t, q, "cancelled", `SELECT state FROM deployment_plans WHERE task_id=?`, id)
	execQueue(t, q, `CREATE TRIGGER reject_trigger BEFORE INSERT ON task_triggers BEGIN SELECT RAISE(ABORT,'test'); END`)
	r.TriggerKey = nil
	r.Payload = json.RawMessage(`{"rollback":true}`)
	if _, e := q.Enqueue(t.Context(), r, now); e == nil {
		t.Fatal("expected injected failure")
	}
	eqQuery(t, q, "0", `SELECT COUNT(*) FROM tasks WHERE payload LIKE '%rollback%'`)
}

// Replay persisted pre-upgrade work for lease/reconciliation tests, not new deploy requests.
func seedQueuedDeploy(t *testing.T, q *Queue, resource, payload string, at time.Time) int64 {
	t.Helper()
	var id int64
	stamp := epoch(at)
	if err := q.db.QueryRow(`INSERT INTO tasks(kind,resource_key,dedupe_key,target_label,payload,max_retries,due_at,created_at,updated_at) VALUES('deploy',?,?,'test',?,0,?,?,?) RETURNING id`, resource, "deploy:"+resource, payload, stamp, stamp, stamp).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// A generic recovery widens to the global fence even if it was claimed under a narrower key.
func TestRecoveryWriteRechecksScope(t *testing.T) {
	q, _ := newTestQueue(t)
	at := time.Unix(100, 0)
	q.now = func() time.Time { return at }
	engine := "deployment-mutations:engine:" + strings.Repeat("a", 64)
	other := "deployment-mutations:engine:" + strings.Repeat("b", 64)
	id := addWork(t, q, taskReq("recover", engine, `{"executor_id":1}`), at)
	c := take(t, q, "recover", 3, id)
	peer := seedQueuedDeploy(t, q, other, `{"executor_id":2}`, at)
	take(t, q, "deploy", 3, peer)
	for _, scope := range []string{"deployment-mutations", engine} {
		r, err := q.db.ExecContext(t.Context(), beginRecoveryAttemptSQL, epoch(at), scope, c.ID, c.Owner, epoch(at), 1, 1, 1, 1)
		if err != nil {
			t.Fatal(err)
		}
		n, err := r.RowsAffected()
		if err != nil || (n == 1) != (scope == engine) {
			t.Fatal("recovery scope", scope, n, err)
		}
	}
}
func TestClaimWaitsForConflictingReadiness(t *testing.T) {
	q, _ := sshOwnerFixture(t)
	at := time.Unix(100, 0)
	q.now = func() time.Time { return at }
	scope := "engine:" + strings.Repeat("a", 64)
	observed := seedQueuedDeploy(t, q, "readiness:1", `{"executor_id":20}`, at)
	execQueue(t, q, `UPDATE tasks SET state='running' WHERE id=?`, observed)
	execQueue(t, q, `INSERT INTO executor_run_history(id,executor_id,status,started_at,created_at) VALUES(100,20,'health_checking','now','now')`)
	execQueue(t, q, `INSERT INTO deployment_observations(task_id,run_id,executor_id,resource_scope,executor_config,verification,finalization,started_at,deadline,due_at) VALUES(?,100,20,?,'{}','{}','{}',100,200,100)`, observed, scope)
	global := seedQueuedDeploy(t, q, "deployment-mutations", `{"executor_id":21}`, at)
	other := seedQueuedDeploy(t, q, "deployment-mutations:engine:"+strings.Repeat("b", 64), `{"executor_id":22}`, at)
	take(t, q, "deploy", 3, other)
	execQueue(t, q, `UPDATE tasks SET state='succeeded',owner=NULL WHERE id=?`, other)
	execQueue(t, q, `UPDATE deployment_observations SET state='finalizing' WHERE task_id=?`, observed)
	take(t, q, "deploy", 1, 0)
	execQueue(t, q, `UPDATE deployment_observations SET state='completed' WHERE task_id=?`, observed)
	take(t, q, "deploy", 1, global)
}
func TestConcurrentDeployAndRecoverScopes(t *testing.T) {
	engine := "deployment-mutations:engine:" + strings.Repeat("a", 64)
	other := "deployment-mutations:engine:" + strings.Repeat("b", 64)
	for _, tc := range []struct {
		name, recoverKey string
		executor, want   int
	}{
		{"same-engine", engine, 2, 1}, {"different-engines", other, 2, 2}, {"same-executor", other, 1, 1},
		{"unknown-domain", "deployment-mutations", 2, 1}, {"different-families", "deployment-mutations:cluster:" + strings.Repeat("b", 64), 2, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			deploy, dir := newTestQueue(t)
			recoverQueue, err := OpenQueue(ctx, dir)
			if err != nil {
				t.Fatal(err)
			}
			defer recoverQueue.Close()
			at := time.Unix(100, 0)
			deploy.now = func() time.Time { return at }
			recoverQueue.now = deploy.now
			d := seedQueuedDeploy(t, deploy, engine, `{"executor_id":1}`, at)
			r := addWork(t, recoverQueue, taskReq("recover", tc.recoverKey, fmt.Sprintf(`{"executor_id":%d}`, tc.executor)), at)
			start := make(chan struct{})
			type outcome struct {
				claim *Claim
				err   error
			}
			results := make(chan outcome, 2)
			for kind, q := range map[string]*Queue{"deploy": deploy, "recover": recoverQueue} {
				go func() { <-start; c, e := q.Claim(ctx, kind, time.Minute, 3); results <- outcome{c, e} }()
			}
			close(start)
			var claims []*Claim
			for range 2 {
				v := <-results
				if v.err != nil {
					t.Fatal(v.err)
				}
				if v.claim != nil {
					claims = append(claims, v.claim)
				}
			}
			if len(claims) != tc.want {
				t.Fatalf("claimed %d tasks, want %d", len(claims), tc.want)
			}
			if tc.want == 1 {
				winner := claims[0]
				kind, id := "recover", r
				if winner.Kind == "recover" {
					kind, id = "deploy", d
				}
				take(t, recoverQueue, kind, 3, 0)
				if ok, err := deploy.Finish(ctx, *winner, Completion{State: "skipped"}); !ok || err != nil {
					t.Fatal(ok, err)
				}
				take(t, recoverQueue, kind, 3, id)
			}
			eqQuery(t, deploy, "0", `SELECT sum(attempts) FROM tasks`)
		})
	}
}
func TestQueueClaimFencesAndNeutralDeferral(t *testing.T) {
	q, _ := newTestQueue(t)
	now := time.Unix(100, 0)
	q.now = func() time.Time { return now }
	ctx := t.Context()
	key := func(c string) string { return "deployment-mutations:engine:" + strings.Repeat(c, 64) }
	first := seedQueuedDeploy(t, q, key("a"), `{"executor_id":1}`, now)
	same := addWork(t, q, taskReq("recover", key("b"), `{"executor_id":1}`), now)
	other := addWork(t, q, taskReq("recover", key("b"), `{"executor_id":2}`), now)
	c := take(t, q, "deploy", 2, first)
	take(t, q, "recover", 1, 0)
	r := take(t, q, "recover", 2, other)
	until := now.Add(time.Hour)
	if ok, e := q.Finish(ctx, *r, Completion{State: "queued", DueAt: &until}); !ok || e != nil {
		t.Fatal(ok, e)
	}
	eqQuery(t, q, "0", `SELECT attempts FROM tasks WHERE id=?`, other)
	take(t, q, "recover", 2, 0)
	if _, e := q.StartAttempt(ctx, *c); e != nil {
		t.Fatal(e)
	}
	now = now.Add(time.Minute)
	if n, e := q.RecoverExpired(ctx, false); n != 1 || e != nil {
		t.Fatal(n, e)
	}
	eqQuery(t, q, "needs_attention", `SELECT state FROM tasks WHERE id=?`, first)
	second := seedQueuedDeploy(t, q, key("a"), `{"executor_id":3}`, now)
	take(t, q, "deploy", 2, 0)
	repair := take(t, q, "recover", 2, same)
	if ok, e := q.Finish(ctx, *repair, Completion{State: "succeeded"}); !ok || e != nil {
		t.Fatal(ok, e)
	}
	execQueue(t, q, `UPDATE tasks SET result='{"mutation_started":false}' WHERE id=?`, first)
	execQueue(t, q, `UPDATE tasks SET approval_pending=1 WHERE id=?`, second)
	take(t, q, "deploy", 2, 0)
	execQueue(t, q, `UPDATE tasks SET approval_pending=0 WHERE id=?`, second)
	execQueue(t, q, `INSERT INTO settings(key,value,updated_at) VALUES('restore.review_required','false','now')`)
	take(t, q, "deploy", 2, 0)
	execQueue(t, q, `DELETE FROM settings WHERE key='restore.review_required'`)
	take(t, q, "deploy", 2, second)
}

func TestQueueReleaseOracle(t *testing.T) {
	ctx := t.Context()
	q, dir := newTestQueue(t)
	at := int64(100)
	clock := func() time.Time { return time.Unix(at, 0) }
	q.now = clock
	req := taskReq("fetch", "test", `{"z":"镜像","a":[1,1.0,1e-5]}`)
	req.TriggerKey = point("evt")
	id := addWork(t, q, req, clock())
	at = 101
	addWork(t, q, req, clock())
	at = 102
	req.TriggerKey = nil
	addWork(t, q, req, clock())
	at = 110
	c := take(t, q, "fetch", 1, id)
	at = 111
	if n, e := q.StartAttempt(ctx, *c); n != 1 || e != nil {
		t.Fatal(n, e)
	}
	at = 112
	if n, e := q.StartAttempt(ctx, *c); n != 0 || e != nil {
		t.Fatal(n, e)
	}
	at = 113
	if ok, e := q.Heartbeat(ctx, *c, 10*time.Second); !ok || e != nil {
		t.Fatal(ok, e)
	}
	at = 123
	if ok, e := q.Finish(ctx, *c, Completion{State: "succeeded"}); ok || e != nil {
		t.Fatal(ok, e)
	}
	if n, e := q.RecoverExpired(ctx, false); n != 1 || e != nil {
		t.Fatal(n, e)
	}
	q.Close()
	q, e := OpenQueue(ctx, dir)
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	q.now = clock
	at = 124
	c = take(t, q, "fetch", 1, id)
	at = 125
	if ok, e := q.Finish(ctx, *c, Completion{State: "queued", DueAt: point(time.Unix(200, 0)), Code: point("maintenance_window")}); !ok || e != nil {
		t.Fatal(ok, e)
	}
	at = 199
	take(t, q, "fetch", 1, 0)
	at = 200
	c = take(t, q, "fetch", 1, id)
	at = 201
	if n, e := q.StartAttempt(ctx, *c); n != 2 || e != nil {
		t.Fatal(n, e)
	}
	at = 202
	if ok, e := q.Finish(ctx, *c, Completion{State: "succeeded"}); !ok || e != nil {
		t.Fatal(ok, e)
	}
	raw, e := os.ReadFile("../../../compat/queue/release.json")
	if e != nil {
		t.Fatal(e)
	}
	var expected map[string]any
	if e = json.Unmarshal(raw, &expected); e != nil {
		t.Fatal(e)
	}
	queries := map[string]string{"task": `SELECT json_array(state,payload,attempts,max_retries,due_at,updated_at,owner,lease_until) FROM tasks WHERE id=?`, "attempts": `SELECT json_array(attempt,started_at,finished_at,state,error_code) FROM task_attempts WHERE task_id=? ORDER BY attempt`, "triggers": `SELECT json_array(trigger_mode,trigger_key,created_at) FROM task_triggers WHERE task_id=? ORDER BY id`}
	for k, sql := range queries {
		rows, e := q.db.QueryContext(ctx, sql, id)
		if e != nil {
			t.Fatal(e)
		}
		var actual []any
		for rows.Next() {
			var s string
			var row any
			if e = rows.Scan(&s); e != nil {
				t.Fatal(e)
			}
			if e = json.Unmarshal([]byte(s), &row); e != nil {
				t.Fatal(e)
			}
			actual = append(actual, row)
		}
		if e = rows.Err(); e != nil {
			t.Fatal(e)
		}
		rows.Close()
		if !reflect.DeepEqual(expected[k], actual) {
			t.Fatalf("%s: oracle=%v got=%v", k, expected[k], actual)
		}
	}
}
func TestQueueReadsSavedWorkerPolicy(t *testing.T) {
	q, _ := newTestQueue(t)
	ctx := t.Context()
	for _, kv := range [][2]string{{"system.worker_poll_seconds", "6"}, {"system.mutation_concurrency", "3"}, {"system.timezone", "Asia/Shanghai"}} {
		execQueue(t, q, `INSERT INTO settings(key,value,updated_at) VALUES(?,?,'now') ON CONFLICT(key) DO UPDATE SET value=excluded.value`, kv[0], kv[1])
	}
	p, e := q.WorkerPolicy(ctx)
	if e != nil || p.Poll != 6*time.Second || p.Mutations != 3 || p.Zone.String() != "Asia/Shanghai" {
		t.Fatal(p, e)
	}
	execQueue(t, q, `UPDATE settings SET value='invalid' WHERE key IN ('system.worker_poll_seconds','system.mutation_concurrency','system.timezone')`)
	p, e = q.WorkerPolicy(ctx)
	if e != nil || p.Poll != 2*time.Second || p.Mutations != 1 || p.Zone != time.UTC {
		t.Fatal(p, e)
	}
}
func TestQueueRulesAndAdmission(t *testing.T) {
	q, _ := newTestQueue(t)
	now := time.Now()
	for i, s := range []string{`{"manual":true,"selection_revision":6}`, `{"manual":true,"selection_revision":7}`, `{"executor_id":3,"desired_revision":"gone"}`} {
		seedQueuedDeploy(t, q, fmt.Sprint(i), s, now)
	}
	if n, e := q.SupersedeObsolete(t.Context(), 7, now); n != 2 || e != nil {
		t.Fatal(n, e)
	}
	eqQuery(t, q, "1", `SELECT COUNT(*) FROM tasks WHERE error_code='selection_rules_changed'`)
	eqQuery(t, q, "1", `SELECT COUNT(*) FROM tasks WHERE state='queued'`)
	dir := t.TempDir()
	if x, e := OpenQueue(t.Context(), dir); e == nil {
		x.Close()
		t.Fatal("missing pair accepted")
	}
	if _, e := os.Stat(filepath.Join(dir, "releases.db")); !os.IsNotExist(e) {
		t.Fatal("created missing database")
	}
	conns := []*sql.Conn{}
	for range 2 {
		c, e := q.db.Conn(context.Background())
		if e != nil {
			t.Fatal(e)
		}
		defer c.Close()
		conns = append(conns, c)
	}
	for _, c := range conns {
		if _, e := c.ExecContext(t.Context(), `INSERT INTO task_triggers(task_id,trigger_mode,created_at) VALUES(999999,'manual',0)`); e == nil {
			t.Fatal("foreign keys disabled")
		}
	}
}
