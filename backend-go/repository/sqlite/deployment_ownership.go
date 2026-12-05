package sqlite

import (
	"context"
	"database/sql"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
)

func deploymentOwnershipReason(ctx context.Context, tx *sql.Tx, ev deployplan.Evidence, installation, target, identity string) (string, error) {
	reason := ev.OwnershipReason(installation, target)
	if reason != "target_marker_conflict" {
		return reason, nil
	}
	stale := map[string]bool{}
	for _, m := range ev.Markers {
		owner, schema := m["releasetracker.io/managed-by"], m["releasetracker.io/schema"]
		if owner != nil && owner != installation {
			return "foreign_owner", nil
		}
		if schema != nil && schema != "1" {
			return "marker_schema_unsupported", nil
		}
		previous := m["releasetracker.io/target-id"]
		if previous == nil || previous == target {
			continue
		}
		tid, ok := previous.(string)
		if !ok || owner != installation || schema != "1" {
			return reason, nil
		}
		var proof bool
		e := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM deployment_plans p JOIN tasks t ON t.id=p.task_id WHERE p.target_id=? AND p.identity_key=? AND p.approved_at IS NOT NULL AND json_extract(t.result,'$.mutation_started')=1 AND (? IS NULL OR CAST(p.task_id AS TEXT)=?) AND NOT EXISTS(SELECT 1 FROM executors e WHERE e.id=p.executor_id))`, tid, identity, m["releasetracker.io/deployment-id"], m["releasetracker.io/deployment-id"]).Scan(&proof)
		if e != nil {
			return "", e
		}
		if !proof {
			return reason, nil
		}
		stale[tid] = true
	}
	// A grouped target cannot merge multiple archived owners into one claim.
	if len(stale) == 1 {
		return "marker_missing", nil
	}
	return reason, nil
}
