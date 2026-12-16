package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend/domain/executormgmt"
)

// ExecutorDraft holds private input to the deployment evidence readers, not an admitted task.
type ExecutorDraft struct {
	Material  deployenv.Material
	Jump      *deployenv.Material
	Ref       map[string]any
	Bindings  deployplan.BoundServices
	Chart     map[string]any
	Installed deployplan.HelmArtifact
}

// PreviewExecutorConfiguration compares an unsaved form without registering targets or staging a plan.
func (q *Queue) PreviewExecutorConfiguration(ctx context.Context, executorID *int64, cfg executormgmt.ExecutorInput, read func(context.Context, ExecutorDraft, []byte) (deployplan.Evidence, error)) (map[string]any, error) {
	result := fields{
		"checked_at":         q.now().UTC().Format(time.RFC3339Nano),
		"mutation_performed": false,
		"configuration_diff": nil,
		"comparison_error":   "runtime_inspection_failed",
	}
	before, err := q.executorDraft(ctx, executorID, cfg)
	switch {
	case errors.Is(err, errNoManualTarget):
		result["comparison_error"] = "no_deployable_version"
	case errors.Is(err, executormgmt.ErrInvalidInput), errors.Is(err, executormgmt.ErrNotFound):
		return nil, err
	case err == nil && read != nil:
		key := q.JWTKey()
		// Do not hold a database transaction over runtime reads or expose private evidence/errors.
		ev, err := read(ctx, before, key)
		if err == nil && ev.ConfigurationDiff != nil {
			after, err := q.executorDraft(ctx, executorID, cfg)
			if err == nil && reflect.DeepEqual(before, after) {
				result["configuration_diff"] = ev.ConfigurationDiff
				result["comparison_error"] = nil
			}
		}
	}
	return result, nil
}

func (q *Queue) executorDraft(ctx context.Context, executorID *int64, cfg executormgmt.ExecutorInput) (v ExecutorDraft, err error) {
	tx, err := q.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return v, err
	}
	defer tx.Rollback()
	if executorID != nil {
		var found int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM executors WHERE id=?`, *executorID).Scan(&found)
		if errors.Is(err, sql.ErrNoRows) {
			return v, fmt.Errorf("%w: Executor not found", executormgmt.ErrNotFound)
		}
		if err != nil {
			return v, err
		}
	}
	form, err := validateExecutorTx(ctx, tx, cfg, executorID)
	if err != nil {
		return v, err
	}
	v.Ref, err = materialJSON(&form.TargetRefJSON)
	if err != nil {
		return v, err
	}
	if err = v.resolveTargets(ctx, tx, form); err != nil {
		return v, err
	}
	if form.DeploymentEnvironmentType == "ssh" {
		v.Material, v.Jump, err = q.sshMaterial(ctx, tx, form.DeploymentEnvironmentID)
	} else {
		v.Material, err = q.runtimeMaterial(ctx, tx.QueryRowContext, form.DeploymentEnvironmentID)
	}
	if err != nil || v.Chart == nil || executorID == nil {
		return v, err
	}
	// A receipt belongs to the persisted release, never to a new or rebound draft target.
	var same bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM executors WHERE id=? AND deployment_environment_id=? AND deployment_environment_type='kubernetes' AND json_extract(target_ref,'$.mode')='helm_release' AND json_extract(target_ref,'$.namespace')=? AND json_extract(target_ref,'$.release_name')=? AND json_extract(target_ref,'$.chart_name')=?)`, *executorID, form.DeploymentEnvironmentID, v.Ref["namespace"], v.Ref["release_name"], v.Ref["chart_name"]).Scan(&same)
	if err == nil && same {
		v.Installed, err = installedHelmArtifact(ctx, tx.QueryRowContext, *executorID)
	}
	return v, err
}

func (v *ExecutorDraft) resolveTargets(ctx context.Context, tx *sql.Tx, form validatedExecutor) error {
	bindings := form.ServiceBindings
	mode := str(v.Ref["mode"])
	single := mode == "container" || mode == "helm_release"
	if single && form.TrackerSourceID != nil {
		bindings = []executormgmt.ServiceBindingInput{{TrackerSourceID: *form.TrackerSourceID, ChannelName: *form.ChannelName}}
	} else if single || len(bindings) == 0 {
		return fmt.Errorf("%w: bindings do not match target mode", executormgmt.ErrInvalidInput)
	}
	kind := "container"
	if mode == "helm_release" {
		kind = "helm"
	}
	v.Bindings = deployplan.BoundServices{}
	for rank, b := range bindings {
		p, _, err := boundSelection(ctx, tx, b.TrackerSourceID, b.ChannelName)
		if errors.Is(err, sql.ErrNoRows) || err == nil && p == nil {
			return errNoManualTarget
		}
		if err != nil {
			return err
		}
		binding := executorBinding{tracker: form.TrackerName, kind: kind, source: b.TrackerSourceID, channel: b.ChannelName}
		target, err := binding.selectedTarget(p)
		if err != nil {
			return err
		}
		selected := queueBindingTarget(target)
		selected["source_id"] = json.Number(strconv.FormatInt(b.TrackerSourceID, 10))
		if kind == "helm" {
			if str(selected["chart_version"]) == "" {
				return errNoManualTarget
			}
			v.Chart = selected
			return nil
		}
		if str(target["digest"]) == "" {
			return errNoManualTarget
		}
		var raw string
		if err := tx.QueryRowContext(ctx, `SELECT source_config FROM aggregate_tracker_sources WHERE id=?`, b.TrackerSourceID).Scan(&raw); err != nil {
			return err
		}
		cfg, err := materialJSON(&raw)
		if err != nil {
			return err
		}
		coordinate := deployplan.ServiceCoordinate{SourceImage: str(cfg["image"]), Registry: str(cfg["registry"]), Tag: str(target["deploy_alias"]), Digest: str(target["digest"]), Selection: form.ImageSelectionMode, Reference: form.ImageReferenceMode}
		channels, _ := cfg["release_channels"].([]any)
		if err := normalizeSourceChannels(channels); err != nil {
			return err
		}
		for _, raw := range channels {
			channel := raw.(fields)
			if channel["name"] == b.ChannelName {
				if len(coordinate.Proofs) != 0 {
					return deployplan.ErrEvidence
				}
				coordinate.Proofs = []deployplan.SSHProofSubject{{Rank: rank, Selected: selected, Channel: channel}}
			}
		}
		v.Bindings[b.Service] = coordinate
	}
	return nil
}
