package sqlite

import (
	"context"
	"database/sql"
	"reflect"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
)

// ReviewHelmDeploymentTask reads the selected chart and installed receipt, then rechecks them after remote reads. It grants no write permission.
func (q *Queue) ReviewHelmDeploymentTask(ctx context.Context, executor, task int64, read func(context.Context, deployenv.Material, map[string]any, []byte, map[string]any, deployplan.HelmArtifact) (deployplan.Evidence, error)) (deployplan.Evidence, error) {
	if read == nil {
		return deployplan.Evidence{}, deployplan.ErrEvidence
	}
	type inputs struct {
		Executor  deploymentSnapshot
		Material  deployenv.Material
		Payload   string
		Selected  fields
		Installed deployplan.HelmArtifact
	}
	load := func() (v inputs, e error) {
		e = q.transaction(ctx, func(tx *sql.Tx) error {
			var scope string
			var baseline bool
			var err error
			v.Payload, scope, baseline, err = evidenceRequest(ctx, tx, executor, task, true)
			if err != nil {
				return err
			}
			p, err := materialJSON(&v.Payload)
			if err != nil {
				return err
			}
			v.Executor, err = storedExecutorSnapshot(ctx, tx, executor, true)
			if err != nil {
				return err
			}
			if v.Executor.Executor["deployment_environment_type"] != "kubernetes" || objMode(v.Executor.Executor["target_ref"]) != "helm_release" {
				return errSnapshotUnsupported
			}
			if p["config_identity"] != v.Executor.Identity || !baseline && scope != v.Executor.ResourceKey {
				return errPayloadChanged
			}
			if !baseline {
				if p["manual"] == true {
					err = verifyLegacyManual(ctx, tx, p, scope)
				} else {
					err = verifyAutomaticTargets(ctx, tx, p)
				}
				if err != nil {
					return err
				}
			}
			targets, _ := p["targets"].([]any)
			if len(targets) != 1 {
				return errStaleDesired
			}
			v.Selected, _ = targets[0].(fields)
			if str(v.Selected["chart_version"]) == "" {
				return errStaleDesired
			}
			v.Installed, err = installedHelmArtifact(ctx, tx.QueryRowContext, executor)
			if err != nil {
				return err
			}
			v.Material, err = q.runtimeMaterial(ctx, tx.QueryRowContext, v.Executor.Executor["deployment_environment_id"].(int64))
			return err
		})
		return
	}
	before, e := load()
	if e != nil {
		return deployplan.Evidence{}, e
	}
	v, e := read(ctx, before.Material, before.Executor.Executor["target_ref"].(fields), q.JWTKey(), before.Selected, before.Installed)
	if e != nil {
		return deployplan.Evidence{}, e
	}
	after, e := load()
	if e != nil {
		return deployplan.Evidence{}, e
	}
	if !reflect.DeepEqual(before, after) {
		return deployplan.Evidence{}, errPayloadChanged
	}
	return v, nil
}
