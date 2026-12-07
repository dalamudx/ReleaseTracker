package sqlite

import (
	"context"
	"database/sql"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
)

// A closed window may settle proven no-op work, but must never stage approval or start an attempt.
func settleClosedDeploymentWindow(ctx context.Context, tx *sql.Tx, c Claim, executor int64, p fields, ev deployplan.Evidence, clock time.Time) (bool, error) {
	var mode string
	if err := tx.QueryRowContext(ctx, `SELECT update_mode FROM executors WHERE id=?`, executor).Scan(&mode); err != nil {
		return false, err
	}
	if mode != "maintenance_window" {
		return false, nil
	}
	delay, err := deploymentWindowDelay(ctx, tx, executor, clock)
	if err != nil || delay == 0 {
		return false, err
	}
	s, err := readExecutorSnapshot(ctx, tx, executor, false, true)
	if err != nil {
		return false, err
	}
	if s.Identity != p["config_identity"] || s.ResourceKey != c.ResourceKey {
		return false, errPayloadChanged
	}
	if err = verifyAutomaticTargets(ctx, tx, p); err != nil {
		return false, err
	}
	state, code, due := "queued", "maintenance_window", clock.Add(delay)
	if ev.Configuration["mode"] == objMode(s.Executor["target_ref"]) && deployplan.AlreadyCurrent(p, ev) {
		state, code, due = "no_change", "already_current", clock
	}
	now := epoch(clock)
	r, err := tx.ExecContext(ctx, `UPDATE tasks SET state=?,error_code=?,due_at=?,updated_at=?,owner=NULL,lease_until=NULL WHERE `+owned+` AND kind='deploy' AND resource_key=? AND attempts=0 AND approval_pending=0`, state, code, epoch(due), now, c.ID, c.Owner, now, c.ResourceKey)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	if err == nil && n != 1 {
		return false, errLeaseLost
	}
	return err == nil, err
}
