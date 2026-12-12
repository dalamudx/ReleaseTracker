package sqlite

import (
	"context"
	"database/sql"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
)

// An already-current target needs no adoption or approval, even outside a maintenance window.
func (q *Queue) settleBeforeAdmission(ctx context.Context, tx *sql.Tx, c Claim, executor int64, p fields, ev deployplan.Evidence, clock time.Time) (bool, error) {
	delay, err := q.deploymentWindowDelay(ctx, tx, c.ID, clock)
	if err != nil {
		return false, err
	}
	current := deployplan.AlreadyCurrent(p, ev)
	if delay == 0 && !current {
		return false, nil
	}
	s, err := verifyQueuedTarget(ctx, tx, executor, p, c.ResourceKey)
	if err != nil {
		return false, err
	}
	state, code, due := "queued", "maintenance_window", clock.Add(delay)
	if current && ev.Configuration["mode"] != objMode(s.Executor["target_ref"]) {
		return false, errPayloadChanged
	}
	if current {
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
