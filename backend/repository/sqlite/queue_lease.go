package sqlite

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/domain/task"
)

type Claim = task.Claim

// Only two different verified keys from the same family prove independent mutation scopes.
func sameVerifiedFamily(family string) string {
	prefix := "deployment-mutations:" + family + ":"
	// Only static prefixes enter SQL. Resource keys are data, never SQL fragments.
	one := func(column string) string {
		return fmt.Sprintf("(length(%[1]s)=%[2]d AND substr(%[1]s,1,%[3]d)='%[4]s' AND substr(%[1]s,%[5]d) NOT GLOB '*[^0-9a-f]*')", column, len(prefix)+64, len(prefix), prefix, len(prefix)+1)
	}
	return "(" + one("a") + " AND " + one("b") + ")"
}

var scopeConflict = `NOT (a!=b AND (` + sameVerifiedFamily("engine") + ` OR ` + sameVerifiedFamily("cluster") + `))`

// Only static column expressions or bound placeholders enter this fragment.
func mutationScopesConflict(left, right string) string {
	return `EXISTS(SELECT 1 FROM (SELECT ` + left + ` a,` + right + ` b) WHERE COALESCE(` + scopeConflict + `,1))`
}

var conflict = `(` + mutationScopesConflict("active.resource_key", "t.resource_key") + ` OR json_extract(active.payload,'$.executor_id')=json_extract(t.payload,'$.executor_id'))`
var claimSQL = `SELECT t.id,t.resource_key,t.payload,t.result,t.attempts,t.max_retries FROM tasks t
WHERE t.kind=? AND t.state IN ('queued','retry_wait') AND t.approval_pending=0 AND t.due_at<=?
AND (t.kind='fetch' OR (
  NOT EXISTS(SELECT 1 FROM settings WHERE key='restore.review_required') AND
  (SELECT count(*) FROM tasks WHERE kind IN ('deploy','recover') AND state='running' AND owner IS NOT NULL) < ?))
AND NOT EXISTS (SELECT 1 FROM tasks active WHERE
  (active.state='running' AND active.owner IS NOT NULL AND (active.resource_key=t.resource_key OR
    (active.kind IN ('deploy','recover') AND t.kind IN ('deploy','recover') AND (?=1 OR ` + conflict + `)))) OR
  (active.state='needs_attention' AND t.kind='deploy' AND COALESCE(json_extract(active.result,'$.mutation_started'),active.attempts>0)=1
    AND active.kind IN ('deploy','recover') AND ` + conflict + `))
AND (t.kind='fetch' OR NOT EXISTS (
  SELECT 1 FROM deployment_observations o JOIN tasks observed ON observed.id=o.task_id
  WHERE (o.state IN ('waiting','finalizing') OR (o.state='blocked' AND observed.state='needs_attention'
    AND (t.kind='deploy' OR o.executor_id!=json_extract(t.payload,'$.executor_id'))))
  AND (o.executor_id=json_extract(t.payload,'$.executor_id') OR ` + mutationScopesConflict("'deployment-mutations:'||o.resource_scope", "t.resource_key") + `)))
ORDER BY `

const normalOrder = `t.due_at,t.id LIMIT 1`

func (q *Queue) Claim(ctx context.Context, kind string, lease time.Duration, mutationCapacity int) (*Claim, error) {
	if lease <= 0 || mutationCapacity < 1 || mutationCapacity > 3 || (kind != "fetch" && kind != "deploy" && kind != "recover") {
		return nil, errors.New("invalid claim parameters")
	}
	var out *Claim
	e := q.transaction(ctx, func(tx *sql.Tx) error {
		now := q.now()
		c := Claim{Kind: kind}
		var p string
		var r sql.NullString
		query := claimSQL + normalOrder
		if kind == "deploy" && !q.legacy {
			query = claimSQL + `t.run_now_requested_at IS NULL,t.run_now_requested_at,` + normalOrder
		}
		e := tx.QueryRowContext(ctx, query, kind, epoch(now), mutationCapacity, mutationCapacity).Scan(&c.ID, &c.ResourceKey, &p, &r, &c.Attempts, &c.MaxRetries)
		if errors.Is(e, sql.ErrNoRows) {
			return nil
		}
		if e != nil {
			return e
		}
		c.Payload = json.RawMessage(p)
		if r.Valid {
			c.Result = json.RawMessage(r.String)
		}
		var token [16]byte
		rand.Read(token[:])
		c.Owner = hex.EncodeToString(token[:])
		_, e = tx.ExecContext(ctx, `UPDATE tasks SET state='running',owner=?,lease_until=?,updated_at=? WHERE id=?`, c.Owner, epoch(now.Add(lease)), epoch(now), c.ID)
		out = &c
		return e
	})
	if e != nil {
		return nil, e
	}
	return out, nil
}

const owned = `id=? AND owner=? AND state='running' AND lease_until>?`

func (q *Queue) StartAttempt(ctx context.Context, c Claim) (int, error) {
	var n int
	e := q.transaction(ctx, func(tx *sql.Tx) error {
		at := q.now()
		now := epoch(at)
		var webhook bool
		e := tx.QueryRowContext(ctx, `UPDATE tasks SET attempts=attempts+1,updated_at=? WHERE `+owned+` AND attempts<=max_retries AND NOT EXISTS(SELECT 1 FROM task_attempts a WHERE a.task_id=tasks.id AND a.owner=tasks.owner) RETURNING attempts,kind='fetch' AND coalesce(json_extract(payload,'$.trigger_mode'),'')='webhook'`, now, c.ID, c.Owner, now).Scan(&n, &webhook)
		if errors.Is(e, sql.ErrNoRows) {
			return nil
		}
		if e != nil {
			return e
		}
		// The receipt check and the durable attempt marker must serialize with hook deletion.
		if webhook {
			if _, e = ownedFetch(ctx, tx, c, at); e != nil {
				return e
			}
		}
		_, e = tx.ExecContext(ctx, `INSERT INTO task_attempts(task_id,attempt,owner,started_at,state) VALUES(?,?,?,?,'running')`, c.ID, n, c.Owner, now)
		return e
	})
	if e != nil {
		return 0, e
	}
	return n, nil
}
func (q *Queue) Heartbeat(ctx context.Context, c Claim, lease time.Duration) (bool, error) {
	if lease <= 0 {
		return false, errors.New("invalid lease")
	}
	ok := false
	e := q.transaction(ctx, func(tx *sql.Tx) error {
		now := q.now()
		r, e := tx.ExecContext(ctx, `UPDATE tasks SET lease_until=? WHERE `+owned, epoch(now.Add(lease)), c.ID, c.Owner, epoch(now))
		if e != nil {
			return e
		}
		n, e := r.RowsAffected()
		ok = n == 1
		return e
	})
	return ok && e == nil, e
}

type Completion = task.Completion

func (q *Queue) Finish(ctx context.Context, c Claim, end Completion) (bool, error) {
	return q.finish(ctx, c, end, 0)
}

func (q *Queue) finish(ctx context.Context, c Claim, end Completion, runID int64) (bool, error) {
	switch end.State {
	case "queued", "retry_wait", "succeeded", "no_change", "skipped", "failed", "cancelled", "superseded", "needs_attention":
	default:
		return false, errors.New("invalid task completion state")
	}
	var result any
	if end.Result != nil {
		if !json.Valid(end.Result) {
			return false, errors.New("invalid task result")
		}
		result = string(end.Result)
	}
	ok := false
	e := q.transaction(ctx, func(tx *sql.Tx) error {
		at := q.now()
		now := epoch(at)
		due := now
		if end.DueAt != nil {
			due = epoch(*end.DueAt)
		}
		// A generic settlement cannot discard a durable write receipt or make it replayable. Readiness owns positive confirmation.
		var receipt string
		err := tx.QueryRowContext(ctx, `SELECT result FROM tasks WHERE `+owned+` AND kind IN ('deploy','recover') AND json_extract(result,'$.mutation_started')=1`, c.ID, c.Owner, now).Scan(&receipt)
		if err == nil {
			if end.State != "needs_attention" {
				return errAlreadyStarted
			}
			result = receipt
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if runID > 0 {
			status := "failed"
			switch end.State {
			case "succeeded":
				status = "success"
			case "no_change", "skipped":
				status = "skipped"
			}
			var raw, receipt string
			var from, to *string
			run := runSettlement{run: runID, status: status, message: stringValueOrNil(end.Message)}
			err := tx.QueryRowContext(ctx, `SELECT result,r.executor_id,r.started_at,r.from_version,r.to_version,
				json_object('name',e.name,'deployment_environment_type',e.deployment_environment_type,'target_ref',json(e.target_ref),'tracker_name',e.tracker_name,'tracker_source_id',e.tracker_source_id)
				FROM tasks t JOIN executor_run_history r ON r.id=json_extract(t.result,'$.run_id') AND r.executor_id=json_extract(t.payload,'$.executor_id')
				JOIN executors e ON e.id=r.executor_id WHERE t.id=? AND t.owner=? AND t.state='running' AND t.lease_until>? AND t.kind='deploy'
				AND r.id=? AND r.status IN ('queued','running') AND r.finished_at IS NULL`, c.ID, c.Owner, now, runID).Scan(&receipt, &run.executor, &run.start, &from, &to, &raw)
			if errors.Is(err, sql.ErrNoRows) {
				return errLeaseLost
			}
			if err != nil {
				return err
			}
			run.cfg, err = materialJSON(&raw)
			if err != nil {
				return err
			}
			run.from, run.to = stringValueOrNil(from), stringValueOrNil(to)
			if status == "failed" && run.message == nil {
				run.message = stringValueOrNil(end.Code)
			}
			if err := run.save(ctx, tx, at); err != nil {
				return err
			}
			result = receipt
		}
		r, e := tx.ExecContext(ctx, `UPDATE tasks SET state=?,error_code=?,message=?,result=?,due_at=?,updated_at=?,owner=NULL,lease_until=NULL WHERE `+owned, end.State, end.Code, end.Message, result, due, now, c.ID, c.Owner, now)
		if e != nil {
			return e
		}
		n, e := r.RowsAffected()
		if runID > 0 && e == nil && n != 1 {
			return errLeaseLost
		}
		if e != nil || n == 0 {
			return e
		}
		r, e = tx.ExecContext(ctx, `UPDATE task_attempts SET state=?,error_code=?,message=?,result=?,finished_at=? WHERE task_id=? AND owner=? AND finished_at IS NULL`, end.State, end.Code, end.Message, result, now, c.ID, c.Owner)
		if runID > 0 && e == nil {
			if n, e = r.RowsAffected(); e == nil && n != 1 {
				return errLeaseLost
			}
		}
		if e == nil && end.State == "superseded" && end.Code != nil && *end.Code == "configuration_changed" {
			e = requeueSurvivingReceipts(ctx, tx, c.ID, at)
		}
		ok = e == nil
		return e
	})
	return ok && e == nil, e
}

// RecoverExpired leaves readiness handoffs alone: an observation, not a task worker, owns settlement.
// all is for offline single-consumer startup only, after the previous writer has stopped.
func (q *Queue) RecoverExpired(ctx context.Context, all bool) (int64, error) {
	var n int64
	e := q.transaction(ctx, func(tx *sql.Tx) error {
		now := q.now()
		stamp := epoch(now)
		if all { // Only exclusive startup may retire runs left by the previous process.
			if err := compactReadinessBlocks(ctx, tx, 0); err != nil {
				return err
			}
			// A lease alone is not a write. Never replay an attempt or an observation.
			r, err := tx.ExecContext(ctx, `UPDATE tasks SET state='queued',owner=NULL,lease_until=NULL,updated_at=?
				WHERE kind='deploy' AND state='running' AND owner IS NOT NULL AND attempts=0 AND NOT approval_pending
				AND (result IS NULL OR json_type(result,'$.mutation_started')='false' OR json_type(result,'$.admission_evidence_failures')='integer' AND json_type(result,'$.mutation_started') IS NULL)
				AND json_extract(result,'$.run_id') IS NULL
				AND NOT EXISTS (SELECT 1 FROM task_attempts a WHERE a.task_id=tasks.id)
				AND NOT EXISTS (SELECT 1 FROM deployment_observations o WHERE o.task_id=tasks.id)`, stamp)
			if err != nil {
				return err
			}
			n, err = r.RowsAffected()
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE source_fetch_runs SET status='failed',error_message='Source fetch interrupted by application restart',finished_at=? WHERE status='running'`, fetchStamp(now)); err != nil {
				return err
			}
		}
		const lost = `SELECT t.id FROM tasks t WHERE t.state='running' AND (? OR t.lease_until<=?) AND NOT EXISTS (SELECT 1 FROM deployment_observations o WHERE o.task_id=t.id AND o.state IN ('waiting','finalizing'))`
		// Release only this interrupted recovery's claim. The task remains uncertain, not replayable.
		if _, e := tx.ExecContext(ctx, `DELETE FROM executor_snapshot_claims WHERE EXISTS(SELECT 1 FROM tasks t WHERE t.kind='recover' AND t.id IN (`+lost+`) AND json_extract(t.result,'$.phase')='recovering' AND json_extract(t.result,'$.run_id')=executor_snapshot_claims.executor_run_id AND json_extract(t.payload,'$.executor_id')=executor_snapshot_claims.executor_id AND json_extract(t.payload,'$.snapshot_id')=executor_snapshot_claims.snapshot_id)`, all, stamp); e != nil {
			return e
		}
		_, e := tx.ExecContext(ctx, `UPDATE executor_run_history SET status='failed',finished_at=?,message='Task worker interrupted; verification required' WHERE status IN ('queued','running') AND id IN (SELECT json_extract(result,'$.run_id') FROM tasks WHERE kind!='fetch' AND id IN (`+lost+`))`, now.Local().Format("2006-01-02T15:04:05.999999"), all, stamp)
		if e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, `UPDATE task_attempts SET state='interrupted',error_code='worker_interrupted',finished_at=? WHERE finished_at IS NULL AND task_id IN (`+lost+`)`, stamp, all, stamp)
		if e != nil {
			return e
		}
		r, e := tx.ExecContext(ctx, `UPDATE tasks SET state=CASE WHEN kind='fetch' THEN CASE WHEN attempts<=max_retries THEN 'retry_wait' ELSE 'failed' END WHEN kind='deploy' AND json_type(result,'$.mutation_started')='false' THEN 'failed' ELSE 'needs_attention' END,error_code='worker_interrupted',owner=NULL,lease_until=NULL,due_at=?,updated_at=? WHERE id IN (`+lost+`)`, stamp, stamp, all, stamp)
		if e != nil {
			return e
		}
		settled, e := r.RowsAffected()
		n += settled
		return e
	})
	if e != nil {
		return 0, e
	}
	return n, nil
}
