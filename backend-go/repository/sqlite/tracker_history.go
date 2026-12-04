package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
)

// Foreign keys alone don't prove that all participating sources belong to this tracker.
func ownedHistoryIDs(ctx context.Context, tx *sql.Tx, parent int64, ids []int64) (string, error) {
	b, err := json.Marshal(ids)
	if err != nil {
		return "", err
	}
	data := string(b)
	var wrong bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM json_each(?) j LEFT JOIN source_release_history h ON h.id=j.value LEFT JOIN aggregate_tracker_sources s ON s.id=h.tracker_source_id WHERE s.aggregate_tracker_id IS NOT ?)`, data, parent).Scan(&wrong)
	if err != nil {
		return "", err
	}
	if wrong {
		return "", errors.New("history_source_mismatch")
	}
	return data, nil
}

func upsertTrackerHistory(ctx context.Context, tx *sql.Tx, parent int64, c selection.Candidate, primary int64, support []int64, stamp string) (id int64, fresh bool, err error) {
	key, err := auditHistoryKey(c.Kind, c)
	if err != nil {
		return 0, false, err
	}
	v := strings.TrimSpace(c.Version)
	if c.Kind == "helm" {
		v = normalized(c.AppVersion)
	}
	digest, algo := historyDigest(c.Kind, c)
	sources, err := ownedHistoryIDs(ctx, tx, parent, append([]int64{primary}, support...))
	if err != nil {
		return 0, false, err
	}
	limit, err := historyQuota(ctx, tx)
	if err != nil {
		return 0, false, err
	}
	var skip bool
	err = tx.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT 1 FROM tracker_release_history WHERE aggregate_tracker_id=? AND immutable_key=?) AND EXISTS(SELECT 1 FROM tracker_release_history_tombstones WHERE aggregate_tracker_id=? AND identity_key=? AND retention_count>=?)`, parent, key, parent, key, limit).Scan(&skip)
	if err != nil || skip {
		return 0, false, err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO tracker_release_history(aggregate_tracker_id,identity_key,immutable_key,version,digest,digest_algorithm,primary_source_release_history_id,created_at) VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(aggregate_tracker_id,immutable_key) DO NOTHING`, parent, key, key, v, digest, algo, primary, stamp)
	if err != nil {
		return 0, false, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return 0, false, err
	}
	if n == 1 {
		id, err = result.LastInsertId()
	} else {
		err = tx.QueryRowContext(ctx, `UPDATE tracker_release_history SET version=?,digest=?,digest_algorithm=?,digest_media_type=NULL,digest_platform=NULL,primary_source_release_history_id=? WHERE aggregate_tracker_id=? AND immutable_key=? RETURNING id`, v, digest, algo, primary, parent, key).Scan(&id)
	}
	if err != nil {
		return 0, false, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE tracker_release_history_sources SET contribution_kind='supporting' WHERE tracker_release_history_id=? AND contribution_kind='primary' AND source_release_history_id!=?`, id, primary); err != nil {
		return 0, false, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO tracker_release_history_sources(tracker_release_history_id,source_release_history_id,contribution_kind,created_at) SELECT ?,value,CASE WHEN value=? THEN 'primary' ELSE 'supporting' END,? FROM json_each(?) WHERE true ON CONFLICT(tracker_release_history_id,source_release_history_id) DO UPDATE SET contribution_kind=excluded.contribution_kind`, id, primary, stamp, sources)
	return id, n == 1, err
}

func mergeTrackerHistory(ctx context.Context, tx *sql.Tx, parent, canonical int64, ids []int64, digest *string, stamp string) error {
	if len(ids) == 0 {
		return nil
	}
	sources, err := ownedHistoryIDs(ctx, tx, parent, ids)
	if err != nil {
		return err
	}
	var valid bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tracker_release_history WHERE id=? AND aggregate_tracker_id=? AND primary_source_release_history_id IN (SELECT value FROM json_each(?)))`, canonical, parent, sources).Scan(&valid)
	if err != nil {
		return err
	}
	if !valid {
		return errors.New("history_primary_mismatch")
	}
	// Explicit selection may re-elect an earlier member protected by a pending task. Detach it first.
	if _, err = tx.ExecContext(ctx, `UPDATE tracker_release_history SET merged_into_tracker_release_history_id=NULL WHERE id=?`, canonical); err != nil {
		return err
	}
	const members = `SELECT DISTINCT h.id FROM tracker_release_history h JOIN tracker_release_history_sources x ON x.tracker_release_history_id=h.id WHERE h.aggregate_tracker_id=? AND h.id!=? AND x.source_release_history_id IN (SELECT value FROM json_each(?))`
	if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO tracker_release_history_sources(tracker_release_history_id,source_release_history_id,contribution_kind,created_at) SELECT ?,source_release_history_id,'supporting',created_at FROM tracker_release_history_sources WHERE tracker_release_history_id IN (`+members+`) ORDER BY tracker_release_history_id`, canonical, parent, canonical, sources); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE tracker_release_history SET merged_into_tracker_release_history_id=? WHERE id IN (`+members+`)`, canonical, parent, canonical, sources); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO tracker_release_history_sources(tracker_release_history_id,source_release_history_id,contribution_kind,created_at) SELECT ?,value,'supporting',? FROM json_each(?)`, canonical, stamp, sources); err != nil {
		return err
	}
	if digest != nil {
		var algorithm *string
		if a, _, ok := strings.Cut(*digest, ":"); ok && a != "" {
			algorithm = &a
		}
		_, err = tx.ExecContext(ctx, `UPDATE tracker_release_history SET digest=?,digest_algorithm=? WHERE id=?`, digest, algorithm, canonical)
	}
	return err
}
