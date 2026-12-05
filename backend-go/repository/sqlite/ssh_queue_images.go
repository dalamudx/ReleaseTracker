package sqlite

import (
	"context"
	"database/sql"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
)

// sshQueueImages resolves only the persisted task's currently authorized bindings. A rendered peer is not selected just because it uses the same source, tag or image ID.
func (q *Queue) sshQueueBindings(ctx context.Context, tx *sql.Tx, executor, task int64) (deployplan.BoundServices, error) {
	var raw, scope string
	if e := tx.QueryRowContext(ctx, `SELECT payload,resource_key FROM tasks WHERE id=? AND kind='deploy' AND json_extract(payload,'$.executor_id')=? AND state IN ('queued','retry_wait','running','awaiting_approval')`, task, executor).Scan(&raw, &scope); e != nil {
		return nil, e
	}
	s, e := readExecutorSnapshot(ctx, tx, executor, true, true)
	if e != nil {
		return nil, e
	}
	if s.Executor["runtime_type"] != "ssh" {
		return nil, errSSHOwner
	}
	p, e := materialJSON(&raw)
	if e != nil {
		return nil, e
	}
	if p["config_identity"] != s.Identity || s.ResourceKey != scope {
		return nil, errPayloadChanged
	}
	if p["manual"] == true {
		e = verifyLegacyManual(ctx, tx, p, scope)
	} else {
		e = verifyAutomaticTargets(ctx, tx, p)
	}
	if e != nil {
		return nil, e
	}
	bindings, e := executorBindings(ctx, tx, executor)
	if e != nil {
		return nil, e
	}
	out := deployplan.BoundServices{}
	for _, b := range bindings {
		if b.target == nil {
			continue
		}
		if !b.service.Valid || b.kind != "container" {
			return nil, errSSHOwner
		}
		var raw string
		if e = tx.QueryRowContext(ctx, `SELECT source_config FROM aggregate_tracker_sources WHERE id=?`, b.source).Scan(&raw); e != nil {
			return nil, e
		}
		cfg, e := materialJSON(&raw)
		if e != nil {
			return nil, e
		}
		name := b.service.String
		out[name] = deployplan.ServiceCoordinate{SourceImage: str(cfg["image"]), Registry: str(cfg["registry"]), Tag: str(b.target["deploy_alias"]), Digest: str(b.target["digest"]), Selection: str(s.Executor["image_selection_mode"]), Reference: str(s.Executor["image_reference_mode"])}
	}
	if len(out) == 0 {
		return nil, errNoManualTarget
	}
	return out, nil
}
