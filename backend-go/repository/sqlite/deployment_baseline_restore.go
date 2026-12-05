package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"strconv"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
)

func sameDeploymentMarkers(ev deployplan.Evidence, id int64) bool {
	if len(ev.Markers) == 0 {
		return false
	}
	for _, m := range ev.Markers {
		if m["releasetracker.io/deployment-id"] != strconv.FormatInt(id, 10) {
			return false
		}
	}
	return true
}

func restoreAdmissionBaseline(ctx context.Context, tx *sql.Tx, target admissionTarget, ev deployplan.Evidence, review deployplan.Review, now float64) (bool, error) {
	if target.Baseline != nil && (ev.PreRolloutHash == nil || *target.Baseline != *ev.PreRolloutHash) {
		return false, nil
	}
	if ev.BaselineTaskID == nil || !sameDeploymentMarkers(ev, *ev.BaselineTaskID) {
		return false, nil
	}
	var id int64
	var state string
	e := tx.QueryRowContext(ctx, `SELECT id,state FROM tasks WHERE kind='deploy' AND json_extract(payload,'$.executor_id')=? AND json_extract(result,'$.mutation_started')=1 ORDER BY id DESC LIMIT 1`, target.Executor).Scan(&id, &state)
	if errors.Is(e, sql.ErrNoRows) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	if state != "succeeded" || id != *ev.BaselineTaskID {
		return false, nil
	}
	var planState, summary string
	e = tx.QueryRowContext(ctx, `SELECT state,summary FROM deployment_plans WHERE task_id=? AND executor_id=? AND target_id=? AND identity_key=? AND approved_at IS NOT NULL ORDER BY id DESC LIMIT 1`, id, target.Executor, target.ID, review.IdentityKey).Scan(&planState, &summary)
	if errors.Is(e, sql.ErrNoRows) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	if target.Baseline == nil {
		s, e := materialJSON(&summary)
		if e != nil {
			return false, e
		}
		if ev.ConfigurationHash == nil || *ev.ConfigurationHash == "" || s["desired_configuration_hash"] != *ev.ConfigurationHash {
			return false, nil
		}
	} else if target.LastTask == nil || *target.LastTask != id || planState != "applied" {
		return false, nil
	}
	r, e := tx.ExecContext(ctx, `UPDATE managed_targets SET baseline=?,last_task_id=?,updated_at=? WHERE target_id=? AND executor_id=? AND baseline IS ?`, review.EvidenceHash, id, now, target.ID, target.Executor, target.Baseline)
	if e != nil {
		return false, e
	}
	n, e := r.RowsAffected()
	return n == 1, e
}
