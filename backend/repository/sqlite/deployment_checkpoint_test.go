package sqlite

import (
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
	"strconv"
	"sync"
	"testing"
	"time"
)

// Start with a real Go fetch/dispatch task. Only runtime evidence and the explicit approved plan are synthetic.
func checkWriteBoundary(t *testing.T, parent *Queue, dir string, taskID int64, now time.Time) {
	t.Helper()
	ctx := t.Context()
	copyDir := cloneFetchSnapshot(t, parent, dir)
	q, e := OpenQueue(ctx, copyDir)
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	q.now = func() time.Time { return now }
	c := take(t, q, "deploy", 1, taskID)
	raw := string(c.Payload)
	p, e := materialJSON(&raw)
	if e != nil {
		t.Fatal(e)
	}
	ev := deployplan.Evidence{Runtime: "offline", Target: "nginx-fixture", Recovery: "container_config", Configuration: fields{"current_image": "nginx:0.9"}}
	review, e := deployplan.ReviewTask(c.ID, p, ev)
	if e != nil {
		t.Fatal(e)
	}
	execQueue(t, q, `INSERT INTO managed_targets(target_id,executor_id,identity_key,created_at,updated_at) VALUES('fixture',1,?,0,0)`, review.IdentityKey)
	execQueue(t, q, `INSERT INTO deployment_plans(task_id,executor_id,target_id,fingerprint,identity_key,evidence_hash,summary,state,reason,created_at,expires_at,approved_by,approved_at) VALUES(?,1,'fixture',?,?,?,'{}','approved','fixture',0,?,'fixture-admin',1)`, c.ID, review.Fingerprint, review.IdentityKey, review.EvidenceHash, epoch(now)+3600)
	if n, e := q.StartAttempt(ctx, *c); n != 1 || e != nil {
		t.Fatal(n, e)
	}
	run, e := q.PrepareDeploymentRun(ctx, *c, ev)
	if e != nil {
		t.Fatal(e)
	}
	t.Run("pre-write failure dispatches after cooldown", func(t *testing.T) {
		alt, err := OpenQueue(ctx, cloneFetchSnapshot(t, q, copyDir))
		if err != nil {
			t.Fatal(err)
		}
		defer alt.Close()
		alt.now = q.now
		if err := alt.FinishDeploymentRun(ctx, *c, run, "failed", "deploy_failed", ""); err != nil {
			t.Fatal(err)
		}
		if next, err := alt.DispatchDesired(ctx, now); err != nil || next != 0 {
			t.Fatal("premature retry", next, err)
		}
		if next, err := alt.DispatchDesired(ctx, now.Add(6*time.Minute)); err != nil || next <= c.ID {
			t.Fatal("missing retry", next, err)
		}
	})
	t.Run("restart before write marker", func(t *testing.T) {
		restarted, e := OpenQueue(ctx, cloneFetchSnapshot(t, q, copyDir))
		if e != nil {
			t.Fatal(e)
		}
		defer restarted.Close()
		clock := now.Add(time.Minute)
		restarted.now = func() time.Time { return clock }
		if n, e := restarted.RecoverExpired(ctx, true); n != 1 || e != nil {
			t.Fatal(n, e)
		}
		eqQuery(t, restarted, "failed:false", `SELECT state||':'||json_type(result,'$.mutation_started') FROM tasks WHERE id=?`, c.ID)
		eqQuery(t, restarted, "interrupted", `SELECT state FROM task_attempts WHERE task_id=?`, c.ID)
		eqQuery(t, restarted, "0", `SELECT count(*) FROM executor_snapshots WHERE executor_run_id=?`, run)
		if next, e := restarted.DispatchDesired(ctx, clock); next != 0 || e != nil {
			t.Fatal("retry before cooldown", next, e)
		}
		clock = clock.Add(5*time.Minute + time.Second)
		next, e := restarted.DispatchDesired(ctx, clock)
		if e != nil || next <= c.ID {
			t.Fatal("missing fresh pre-write retry", next, e)
		}
		eqQuery(t, restarted, "queued:0:0", `SELECT state||':'||attempts||':'||(SELECT count(*) FROM deployment_plans WHERE task_id=t.id) FROM tasks t WHERE id=?`, next)
	})
	base := json.RawMessage(`{"target":"fixture-before"}`)
	for _, v := range []struct{ name, sql string }{
		{"new desired revision", `UPDATE executor_desired_state SET desired_state_revision='changed'`},
		{"executor drift", `UPDATE executors SET description='changed' WHERE id=1`},
		{"disabled connection", `UPDATE deployment_environments SET enabled=0 WHERE id=1`},
		{"revoked approval", `UPDATE deployment_plans SET state='cancelled'`},
		{"operator restore review", `INSERT INTO settings(key,value,updated_at) VALUES('restore.review_required','1','now')`},
		{"lease lost", `UPDATE tasks SET owner='replacement' WHERE state='running'`},
		{"active recovery", `INSERT INTO tasks(kind,resource_key,dedupe_key,target_label,payload,state,owner,due_at,created_at,updated_at,max_retries,attempts) VALUES('recover','other','recover:fixture','fixture','{}','running','other',0,0,0,0,0)`},
	} {
		t.Run(v.name, func(t *testing.T) {

			alt, e := OpenQueue(ctx, cloneFetchSnapshot(t, q, copyDir))
			if e != nil {
				t.Fatal(e)
			}
			defer alt.Close()
			alt.now = q.now
			execQueue(t, alt, v.sql)
			if _, e = alt.CheckpointDeploymentWrite(ctx, *c, run, ev, base); e == nil {
				t.Fatal("unsafe write receipt")
			}
			eqQuery(t, alt, "false", `SELECT json_type(result,'$.mutation_started') FROM tasks WHERE id=?`, c.ID)
		})
	}
	if _, e = q.CheckpointDeploymentWrite(ctx, *c, run+1, ev, base); e == nil {
		t.Fatal("wrong run")
	}
	if _, e = q.CheckpointDeploymentWrite(ctx, *c, run, ev, nil); e == nil {
		t.Fatal("missing readiness baseline")
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	receipts := make(chan DeploymentWrite, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, e := q.CheckpointDeploymentWrite(ctx, *c, run, ev, base)
			if e == nil {
				receipts <- v
			}
			results <- e
		}()
	}
	wg.Wait()
	close(results)
	won := 0
	for e := range results {
		if e == nil {
			won++
		}
	}
	if won != 1 {
		t.Fatal("write receipt count", won)
	}
	eqQuery(t, q, "true:fixture-before", `SELECT json_type(result,'$.mutation_started')||':'||json_extract(payload,'$.readiness_baseline.target') FROM tasks WHERE id=?`, c.ID)
	checkReadinessHandoff(t, q, copyDir, <-receipts, now)
	if ok, e := q.Finish(ctx, *c, Completion{State: "retry_wait"}); ok || !errors.Is(e, errAlreadyStarted) {
		t.Fatal("write requeued", e)
	}
	alt, e := OpenQueue(ctx, cloneFetchSnapshot(t, q, copyDir))
	if e != nil {
		t.Fatal(e)
	}
	defer alt.Close()
	alt.now = q.now
	if ok, e := alt.Finish(ctx, *c, Completion{State: "needs_attention", Result: json.RawMessage(`{"mutation_started":false}`)}); !ok || e != nil {
		t.Fatal(e)
	}
	eqQuery(t, alt, "true", `SELECT json_type(result,'$.mutation_started') FROM tasks WHERE id=?`, c.ID)
	q.Close()
	restarted, e := OpenQueue(ctx, copyDir)
	if e != nil {
		t.Fatal(e)
	}
	defer restarted.Close()
	restarted.now = func() time.Time { return now.Add(2 * time.Hour) }
	if _, e = restarted.RecoverExpired(ctx, true); e != nil {
		t.Fatal(e)
	}
	eqQuery(t, restarted, "needs_attention:"+strconv.FormatInt(run, 10), `SELECT state||':'||json_extract(result,'$.run_id') FROM tasks WHERE id=?`, c.ID)
	if next, e := restarted.Claim(ctx, "deploy", time.Minute, 1); next != nil || e != nil {
		t.Fatal("replayed after restart", e)
	}
	for _, changed := range []string{
		`UPDATE tasks SET payload=json_set(payload,'$.targets[0].target[0]','wrong-tag') WHERE id=?`,
		`UPDATE tasks SET result=json_remove(result,'$.mutation_started') WHERE id=?`,
	} {
		other, err := OpenQueue(ctx, cloneFetchSnapshot(t, restarted, copyDir))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { other.Close() })
		execQueue(t, other, changed, c.ID)
		if next, err := other.DispatchDesired(ctx, restarted.now()); next != 0 || !errors.Is(err, errStaleDesired) {
			t.Fatal("altered request matched", next, err)
		}
	}
	if next, e := restarted.DispatchDesired(ctx, restarted.now()); e != nil || next != c.ID {
		t.Fatal("desired state issued a replacement after possible write", next, e)
	}
	eqQuery(t, restarted, "0", `SELECT count(*) FROM tasks WHERE kind='deploy' AND id>?`, c.ID)
}
