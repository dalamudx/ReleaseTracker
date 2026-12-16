package sqlite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/runtimeprobe"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/sshruntime"
)

func TestManualWindowWriteBoundary(t *testing.T) {
	for _, mode := range []string{"manual", "maintenance_window", "immediate"} {
		t.Run(mode, func(t *testing.T) {
			q, token, _ := runExecutorFixture(t)
			window := `{"start_time":"23:00","end_time":"02:00","timezone":"Asia/Shanghai","days_of_week":[0]}`
			execQueue(t, q, `UPDATE executors SET update_mode=?,maintenance_window=?`, mode, window)
			receipt, e := q.RunExecutor(t.Context(), token, 1)
			if e != nil {
				t.Fatal(e)
			}
			if e = q.transaction(t.Context(), func(tx *sql.Tx) error {
				_, err := storedDeploymentSnapshot(t.Context(), tx, 1)
				if mode == "maintenance_window" {
					return err
				}
				if !errors.Is(err, errSnapshotUnsupported) {
					t.Fatalf("unexpected automatic snapshot for %s: %v", mode, err)
				}
				return nil
			}); e != nil {
				t.Fatal(e)
			}
			c := take(t, q, "deploy", 1, receipt.ID)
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
			execQueue(t, q, `INSERT INTO deployment_plans(task_id,executor_id,target_id,fingerprint,identity_key,evidence_hash,summary,state,reason,created_at,expires_at,approved_by,approved_at) VALUES(?,1,'fixture',?,?,?,'{}','approved','fixture',0,?,'fixture-admin',1)`, c.ID, review.Fingerprint, review.IdentityKey, review.EvidenceHash, epoch(q.now())+3600)
			if _, e = q.StartAttempt(t.Context(), *c); e != nil {
				t.Fatal(e)
			}
			run, e := q.PrepareDeploymentRun(t.Context(), *c, ev)
			if e != nil {
				t.Fatal(e)
			}
			baseline := json.RawMessage(`{"target":"fixture-before"}`)
			execQueue(t, q, `UPDATE executors SET maintenance_window=json_set(maintenance_window,'$.end_time','03:00')`)
			if _, e = q.CheckpointDeploymentWrite(t.Context(), *c, run, ev, baseline); !errors.Is(e, errPayloadChanged) {
				t.Fatal("changed window used old authorization", e)
			}
			eqQuery(t, q, "false", `SELECT json_type(result,'$.mutation_started') FROM tasks WHERE id=?`, c.ID)
			execQueue(t, q, `UPDATE executors SET maintenance_window=?`, window)
			if _, e = q.CheckpointDeploymentWrite(t.Context(), *c, run, ev, baseline); e != nil {
				t.Fatal(e)
			}
			eqQuery(t, q, "true", `SELECT json_type(result,'$.mutation_started') FROM tasks WHERE id=?`, c.ID)
		})
	}
}

func TestAutomaticWindowWriteBoundary(t *testing.T) {
	for _, elapsed := range []time.Duration{time.Second, 2 * time.Second} {
		t.Run(elapsed.String(), func(t *testing.T) {
			q, token, _ := runExecutorFixture(t)
			ctx := t.Context()
			now := time.Date(2025, 1, 6, 10, 0, 59, 0, time.UTC)
			q.now = func() time.Time { return now }
			execQueue(t, q, `UPDATE executors SET update_mode='maintenance_window',maintenance_window='{"start_time":"10:00","end_time":"10:01","days_of_week":[0]}'`)
			replayDesired(t, q, 1, "edge", true)
			id, err := q.DispatchDesired(ctx, now)
			if err != nil || id == 0 {
				t.Fatal(id, err)
			}
			c := take(t, q, "deploy", 1, id)
			ev := deployplan.Evidence{Runtime: "offline", Target: "nginx-fixture", Recovery: "container_config", Configuration: fields{"current_image": "nginx:0.9"}}
			plan, err := q.StageDeployment(ctx, *c, ev)
			if err != nil || plan == nil {
				t.Fatal(plan, err)
			}
			if err = q.ApproveReviewedDeployment(ctx, token, id, plan.ID, plan.Fingerprint, ev); err != nil {
				t.Fatal(err)
			}
			c = take(t, q, "deploy", 1, id)
			if _, err = q.StartAttempt(ctx, *c); err != nil {
				t.Fatal(err)
			}
			run, err := q.PrepareDeploymentRun(ctx, *c, ev)
			if err != nil {
				t.Fatal(err)
			}
			baseline := json.RawMessage(`{"target":"fixture-before"}`)
			now = now.Add(elapsed)
			_, err = q.CheckpointDeploymentWrite(ctx, *c, run, ev, baseline)
			if elapsed == time.Second {
				if err != nil {
					t.Fatal("open window", err)
				}
				eqQuery(t, q, "true", `SELECT json_type(result,'$.mutation_started') FROM tasks WHERE id=?`, id)
				return
			}
			if !errors.Is(err, errWriteBlocked) {
				t.Fatal("closed window", err)
			}
			eqQuery(t, q, "false", `SELECT json_type(result,'$.mutation_started') FROM tasks WHERE id=? AND json_type(payload,'$.readiness_baseline') IS NULL`, id)
		})
	}
}
func TestAdmissionFailureReasons(t *testing.T) {
	for _, tc := range []struct {
		cause error
		prior int
		state string
	}{
		{deployplan.ErrKubeNeverPull, 0, "needs_attention"},
		{deployplan.ErrKubeImageRepository, 0, "needs_attention"},
		{deployplan.ErrKubeManifest, 0, "queued"},
		{deployplan.ErrKubeManifest, evidencePatience - 1, "needs_attention"},
		{runtimeprobe.ErrArtifactEvidence, 0, "queued"},
		{runtimeprobe.ErrAuth, 0, "needs_attention"},
		{sshruntime.ErrConfig, 0, "needs_attention"},
		{errSSHOwner, 0, "needs_attention"},
	} {
		t.Run(tc.cause.Error()+"/"+tc.state, func(t *testing.T) {
			q, token, _ := runExecutorFixture(t)
			job, err := q.RunExecutor(t.Context(), token, 1)
			if err != nil {
				t.Fatal(err)
			}
			execQueue(t, q, `UPDATE tasks SET result=json_object('admission_evidence_failures',?) WHERE id=?`, tc.prior, job.ID)
			if err := q.AdmissionReadFailed(t.Context(), *take(t, q, "deploy", 1, job.ID), tc.cause); err != nil {
				t.Fatal(err)
			}
			eqQuery(t, q, tc.state+":"+tc.cause.Error(), `SELECT state||':'||error_code FROM tasks WHERE id=? AND attempts=0 AND owner IS NULL`, job.ID)
		})
	}
}

func TestAdmissionReasonAndCancellation(t *testing.T) {
	q, token, _ := runExecutorFixture(t)
	job, err := q.RunExecutor(t.Context(), token, 1)
	if err != nil {
		t.Fatal(err)
	}
	cause := errors.Join(errors.New("private-ssh-detail"), sshruntime.ErrAuth)
	if err := q.AdmissionReadFailed(t.Context(), *take(t, q, "deploy", 1, job.ID), cause); err != nil {
		t.Fatal(err)
	}
	eqQuery(t, q, "queued:"+sshruntime.ErrAuth.Error(), `SELECT state||':'||json_extract(result,'$.admission_reason') FROM tasks WHERE id=? AND attempts=0 AND result NOT LIKE '%private-ssh-detail%'`, job.ID)
	if ok, err := q.CancelTask(t.Context(), token, job.ID); err != nil || !ok {
		t.Fatal(ok, err)
	}
	item, err := q.TaskDetail(t.Context(), job.ID)
	if err != nil || item == nil || item.State != "cancelled" || item.ErrorCode != nil || item.Message != nil {
		t.Fatal(item, err)
	}
	eqQuery(t, q, "1", `SELECT json_extract(result,'$.admission_evidence_failures') FROM tasks WHERE id=?`, job.ID)
	if code, permanent := admissionReason(errors.New("private")); code != "admission_evidence_unavailable" || permanent {
		t.Fatal(code, permanent)
	}
}

func TestAdmissionInspectionBudget(t *testing.T) {
	q, _, _ := runExecutorFixture(t)
	now := time.Now()
	q.now = func() time.Time { return now }
	execQueue(t, q, `UPDATE executors SET update_mode='immediate',maintenance_window=NULL`)
	replayDesired(t, q, 1, "edge", true)
	id, err := q.DispatchDesired(t.Context(), now)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{0, 119} {
		execQueue(t, q, `UPDATE tasks SET result=json_object('admission_evidence_failures',?,'kept',1) WHERE id=?`, n, id)
		c := take(t, q, "deploy", 1, id)
		if err := q.AdmissionReadFailed(t.Context(), *c, deployplan.ErrEvidence); err != nil {
			t.Fatal(err)
		}
		if err := q.AdmissionReadFailed(t.Context(), *c, deployplan.ErrEvidence); !errors.Is(err, errLeaseLost) {
			t.Fatalf("stale claim: %v", err)
		}
		if n == 0 {
			eqQuery(t, q, "queued", `SELECT state FROM tasks WHERE id=? AND due_at=? AND attempts=0 AND json_extract(result,'$.admission_evidence_failures')=1`, id, epoch(now.Add(30*time.Second)))
		}
		now = now.Add(30 * time.Second)
	}
	eqQuery(t, q, "needs_attention", `SELECT state FROM tasks WHERE id=? AND attempts=0 AND error_code='admission_evidence_stalled' AND json_extract(result,'$.kept')=1`, id)
}
func TestClosedWindowSettlesWithoutAttempt(t *testing.T) {
	for _, result := range []string{"verified", "immediate", "same-tag-only", "different-config", "unavailable", "stale-desired"} {
		t.Run(result, func(t *testing.T) {
			q, _, _ := runExecutorFixture(t)
			now := time.Date(2025, 1, 6, 9, 0, 0, 0, time.UTC)
			q.now = func() time.Time { return now }
			ctx := t.Context()
			execQueue(t, q, `UPDATE executors SET update_mode='maintenance_window',maintenance_window='{"start_time":"10:00","end_time":"11:00","days_of_week":[0]}'`)
			if result == "immediate" {
				execQueue(t, q, `UPDATE executors SET update_mode='immediate',maintenance_window=NULL`)
			}
			replayDesired(t, q, 1, "edge", true)
			id, err := q.DispatchDesired(ctx, now)
			if err != nil || id == 0 {
				t.Fatal(id, err)
			}
			c := take(t, q, "deploy", 1, id)
			raw := string(c.Payload)
			p, err := materialJSON(&raw)
			if err != nil {
				t.Fatal(err)
			}
			target := p["targets"].([]any)[0].(fields)
			ev := deployplan.Evidence{Runtime: "docker:fixture", Target: "fixture", Recovery: "container_config", Configuration: fields{"mode": "container"}, ConfigurationDiff: fields{"lines": []any{}, "truncated": false}, VersionEvidence: []fields{{"service": nil, "source_id": target["source_id"], "channel_name": target["channel"], "target": target["target"], "same_artifact": true}}}
			switch result {
			case "same-tag-only":
				ev.VersionEvidence[0]["same_artifact"] = false
			case "different-config":
				ev.ConfigurationDiff["lines"] = []any{"change"}
			case "unavailable":
				ev = deployplan.Evidence{}
			case "stale-desired":
				execQueue(t, q, `UPDATE executor_desired_state SET pending=0`)
			}
			plan, err := q.StageDeployment(ctx, *c, ev)
			if result == "stale-desired" {
				if plan != nil || !errors.Is(err, errStaleDesired) {
					t.Fatal(plan, err)
				}
				eqQuery(t, q, "running", `SELECT state FROM tasks WHERE id=?`, id)
				return
			}
			if err != nil || plan != nil {
				t.Fatal(plan, err)
			}
			state, code, due := "queued", "maintenance_window", now.Add(time.Hour)
			if result == "verified" || result == "immediate" {
				state, code, due = "no_change", "already_current", now
			}
			eqQuery(t, q, state+":"+code, `SELECT state||':'||error_code FROM tasks WHERE id=? AND due_at=? AND attempts=0 AND owner IS NULL AND lease_until IS NULL AND approval_pending=0`, id, epoch(due))
			eqQuery(t, q, "0", `SELECT (SELECT count(*) FROM deployment_plans)+(SELECT count(*) FROM task_attempts)+(SELECT count(*) FROM executor_run_history)`)
			if _, err = q.StageDeployment(ctx, *c, ev); !errors.Is(err, errLeaseLost) {
				t.Fatal("released lease accepted", err)
			}
		})
	}
}
func TestDesiredReplayAfterRuntimeSubmission(t *testing.T) {
	for _, kind := range []string{"docker", "podman", "docker_compose", "podman_compose", "stack"} {
		t.Run(kind, func(t *testing.T) {
			q, _, _ := runExecutorFixture(t)
			execQueue(t, q, `UPDATE executors SET update_mode='immediate'`)
			replayDesired(t, q, 1, "edge", true)
			now := time.Unix(100, 0)
			id, err := q.DispatchDesired(t.Context(), now)
			if err != nil || id == 0 {
				t.Fatal(id, err)
			}
			execQueue(t, q, `UPDATE tasks SET state='succeeded',result='{"mutation_started":true}',
				payload=json_set(payload,?,json('{}'),'$.readiness_baseline',json('{}')) WHERE id=?`, "$."+kind+"_submission", id)
			got, err := q.DispatchDesired(t.Context(), now.Add(time.Minute))
			if err != nil || got != id {
				t.Fatal(got, err)
			}
			eqQuery(t, q, "0", `SELECT pending FROM executor_desired_state WHERE executor_id=1`)
		})
	}
}

func TestWindowDispatchRepairsOnlyWindowWait(t *testing.T) {
	q, _, _ := runExecutorFixture(t)
	ctx := t.Context()
	execQueue(t, q, `UPDATE executors SET update_mode='maintenance_window',maintenance_window='{"start_time":"10:00","end_time":"11:00","days_of_week":[0]}'`)
	replayDesired(t, q, 1, "edge", true)
	now := time.Date(2025, 1, 6, 2, 0, 0, 0, time.UTC)
	id, err := q.DispatchDesired(ctx, now)
	if err != nil || id == 0 {
		t.Fatal(id, err)
	}
	deadline := epoch(now.Add(8 * time.Hour))
	execQueue(t, q, `UPDATE tasks SET error_code='maintenance_window',due_at=? WHERE id=?`, deadline, id)
	tick := func(want float64) {
		t.Helper()
		now = now.Add(time.Minute)
		got, err := q.DispatchDesired(ctx, now)
		if err != nil || got != id {
			t.Fatal(got, err)
		}
		var due float64
		if err = q.db.QueryRow(`SELECT due_at FROM tasks WHERE id=? AND attempts=0 AND state='queued'`, id).Scan(&due); err != nil || due != want {
			t.Fatal(due, want, err)
		}
	}
	tick(deadline)
	execQueue(t, q, `INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES('system.timezone','Asia/Shanghai','now'); UPDATE tasks SET approval_pending=1`)
	tick(deadline)
	execQueue(t, q, `UPDATE tasks SET approval_pending=0,error_code='target_awaiting_readiness'`)
	tick(deadline)
	execQueue(t, q, `UPDATE tasks SET error_code='maintenance_window'`)
	tick(epoch(now.Add(time.Minute)))
	eqQuery(t, q, "1", `SELECT count(*) FROM tasks`)
}
func TestManualWindowInvalidSavedConfig(t *testing.T) {
	for _, window := range []string{`[]`, `{"start_time":"23:00"}`, `{"start_time":"23:00","end_time":"02:00","days_of_week":null}`, `{"start_time":"23:00","end_time":"02:00","days_of_week":["Monday"]}`} {
		t.Run(window, func(t *testing.T) {
			q, token, _ := runExecutorFixture(t)
			execQueue(t, q, `UPDATE executors SET update_mode='maintenance_window',maintenance_window=?`, window)
			if _, e := q.RunExecutor(t.Context(), token, 1); e == nil {
				t.Fatal("invalid config enqueued")
			}
			eqQuery(t, q, "0", `SELECT count(*) FROM tasks`)
		})
	}
}
