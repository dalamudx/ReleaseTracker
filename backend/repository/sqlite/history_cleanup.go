package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

type trackerCleanup struct {
	Channels                                         []quotaBucket
	Protected, Deleted, Links, Sources, Observations int
}

// Called inside the same immediate transaction as selection. Never delete from a stale plan.
func pruneTrackerHistory(ctx context.Context, tx *sql.Tx, tracker int64, limit int, now time.Time) (trackerCleanup, error) {
	var summary trackerCleanup
	if limit < 1 || limit > 1000 {
		return summary, errors.New("invalid history quota")
	}
	var fk bool
	if err := tx.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fk); err != nil {
		return summary, err
	}
	if !fk {
		return summary, errors.New("history cleanup requires enabled foreign keys")
	}
	refs, err := activeTaskReferences(ctx, tx)
	if err != nil {
		return summary, err
	}
	summary.Deleted, summary.Protected, err = pruneMergedHistory(ctx, tx, tracker, refs)
	if err != nil {
		return summary, err
	}
	history, err := readAuditHistory(ctx, tx, tracker)
	if err != nil {
		return summary, err
	}
	cols, err := retentionChannels(ctx, tx, tracker)
	if err != nil {
		return summary, err
	}
	plan, err := planAuditQuota(history, cols, refs, limit)
	if err != nil {
		return summary, err
	}
	summary.Channels = plan.Channels
	summary.Protected += plan.Protected
	if len(plan.Remove) == 0 {
		return summary, nil
	}
	ids, err := json.Marshal(plan.Remove)
	if err != nil {
		return summary, err
	}
	removed := string(ids)
	// Stage only affected source IDs, not every orphan in the database.
	var candidates string
	err = tx.QueryRowContext(ctx, `SELECT json_group_array(id) FROM (
 SELECT source_release_history_id AS id FROM tracker_release_history_sources WHERE tracker_release_history_id IN (SELECT value FROM json_each(?))
 UNION SELECT primary_source_release_history_id FROM tracker_release_history WHERE id IN (SELECT value FROM json_each(?)))`, removed, removed).Scan(&candidates)
	if err != nil {
		return summary, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT OR REPLACE INTO tracker_release_history_tombstones (aggregate_tracker_id,identity_key,retention_count,pruned_at) SELECT aggregate_tracker_id,identity_key,?,? FROM tracker_release_history WHERE id IN (SELECT value FROM json_each(?))`, limit, now.UTC().Format("2006-01-02T15:04:05.000000"), removed); err != nil {
		return summary, err
	}
	deleteRows := func(query string, ids string) (int, error) {
		r, err := tx.ExecContext(ctx, query, ids)
		if err != nil {
			return 0, err
		}
		n, err := r.RowsAffected()
		return int(n), err
	}
	if summary.Links, err = deleteRows(`DELETE FROM tracker_release_history_sources WHERE tracker_release_history_id IN (SELECT value FROM json_each(?))`, removed); err != nil {
		return summary, err
	}
	n, err := deleteRows(`DELETE FROM tracker_release_history WHERE id IN (SELECT value FROM json_each(?))`, removed)
	if err != nil {
		return summary, err
	}
	summary.Deleted += n
	var orphans string
	err = tx.QueryRowContext(ctx, `SELECT json_group_array(s.id) FROM source_release_history s
 WHERE s.id IN (SELECT value FROM json_each(?))
 AND NOT EXISTS(SELECT 1 FROM tracker_release_history h WHERE h.primary_source_release_history_id=s.id)
 AND NOT EXISTS(SELECT 1 FROM tracker_release_history_sources l WHERE l.source_release_history_id=s.id)
 AND NOT EXISTS(SELECT 1 FROM source_release_run_observations o WHERE o.source_release_history_id=s.id
   AND o.source_fetch_run_id=(SELECT MAX(r.id) FROM source_fetch_runs r WHERE r.tracker_source_id=s.tracker_source_id
     AND r.status='success' AND NOT EXISTS(SELECT 1 FROM source_inventory_scans i WHERE i.tracker_source_id=s.tracker_source_id)))`, candidates).Scan(&orphans)
	if err != nil {
		return summary, err
	}
	if summary.Observations, err = deleteRows(`DELETE FROM source_release_run_observations WHERE source_release_history_id IN (SELECT value FROM json_each(?))`, orphans); err != nil {
		return summary, err
	}
	summary.Sources, err = deleteRows(`DELETE FROM source_release_history WHERE id IN (SELECT value FROM json_each(?))`, orphans)
	return summary, err
}
