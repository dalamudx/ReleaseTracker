package sqlite

import (
	"context"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/schedule"
)

func (q *Queue) WorkerPolicy(ctx context.Context) (schedule.Policy, error) {
	var poll, cap, zone string
	err := q.db.QueryRowContext(ctx, `SELECT
 COALESCE(MAX(CASE key WHEN 'system.worker_poll_seconds' THEN value END),''),
 COALESCE(MAX(CASE key WHEN 'system.mutation_concurrency' THEN value END),''),
 COALESCE(MAX(CASE key WHEN 'system.timezone' THEN value END),'')
 FROM settings WHERE key IN ('system.worker_poll_seconds','system.mutation_concurrency','system.timezone')`).Scan(&poll, &cap, &zone)
	return schedule.Settings(poll, cap, zone), err
}
