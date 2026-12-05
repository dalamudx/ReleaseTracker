package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"strconv"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/legacyjson"
)

func admissionHash(v any) (string, error) {
	raw, e := legacyjson.Compact(v)
	if e != nil {
		return "", e
	}
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:]), nil
}
func admissionFingerprint(fingerprint string, review fields) (string, error) {
	return admissionHash([]any{fingerprint, review})
}
func helmConfiguredTarget(target fields) fields {
	out := fields{}
	for k, v := range target {
		if k == "chart_version" || k == "chart_digest" || k == "chart_revision" || k == "app_version" || k == "container_id" && target["container_name"] != nil && target["container_name"] != "" {
			continue
		}
		out[k] = v
	}
	return out
}
func helmReviewedIdentity(runtime string, target fields) (string, error) {
	hash, e := admissionHash(fields{"mode": "helm_release", "target": target})
	if e != nil {
		return "", e
	}
	return admissionHash([]any{runtime, hash})
}
func previousHelmTarget(target fields) fields {
	out := fields{}
	for k, v := range target {
		if k != "chart_version" && k != "chart_digest" && k != "chart_revision" {
			out[k] = v
		}
	}
	return out
}
func helmAdmissionIdentity(ctx context.Context, tx *sql.Tx, target *admissionTarget, old *deployplan.Plan, ev deployplan.Evidence, installation, identity string) (fields, error) {
	if target == nil {
		return nil, nil
	}
	var baseline any
	if target.Baseline != nil {
		baseline = *target.Baseline
	}
	var last any
	if target.LastTask != nil {
		last = json.Number(strconv.FormatInt(*target.LastTask, 10))
	}
	if target.Identity == identity {
		if old != nil && old.State == "approved" && old.IdentityKey == identity {
			h, ok := old.Summary["helm_identity_review"].(fields)
			if ok && len(h) > 0 && h["task_id"] == last && h["baseline"] == baseline {
				return h, nil
			}
		}
		return nil, nil
	}
	current, ok := ev.Configuration["target"].(fields)
	if !ok || current["mode"] != "helm_release" || !reflect.DeepEqual(helmConfiguredTarget(current), current) || ev.OwnershipReason(installation, target.ID) != "" {
		return nil, nil
	}
	if target.LastTask != nil && *target.LastTask != 0 {
		var executorRaw, resultRaw, state, payload string
		var code *string
		e := tx.QueryRowContext(ctx, `SELECT o.executor_config,t.result,t.state,t.error_code,t.payload FROM deployment_observations o JOIN tasks t ON t.id=o.task_id JOIN deployment_plans p ON p.task_id=t.id WHERE t.id=? AND o.executor_id=? AND p.executor_id=? AND p.target_id=? AND p.identity_key=? AND p.state='applied' AND p.approved_at IS NOT NULL AND t.kind='deploy' AND t.id=(SELECT max(id) FROM tasks WHERE kind='deploy' AND json_extract(payload,'$.executor_id')=? AND json_extract(result,'$.mutation_started')=1) ORDER BY p.id DESC LIMIT 1`, *target.LastTask, target.Executor, target.Executor, target.ID, target.Identity, target.Executor).Scan(&executorRaw, &resultRaw, &state, &code, &payload)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return nil, e
		}
		if e == nil {
			config, e := materialJSON(&executorRaw)
			if e != nil {
				return nil, e
			}
			result, e := materialJSON(&resultRaw)
			if e != nil {
				return nil, e
			}
			ref, ok := config["target_ref"].(fields)
			if ok && reflect.DeepEqual(helmConfiguredTarget(ref), current) && result["mutation_started"] == true && result["mutation_complete"] == true && (state == "succeeded" || state == "failed" && code != nil && *code == "operator_reconciled") {
				original, e := helmReviewedIdentity(ev.Runtime, ref)
				if e != nil {
					return nil, e
				}
				previous, e := helmReviewedIdentity(ev.Runtime, previousHelmTarget(ref))
				if e != nil {
					return nil, e
				}
				p, e := materialJSON(&payload)
				if e != nil {
					return nil, e
				}
				versions := map[string]bool{}
				ts, _ := p["targets"].([]any)
				for _, raw := range ts {
					t, _ := raw.(fields)
					v, _ := t["chart_version"].(string)
					versions[v] = true
				}
				version, _ := ev.Configuration["current_chart_version"].(string)
				if (target.Identity == original || target.Identity == previous) && sameDeploymentMarkers(ev, *target.LastTask) && len(versions) == 1 && !versions[""] && version != "" {
					review := fields{"previous_identity_key": target.Identity, "task_id": last, "baseline": baseline}
					if !versions[version] {
						for v := range versions {
							review["external_chart_version"] = fields{"approved": v, "current": version}
						}
					}
					return review, nil
				}
			}
		}
	}
	return reconciledHelmAdmission(ctx, tx, *target, ev, current, baseline, last)
}

func reconciledHelmAdmission(ctx context.Context, tx *sql.Tx, target admissionTarget, ev deployplan.Evidence, current fields, baseline, last any) (fields, error) {
	if v, ok := ev.Configuration["current_chart_version"].(string); !ok || v == "" {
		return nil, nil
	}
	var id int64
	var resultRaw, summary string
	e := tx.QueryRowContext(ctx, `SELECT t.id,t.result,p.summary FROM tasks t JOIN deployment_plans p ON p.task_id=t.id WHERE t.id=(SELECT max(id) FROM tasks WHERE kind='deploy' AND json_extract(payload,'$.executor_id')=? AND json_extract(result,'$.mutation_started')=1) AND t.state='failed' AND t.error_code='operator_reconciled' AND p.executor_id=? AND p.target_id=? AND p.identity_key=? AND p.state='approved' AND p.approved_at IS NOT NULL AND p.approved_by IS NOT NULL AND p.approved_by!='managed_baseline' ORDER BY p.id DESC LIMIT 1`, target.Executor, target.Executor, target.ID, target.Identity).Scan(&id, &resultRaw, &summary)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	result, e := materialJSON(&resultRaw)
	if e != nil {
		return nil, e
	}
	s, e := materialJSON(&summary)
	if e != nil {
		return nil, e
	}
	resolution, _ := result["manual_resolution"].(fields)
	h, ok := s["helm_identity_review"].(fields)
	if !ok || len(h) == 0 || resolution["actor"] == nil || resolution["actor"] == "" || resolution["at"] == nil || resolution["at"] == json.Number("0") || h["task_id"] != last || h["baseline"] != baseline {
		return nil, nil
	}
	origin := h["origin_identity_key"]
	if origin == nil {
		origin = h["previous_identity_key"]
	}
	var raw string
	e = tx.QueryRowContext(ctx, `SELECT o.executor_config FROM deployment_observations o JOIN deployment_plans p ON p.task_id=o.task_id WHERE o.task_id=? AND o.executor_id=? AND p.executor_id=? AND p.target_id=? AND p.identity_key=? AND p.state='applied' AND p.approved_at IS NOT NULL LIMIT 1`, target.LastTask, target.Executor, target.Executor, target.ID, origin).Scan(&raw)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	config, e := materialJSON(&raw)
	if e != nil {
		return nil, e
	}
	ref, ok := config["target_ref"].(fields)
	if !ok || !reflect.DeepEqual(helmConfiguredTarget(ref), current) {
		return nil, nil
	}
	original, e := helmReviewedIdentity(ev.Runtime, ref)
	if e != nil {
		return nil, e
	}
	previous, e := helmReviewedIdentity(ev.Runtime, previousHelmTarget(ref))
	if e != nil {
		return nil, e
	}
	currentIdentity, e := helmReviewedIdentity(ev.Runtime, current)
	if e != nil {
		return nil, e
	}
	if (origin != original && origin != previous) || (target.Identity != previous && target.Identity != currentIdentity) || !(target.LastTask != nil && sameDeploymentMarkers(ev, *target.LastTask) || sameDeploymentMarkers(ev, id)) {
		return nil, nil
	}
	return fields{"previous_identity_key": target.Identity, "task_id": last, "baseline": baseline, "last_write_task_id": id, "reconciled_task_id": id, "origin_identity_key": origin}, nil
}
