package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var ociAlias = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)

const webhookRequestRows = `SELECT a.name,r.id,s.id,r.attempts,d.summary FROM source_refresh_requests r JOIN aggregate_tracker_sources s ON s.id=r.tracker_source_id JOIN aggregate_trackers a ON a.id=s.aggregate_tracker_id JOIN webhook_deliveries d ON d.id=r.delivery_id`

// Mirror the authoritative task rather than retrying a delivery because a process restarted.
// Limit changed rows, not the first 1000 live rows: unchanged receipts must not starve later ones.
const mirrorFetchReceipts = `WITH desired AS MATERIALIZED (
 SELECT r.id,CASE t.state WHEN 'queued' THEN 'deferred' WHEN 'retry_wait' THEN 'deferred' WHEN 'running' THEN 'running' WHEN 'succeeded' THEN 'completed' WHEN 'no_change' THEN 'no_change' WHEN 'skipped' THEN 'ignored' WHEN 'superseded' THEN 'ignored' WHEN 'cancelled' THEN 'ignored' ELSE 'failed' END AS state,
 coalesce(t.error_code,'') AS reason,t.due_at,t.attempts,coalesce(json_extract(t.result,'$.source_fetch_run_ids."'||r.tracker_source_id||'"'),r.source_fetch_run_id) AS run_id FROM source_refresh_requests r JOIN tasks t ON t.id=r.task_id AND t.kind='fetch' WHERE r.state IN ('pending','running','deferred')),
 changed AS (SELECT d.* FROM desired d JOIN source_refresh_requests r ON r.id=d.id WHERE (r.state,r.reason,r.due_at,r.attempts,r.source_fetch_run_id,r.lease_until) IS NOT (d.state,d.reason,d.due_at,d.attempts,d.run_id,NULL) ORDER BY d.id LIMIT 1000)
 UPDATE source_refresh_requests AS r SET state=d.state,reason=d.reason,due_at=d.due_at,attempts=d.attempts,source_fetch_run_id=d.run_id,lease_until=NULL FROM changed d WHERE r.id=d.id`

// DispatchWebhookFetch links one tracker's due receipts to a fetch atomically. No upstream I/O.
func (q *Queue) DispatchWebhookFetch(ctx context.Context, now time.Time) (int64, error) {
	var task int64
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		if _, e := tx.ExecContext(ctx, mirrorFetchReceipts); e != nil {
			return e
		}
		stamp := epoch(now)
		// A released dispatcher may have stopped between claiming a request and linking its task.
		if _, e := tx.ExecContext(ctx, `UPDATE source_refresh_requests SET state='pending',lease_until=NULL WHERE task_id IS NULL AND state='running' AND lease_until<?`, stamp); e != nil {
			return e
		}
		const due = `r.task_id IS NULL AND r.state IN ('pending','deferred') AND r.due_at<=?`
		rows, e := tx.QueryContext(ctx, webhookRequestRows+` WHERE `+due+` AND a.id=(SELECT s.aggregate_tracker_id FROM source_refresh_requests r JOIN aggregate_tracker_sources s ON s.id=r.tracker_source_id WHERE `+due+` ORDER BY r.due_at,r.id LIMIT 1) ORDER BY r.id LIMIT 1000`, stamp, stamp)
		if e != nil {
			return e
		}
		task, e = enqueueWebhookRows(ctx, tx, rows, now)
		return e
	})
	if err != nil {
		return 0, err
	}
	return task, nil
}

func enqueueWebhookRows(ctx context.Context, tx *sql.Tx, rows *sql.Rows, now time.Time) (int64, error) {
	var e error
	stamp := epoch(now)
	defer rows.Close()
	req := FetchRequest{Mode: "webhook"}
	var keys []string
	for rows.Next() {
		var id, source int64
		var tries int
		var summary string
		if e = rows.Scan(&req.Tracker, &id, &source, &tries, &summary); e != nil {
			return 0, e
		}
		req.RequestIDs = append(req.RequestIDs, id)
		keys = append(keys, strconv.FormatInt(id, 10))
		if !slices.Contains(req.SourceIDs, source) {
			req.SourceIDs = append(req.SourceIDs, source)
		}
		req.InitialAttempts = max(req.InitialAttempts, tries)
		var event struct{ Kind, Ref string }
		if json.Unmarshal([]byte(summary), &event) == nil && event.Kind == "workflow" {
			ref := strings.TrimSpace(event.Ref)
			if !strings.HasPrefix(ref, "refs/heads/") {
				ref = strings.TrimPrefix(ref, "refs/tags/")
			} else {
				ref = strings.TrimPrefix(ref, "refs/heads/")
			}
			if ociAlias.MatchString(ref) && !slices.Contains(req.PriorityAliases, ref) {
				req.PriorityAliases = append(req.PriorityAliases, ref)
			}
		}
	}
	if e = rows.Err(); e != nil {
		return 0, e
	}
	rows.Close()
	if len(keys) == 0 {
		return 0, nil
	}
	key := "webhook-requests:" + strings.Join(keys, ",")
	req.TriggerKey = &key
	if req.InitialAttempts > 0 {
		retries := 3
		req.MaxRetries = &retries
	}
	ids, e := json.Marshal(req.RequestIDs)
	if e != nil {
		return 0, e
	}
	in, e := buildFetch(ctx, tx, req)
	if errors.Is(e, errFetchDisabled) || errors.Is(e, errFetchSources) {
		_, e = tx.ExecContext(ctx, `UPDATE source_refresh_requests SET state='ignored',reason='configuration_changed',due_at=?,lease_until=NULL WHERE id IN (SELECT value FROM json_each(?))`, stamp, string(ids))
		return 0, e
	}
	if e != nil {
		return 0, e
	}
	task, e := enqueueTx(ctx, tx, in, now)
	if e != nil {
		return 0, e
	}
	_, e = tx.ExecContext(ctx, `UPDATE source_refresh_requests SET task_id=?,state='running',lease_until=? WHERE id IN (SELECT value FROM json_each(?))`, task, stamp+600, string(ids))
	return task, e
}

// Replace only a strictly smaller authorized subset. An unrelated configuration edit must not loop the task.
func requeueSurvivingReceipts(ctx context.Context, tx *sql.Tx, task int64, now time.Time) error {
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT payload FROM tasks WHERE id=? AND kind='fetch' AND json_extract(payload,'$.trigger_mode')='webhook' AND json_array_length(payload,'$.request_ids')>1 AND NOT EXISTS(SELECT 1 FROM task_attempts WHERE task_id=tasks.id)`, task).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	p, err := decodeFetch(raw)
	if err != nil {
		return err
	}
	var keep []int64
	for _, id := range p.Requests {
		_, e := currentReceiptSource(ctx, tx, p, task, id)
		if errors.Is(e, errFetchChanged) {
			continue
		}
		if e != nil {
			return e
		}
		keep = append(keep, id)
	}
	if len(keep) == 0 || len(keep) == len(p.Requests) {
		return nil
	}
	ids, err := json.Marshal(keep)
	if err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, webhookRequestRows+` WHERE r.task_id=? AND r.id IN (SELECT value FROM json_each(?)) ORDER BY r.id`, task, string(ids))
	if err != nil {
		return err
	}
	_, err = enqueueWebhookRows(ctx, tx, rows, now)
	return err
}
