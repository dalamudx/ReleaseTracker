package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/policy"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/taskmgmt"
)

var (
	ErrSnapshotLocked = taskmgmt.ErrSnapshotLocked
	ErrSnapshotInUse  = taskmgmt.ErrSnapshotInUse
)

const (
	defaultReleaseHistoryRetention   = 20
	defaultExecutorSnapshotRetention = 10
	minHistoryRetentionCount         = 1
	maxHistoryRetentionCount         = 1000
	vacuumDeletedThreshold           = 1000
	vacuumFreelistRatioThreshold     = 0.2
)

type ReleaseHistoryCleanupResult = policy.ReleaseHistoryCleanupResult
type SnapshotHistoryCleanupResult = policy.SnapshotHistoryCleanupResult

// PruneFetchRuns conservatively removes aged, unreferenced source_fetch_runs in bounded batches.
// Audit anchors (latest per source, first/last pointers, webhook refresh requests) and task_triggers are never pruned.
func (q *Queue) PruneFetchRuns(ctx context.Context, days, batch int, now time.Time) (int64, error) {
	if days < 1 || batch < 1 || batch > 1000 {
		return 0, errors.New("Invalid retention bounds")
	}
	if now.IsZero() {
		now = q.now()
	}
	cutoff := now.AddDate(0, 0, -days).Format("2006-01-02T15:04:05.000000")

	var removed int64
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
			SELECT r.id FROM source_fetch_runs r
			WHERE r.finished_at IS NOT NULL AND r.finished_at < ?
			  AND r.id != (SELECT MAX(id) FROM source_fetch_runs WHERE tracker_source_id=r.tracker_source_id)
			  AND NOT EXISTS (SELECT 1 FROM source_release_history h WHERE h.first_source_fetch_run_id=r.id)
			  AND NOT EXISTS (SELECT 1 FROM source_release_aliases a WHERE a.first_source_fetch_run_id=r.id OR a.last_source_fetch_run_id=r.id)
			  AND NOT EXISTS (SELECT 1 FROM source_refresh_requests w WHERE w.source_fetch_run_id=r.id)
			ORDER BY r.id LIMIT ?
		`, cutoff, batch)
		if err != nil {
			return err
		}
		var ids []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		idJSON, err := json.Marshal(ids)
		if err != nil {
			return err
		}
		idList := string(idJSON)
		for _, table := range []string{"source_release_run_observations", "source_release_alias_run_observations"} {
			if _, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE source_fetch_run_id IN (SELECT value FROM json_each(?))", idList); err != nil {
				return err
			}
		}
		res, err := tx.ExecContext(ctx, "DELETE FROM source_fetch_runs WHERE id IN (SELECT value FROM json_each(?))", idList)
		if err != nil {
			return err
		}
		removed, err = res.RowsAffected()
		return err
	})
	return removed, err
}

// PruneOldExecutorRuns deletes aged terminal executor_run_history rows while preserving all active/audit references.
func (q *Queue) PruneOldExecutorRuns(ctx context.Context, days int, now time.Time) (int64, error) {
	if days < 1 {
		return 0, errors.New("Invalid retention bounds")
	}
	if now.IsZero() {
		now = q.now()
	}
	cutoff := now.AddDate(0, 0, -days).Format("2006-01-02T15:04:05.000000")

	var deleted int64
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `
			DELETE FROM executor_run_history
			WHERE started_at < ?
			  AND status IN ('success', 'skipped', 'failed')
			  AND id != COALESCE((SELECT MAX(h.id) FROM executor_run_history h WHERE h.executor_id=executor_run_history.executor_id AND h.status!='skipped'), -1)
			  AND NOT EXISTS (SELECT 1 FROM executor_snapshots s WHERE s.executor_run_id=executor_run_history.id)
			  AND NOT EXISTS (SELECT 1 FROM executor_notification_intents n WHERE n.run_id=executor_run_history.id)
			  AND NOT EXISTS (SELECT 1 FROM deployment_observations o WHERE o.run_id=executor_run_history.id)
			  AND NOT EXISTS (SELECT 1 FROM tasks t WHERE json_extract(t.result,'$.run_id')=executor_run_history.id)
			  AND NOT EXISTS (SELECT 1 FROM executor_notification_outbox n WHERE n.run_id=executor_run_history.id)
			  AND NOT EXISTS (SELECT 1 FROM executor_snapshot_claims c WHERE c.executor_run_id=executor_run_history.id)
		`, cutoff)
		if err != nil {
			return err
		}
		deleted, err = res.RowsAffected()
		return err
	})
	return deleted, err
}

// A queued recovery needs both its source and any safety snapshot until settlement.
const activeSnapshotTask = `SELECT t.id FROM tasks t WHERE t.kind='recover'
	AND t.state IN ('queued','running','retry_wait','needs_attention','awaiting_approval')
	AND json_extract(t.payload,'$.executor_id')=executor_snapshots.executor_id
	AND executor_snapshots.id IN (json_extract(t.payload,'$.snapshot_id'),json_extract(t.result,'$.pre_rollback_snapshot_id'))`

// PruneExecutorSnapshots removes unlocked, unclaimed snapshots beyond the newest retention count for executorID.
func (q *Queue) PruneExecutorSnapshots(ctx context.Context, executorID int64, retention int) ([]int64, error) {
	if retention < minHistoryRetentionCount {
		return nil, nil
	}
	var deleted []int64
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
			SELECT id, locked FROM executor_snapshots
			WHERE executor_id = ?
			ORDER BY created_at DESC, id DESC
			LIMIT 10000
		`, executorID)
		if err != nil {
			return err
		}
		type snapRow struct {
			id     int64
			locked bool
		}
		var all []snapRow
		for rows.Next() {
			var r snapRow
			if err := rows.Scan(&r.id, &r.locked); err != nil {
				rows.Close()
				return err
			}
			all = append(all, r)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(all) <= retention {
			return nil
		}
		var candidateIDs []int64
		for _, r := range all[retention:] {
			if !r.locked {
				candidateIDs = append(candidateIDs, r.id)
			}
		}
		if len(candidateIDs) == 0 {
			return nil
		}
		idJSON, err := json.Marshal(candidateIDs)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `
			DELETE FROM executor_snapshots
			WHERE executor_id = ?
			  AND id IN (SELECT value FROM json_each(?))
			  AND locked = 0
			  AND NOT EXISTS (SELECT 1 FROM executor_snapshot_claims c WHERE c.snapshot_id = executor_snapshots.id)
			  AND NOT EXISTS (`+activeSnapshotTask+`)
		`, executorID, string(idJSON))
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n == 0 {
			return err
		}
		remRows, err := tx.QueryContext(ctx, `
			SELECT id FROM executor_snapshots
			WHERE executor_id = ? AND id IN (SELECT value FROM json_each(?))
		`, executorID, string(idJSON))
		if err != nil {
			return err
		}
		remaining := map[int64]bool{}
		for remRows.Next() {
			var id int64
			if err := remRows.Scan(&id); err != nil {
				remRows.Close()
				return err
			}
			remaining[id] = true
		}
		remRows.Close()
		if err := remRows.Err(); err != nil {
			return err
		}
		for _, id := range candidateIDs {
			if !remaining[id] {
				deleted = append(deleted, id)
			}
		}
		return nil
	})
	return deleted, err
}

// DeleteExecutorSnapshot deletes a single executor snapshot unless locked or claimed by an in-flight rollback.
func (q *Queue) DeleteExecutorSnapshot(ctx context.Context, token string, executorID, snapshotID int64) error {
	return q.transaction(ctx, func(tx *sql.Tx) error {
		if _, err := (identity.Access{Reader: sessionQueries{tx}, Key: q.JWTKey()}).Read(ctx, token, true); err != nil {
			return err
		}
		var exists int
		if err := tx.QueryRowContext(ctx, "SELECT 1 FROM executors WHERE id=?", executorID).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
			return taskmgmt.ErrExecutorMissing
		} else if err != nil {
			return err
		}
		var locked bool
		if err := tx.QueryRowContext(ctx, "SELECT locked FROM executor_snapshots WHERE id=? AND executor_id=?", snapshotID, executorID).Scan(&locked); errors.Is(err, sql.ErrNoRows) {
			return taskmgmt.ErrSnapshotMissing
		} else if err != nil {
			return err
		}
		if locked {
			return ErrSnapshotLocked
		}
		res, err := tx.ExecContext(ctx, `
			DELETE FROM executor_snapshots
			WHERE executor_id = ? AND id = ? AND locked = 0
			  AND NOT EXISTS (SELECT 1 FROM executor_snapshot_claims c WHERE c.snapshot_id = executor_snapshots.id)
			  AND NOT EXISTS (`+activeSnapshotTask+`)
		`, executorID, snapshotID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 1 {
			return nil
		}
		return ErrSnapshotInUse
	})
}

func readClampedRetention(ctx context.Context, q *Queue, key string, fallback int) int {
	raw, err := q.SettingValue(ctx, key)
	if err != nil || strings.TrimSpace(raw) == "" {
		return fallback
	}
	v, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || v < minHistoryRetentionCount || v > maxHistoryRetentionCount {
		return fallback
	}
	return v
}

// CleanupReleaseHistory prunes all aggregate trackers using the configured or overridden retention quota,
// optionally reclaims SQLite space, and records cleanup telemetry in settings.
func (q *Queue) CleanupReleaseHistory(ctx context.Context, retentionOverride *int, reclaim bool) (ReleaseHistoryCleanupResult, error) {
	retention := readClampedRetention(ctx, q, policy.ReleaseRetentionKey, defaultReleaseHistoryRetention)
	if retentionOverride != nil {
		retention = *retentionOverride
		if retention < minHistoryRetentionCount {
			retention = minHistoryRetentionCount
		}
		if retention > maxHistoryRetentionCount {
			retention = maxHistoryRetentionCount
		}
	}
	res := ReleaseHistoryCleanupResult{
		Action:         "release_history_cleanup",
		RetentionCount: retention,
	}
	now := q.now()
	if err := q.transaction(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, "SELECT id FROM aggregate_trackers ORDER BY id")
		if err != nil {
			return err
		}
		var trackerIDs []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			trackerIDs = append(trackerIDs, id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, tid := range trackerIDs {
			res.TrackersScanned++
			s, err := pruneTrackerHistory(ctx, tx, tid, retention, now)
			if err != nil {
				return err
			}
			res.TrackerReleaseHistoryDeleted += s.Deleted
			res.TrackerReleaseHistorySourcesDeleted += s.Links
			res.SourceReleaseHistoryDeleted += s.Sources
			res.SourceReleaseRunObservationsDeleted += s.Observations
		}
		return nil
	}); err != nil {
		return res, err
	}

	deletedTotal := res.TrackerReleaseHistoryDeleted +
		res.TrackerReleaseHistorySourcesDeleted +
		res.SourceReleaseHistoryDeleted +
		res.SourceReleaseRunObservationsDeleted
	if reclaim && deletedTotal > 0 {
		if _, err := q.db.ExecContext(ctx, "PRAGMA optimize"); err != nil {
			return res, err
		}
		res.SQLiteOptimizePerformed = true
		if _, err := q.db.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
			return res, err
		}
		res.WALCheckpointPerformed = true
		var pageCount, freelistCount int
		_ = q.db.QueryRowContext(ctx, "PRAGMA page_count").Scan(&pageCount)
		_ = q.db.QueryRowContext(ctx, "PRAGMA freelist_count").Scan(&freelistCount)
		shouldVacuum := deletedTotal >= vacuumDeletedThreshold ||
			(freelistCount >= vacuumDeletedThreshold && pageCount > 0 && float64(freelistCount)/float64(pageCount) >= vacuumFreelistRatioThreshold)
		if shouldVacuum {
			if _, err := q.db.ExecContext(ctx, "VACUUM"); err != nil {
				return res, err
			}
			res.VacuumPerformed = true
		}
	}

	summaryBytes, err := json.Marshal(res)
	if err != nil {
		return res, err
	}
	stamp := q.now().Format("2006-01-02T15:04:05.000000")
	if err := q.transaction(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			"INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES('internal.release_history_cleanup_last_result',?,?),('internal.release_history_cleanup_last_success',?,?)",
			string(summaryBytes), stamp, stamp, stamp,
		); err != nil {
			return err
		}
		return nil
	}); err != nil {
		return res, fmt.Errorf("record cleanup result: %w", err)
	}
	return res, nil
}

// CleanupSnapshotHistory applies executor snapshot retention across all configured executors.
func (q *Queue) CleanupSnapshotHistory(ctx context.Context) (SnapshotHistoryCleanupResult, error) {
	retention := readClampedRetention(ctx, q, policy.SnapshotRetentionKey, defaultExecutorSnapshotRetention)
	res := SnapshotHistoryCleanupResult{
		Action:         "snapshot_history_cleanup",
		RetentionCount: retention,
	}
	rows, err := q.db.QueryContext(ctx, "SELECT id FROM executors ORDER BY id")
	if err != nil {
		return res, err
	}
	var execIDs []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return res, err
		}
		execIDs = append(execIDs, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return res, err
	}
	for _, eid := range execIDs {
		res.ExecutorsScanned++
		deleted, err := q.PruneExecutorSnapshots(ctx, eid, retention)
		if err != nil {
			return res, err
		}
		if len(deleted) > 0 {
			res.ExecutorsPruned++
			res.SnapshotsDeleted += len(deleted)
		}
	}
	return res, nil
}
