package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/task"
	uc "github.com/dalamudx/ReleaseTracker/backend-go/usecase/fetch"
)

var errFetchLease = errors.New("fetch_lease_lost")
var errFetchChanged = task.ErrFetchChanged

// Trust the persisted payload, never a caller-supplied source list or retry count.
func ownedFetch(ctx context.Context, tx *sql.Tx, c Claim, now time.Time) (fetchPayload, error) {
	var raw []byte
	var started bool
	err := tx.QueryRowContext(ctx, `SELECT payload,EXISTS(SELECT 1 FROM task_attempts a WHERE a.task_id=tasks.id AND a.owner=tasks.owner AND a.state='running' AND a.finished_at IS NULL) FROM tasks WHERE kind='fetch' AND `+owned, c.ID, c.Owner, epoch(now)).Scan(&raw, &started)
	if errors.Is(err, sql.ErrNoRows) {
		err = errFetchLease
	}
	if err != nil {
		return fetchPayload{}, err
	}
	p, err := decodeFetch(raw)
	if err != nil {
		return p, err
	}
	ok, err := p.current(ctx, tx)
	if err != nil {
		return p, err
	}
	if !ok {
		return p, errFetchChanged
	}
	// Receipts authorize admission, not publication. A new owner must qualify again.
	if p.Mode == "webhook" && !started {
		err = checkFetchReceipts(ctx, tx, p, c.ID)
	}
	return p, err
}

func webhookSourceIdentity(id, parent, rank int64, key, kind string, cred *string, raw string) (string, error) {
	m, e := sourceModel(id, parent, rank, key, kind, true, cred, raw)
	if e != nil {
		return "", e
	}
	return selection.Hash(fields{"type": kind, "config": m["source_config"], "credential": m["credential_name"]})
}

// A deleted or reassigned receipt cannot authorize the old payload.
func currentReceiptSource(ctx context.Context, tx *sql.Tx, p fetchPayload, taskID, request int64) (int64, error) {
	var id, rank int64
	var key, kind, raw, want string
	var cred *string
	err := tx.QueryRowContext(ctx, `SELECT s.id,s.source_rank,s.source_key,s.source_type,s.credential_name,s.source_config,r.source_identity FROM source_refresh_requests r JOIN webhook_deliveries d ON d.id=r.delivery_id JOIN repository_webhooks h ON h.id=d.webhook_id AND h.enabled=1 AND h.generation=r.webhook_generation JOIN aggregate_tracker_sources s ON s.id=r.tracker_source_id AND s.enabled=1 JOIN aggregate_trackers a ON a.id=s.aggregate_tracker_id AND a.enabled=1 WHERE r.id=? AND r.task_id=? AND r.state IN ('pending','running','deferred') AND a.id=? AND a.name=?`, request, taskID, p.ID, p.Name).Scan(&id, &rank, &key, &kind, &cred, &raw, &want)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, errFetchChanged
	}
	if err != nil {
		return 0, err
	}
	if !slices.Contains(p.Sources, id) {
		return 0, errFetchChanged
	}
	got, err := webhookSourceIdentity(id, p.ID, rank, key, kind, cred, raw)
	if err != nil {
		return 0, err
	}
	if got != want {
		return 0, errFetchChanged
	}
	return id, nil
}
func checkFetchReceipts(ctx context.Context, tx *sql.Tx, p fetchPayload, taskID int64) error {
	// A workflow receipt may target linked sources, not only the source on the hook itself.
	covered := map[int64]bool{}
	for _, request := range p.Requests {
		id, err := currentReceiptSource(ctx, tx, p, taskID, request)
		if err != nil {
			return err
		}
		covered[id] = true
	}
	if len(covered) != len(p.Sources) {
		return errFetchChanged
	}
	return nil
}

// PrepareFetch is retry-neutral: lease loss makes no change and the worker settles a decision via Finish.
func (q *Queue) PrepareFetch(ctx context.Context, c Claim) (*Completion, error) {
	var decision *Completion
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		now := q.now()
		p, e := ownedFetch(ctx, tx, c, now)
		if errors.Is(e, errFetchChanged) {
			code := "configuration_changed"
			decision = &Completion{State: "superseded", Code: &code}
			return nil
		}
		if e != nil {
			return e
		}
		ids, e := json.Marshal(p.Sources)
		if e != nil {
			return e
		}
		var last *string
		if e = tx.QueryRowContext(ctx, `SELECT max(started_at) FROM source_fetch_runs WHERE tracker_source_id IN (SELECT value FROM json_each(?))`, string(ids)).Scan(&last); e != nil || last == nil {
			return e
		}
		at, _, e := legacyTime(*last)
		if e != nil {
			return e
		}
		due := at.Add(30 * time.Second)
		if now.Before(due) {
			code := "source_cooldown"
			decision = &Completion{State: "queued", Code: &code, DueAt: &due, Result: c.Result}
		}
		return nil
	})
	return decision, err
}

func fetchStamp(t time.Time) string {
	t = t.Local().Truncate(time.Microsecond)
	if t.Nanosecond() == 0 {
		return t.Format("2006-01-02T15:04:05")
	}
	return t.Format("2006-01-02T15:04:05.000000")
}

type sourceRun struct {
	claim      Claim
	source, id int64
	history    *checkedHistory
}

// Open the run only after a durable attempt has started. No network call holds a DB transaction.
func (q *Queue) beginSourceRun(ctx context.Context, c Claim, source int64) (sourceRun, error) {
	return q.startSourceRead(ctx, c, source, nil)
}
func (q *Queue) startSourceRead(ctx context.Context, c Claim, source int64, input *uc.Input) (sourceRun, error) {
	var run sourceRun
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		now := q.now()
		p, e := ownedFetch(ctx, tx, c, now)
		if e != nil {
			return e
		}
		if !slices.Contains(p.Sources, source) {
			return errFetchChanged
		}
		stamp := fetchStamp(now)
		run = sourceRun{claim: c, source: source}
		if input != nil {
			if e = q.readFetchInput(ctx, tx, p, source, input); e != nil {
				return e
			}
		}
		return tx.QueryRowContext(ctx, `INSERT INTO source_fetch_runs(tracker_source_id,trigger_mode,started_at,status,created_at) SELECT ?,?,?,'running',? WHERE EXISTS(SELECT 1 FROM task_attempts WHERE task_id=? AND owner=? AND state='running' AND finished_at IS NULL) RETURNING id`, source, p.Mode, stamp, stamp, c.ID, c.Owner).Scan(&run.id)
	})
	if err != nil {
		return sourceRun{}, err
	}
	return run, nil
}

// A failed upstream request records no inventory and publishes no target. Raw errors can contain credentials.
func (q *Queue) failSourceFetch(ctx context.Context, r sourceRun) error {
	return q.transaction(ctx, func(tx *sql.Tx) error {
		now := q.now()
		p, e := ownedFetch(ctx, tx, r.claim, now)
		if e != nil {
			return e
		}
		if !slices.Contains(p.Sources, r.source) {
			return errFetchChanged
		}
		var id int64
		return tx.QueryRowContext(ctx, `UPDATE source_fetch_runs SET status='failed',fetched_count=0,filtered_in_count=0,error_message='Source fetch failed',finished_at=? WHERE id=? AND tracker_source_id=? AND status='running' AND NOT EXISTS(SELECT 1 FROM source_fetch_runs n WHERE n.tracker_source_id=? AND n.id>?) AND EXISTS(SELECT 1 FROM tasks WHERE `+owned+`) RETURNING id`, fetchStamp(now), r.id, r.source, r.source, r.id, r.claim.ID, r.claim.Owner, epoch(q.now())).Scan(&id)
	})
}

// The projection includes retained eligible history, whereas inventory and audit reflect only this fetch.
type sourceFetchResult = uc.Batch

func (q *Queue) saveSourceFetch(ctx context.Context, r *sourceRun, result sourceFetchResult) error {
	if result.Filtered < 0 || result.Filtered > len(result.Items) {
		return errors.New("invalid_source_counts")
	}
	var history checkedHistory
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		now := q.now()
		stamp := fetchStamp(now)
		p, err := ownedFetch(ctx, tx, r.claim, now)
		if err != nil {
			return err
		}
		if !slices.Contains(p.Sources, r.source) {
			return errFetchChanged
		}
		var kind string
		var scanned bool
		if err = tx.QueryRowContext(ctx, `SELECT s.source_type,s.source_rank,EXISTS(SELECT 1 FROM source_inventory_scans WHERE tracker_source_id=s.id) FROM source_fetch_runs f JOIN aggregate_tracker_sources s ON s.id=f.tracker_source_id WHERE f.id=? AND s.id=? AND s.aggregate_tracker_id=? AND f.status='running' AND NOT EXISTS(SELECT 1 FROM source_fetch_runs n WHERE n.tracker_source_id=s.id AND n.id>f.id)`, r.id, r.source, p.ID).Scan(&kind, &history.rank, &scanned); err != nil {
			return err
		}
		if !scanned {
			if err = bootstrapInventory(ctx, tx, r.source, kind, stamp); err != nil {
				return err
			}
		}
		audit, err := auditChanges(ctx, tx, r.source, kind, result.Items)
		if err != nil {
			return err
		}
		if err = saveCandidates(ctx, tx, r.source, kind, result.Listed, result.Items, stamp); err != nil {
			return err
		}
		written, err := appendSourceHistory(ctx, tx, r.source, r.id, audit, stamp)
		if err != nil {
			return err
		}
		history.items, err = checkedHistoryItems(ctx, tx, r.source, kind, result.Observed, written)
		if err != nil {
			return err
		}
		if _, err = replaceSourceObservations(ctx, tx, p.ID, r.source, result.Observed, stamp, stamp); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE source_fetch_runs SET status='success',fetched_count=?,filtered_in_count=?,finished_at=? WHERE id=?`, len(result.Items), result.Filtered, stamp, r.id); err != nil {
			return err
		}
		return q.checkFetchCommit(ctx, tx, r.claim)
	})
	if err == nil {
		r.history = &history
	}
	return err
}

// A write transaction excludes other owners but not the passage of time.
func (q *Queue) checkFetchCommit(ctx context.Context, tx *sql.Tx, c Claim) error {
	var valid bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tasks WHERE `+owned+` AND EXISTS(SELECT 1 FROM task_attempts a WHERE a.task_id=tasks.id AND a.owner=tasks.owner AND a.state='running' AND a.finished_at IS NULL))`, c.ID, c.Owner, epoch(q.now())).Scan(&valid)
	if err != nil {
		return err
	}
	if !valid {
		return errFetchLease
	}
	return nil
}

// Reconcile audit history and publish only complete checks, under the same lease/config fence.
func publishFetchTx(ctx context.Context, tx *sql.Tx, c Claim, p fetchPayload, runs []sourceRun, now time.Time) (map[int64]int64, bool, error) {
	ids := map[int64]int64{}
	for _, r := range runs {
		if r.claim.ID != c.ID || r.claim.Owner != c.Owner || !slices.Contains(p.Sources, r.source) || ids[r.source] != 0 || r.id <= 0 {
			return nil, false, errors.New("invalid_fetch_run_set")
		}
		ids[r.source] = r.id
	}
	if len(ids) != len(p.Sources) {
		return nil, false, errors.New("incomplete_fetch_run_set")
	}
	stamp := fetchStamp(now)
	if err := reconcileCheckedHistory(ctx, tx, p.ID, runs, stamp); err != nil {
		return nil, false, err
	}
	published, err := publishCheckedProjection(ctx, tx, p.ID, ids, stamp)
	if err != nil {
		return nil, false, err
	}
	limit, err := historyQuota(ctx, tx)
	if err != nil {
		return nil, false, err
	}
	_, err = pruneTrackerHistory(ctx, tx, p.ID, limit, now)
	return ids, published, err
}
