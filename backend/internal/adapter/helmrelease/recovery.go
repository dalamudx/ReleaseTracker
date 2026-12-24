package helmrelease

import (
	"context"
	"encoding/json"
	"reflect"
	"strconv"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/runtimeprobe"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/readiness"
)

func parseHelmSnapshot(ref, snap recovery.Object) (Target, Snapshot, error) {
	if recovery.ValidateHelmSnapshot(ref, snap) != "" {
		return Target{}, Snapshot{}, recovery.ErrReview
	}
	ns, _ := ref["namespace"].(string)
	name, _ := ref["release_name"].(string)
	chart, _ := ref["chart_name"].(string)
	ver, _ := snap["chart_version"].(string)
	uid, _ := snap["helm_revision_uid"].(string)
	cfg, _ := snap["helm_configuration"].(recovery.Object)
	values, _ := cfg["values"].(recovery.Object)
	manifest, _ := cfg["manifest"].(string)
	target := Target{Namespace: ns, Name: name, Chart: chart}
	return target, Snapshot{
		Target:   target,
		Facts:    facts{Status: "deployed", Revision: recovery.HelmRevision(snap), Chart: chart, Version: ver, RecordUID: uid},
		Values:   values,
		Manifest: manifest,
	}, nil
}

func helmComparisonObject(s Snapshot) recovery.Object {
	return recovery.Object{
		"chart_version": s.Facts.Version,
		"revision":      json.Number(strconv.Itoa(s.Facts.Revision)),
		"values":        s.Values,
		"manifest":      s.Manifest,
	}
}

type helmRecovery struct {
	r          *Release
	restored   facts
	before     Snapshot
	saved      Snapshot
	comparison recovery.Comparison
	attempted  bool
}

// ReadRecovery builds a live diff and review fingerprint for a Helm release snapshot rollback.
func ReadRecovery(ctx context.Context, m deployenv.Material, ref, snap recovery.Object) (recovery.Comparison, error) {
	op, err := PrepareRecovery(ctx, m, ref, snap)
	if err != nil {
		return recovery.Comparison{}, err
	}
	defer op.Close()
	return op.Comparison(), nil
}

// PrepareRecovery opens a Helm release and prepares an immutable rollback against the saved revision.
func PrepareRecovery(ctx context.Context, m deployenv.Material, ref, snap recovery.Object) (recovery.Prepared, error) {
	target, saved, err := parseHelmSnapshot(ref, snap)
	if err != nil {
		return nil, err
	}
	r, err := Open(m, target)
	if err != nil {
		return nil, err
	}
	before, err := r.Snapshot(ctx)
	if err != nil || before.Facts.Status != "deployed" || before.Facts.RecordUID == "" {
		return nil, recovery.ErrReview
	}
	if err = r.verifyRevision(ctx, before, saved); err != nil {
		return nil, recovery.ErrHelmRevision
	}
	comp := recovery.NewHelmComparison(ref, before.Facts.RecordUID, helmComparisonObject(before), helmComparisonObject(saved))
	return &helmRecovery{r: r, before: before, saved: saved, comparison: comp}, nil
}

func (h *helmRecovery) Comparison() recovery.Comparison { return h.comparison }
func (h *helmRecovery) Close() error                    { return nil }

func (h *helmRecovery) Baseline() recovery.Object { return h.before.RecoverySnapshot() }

func (s Snapshot) RecoverySnapshot() recovery.Object {
	return recovery.Object{
		"mode":                        "helm_release",
		"deployment_environment_type": "kubernetes",
		"namespace":                   s.Target.Namespace,
		"release_name":                s.Target.Name,
		"chart_name":                  s.Facts.Chart,
		"chart_version":               s.Facts.Version,
		"app_version":                 s.Facts.AppVersion,
		"revision":                    s.Facts.Revision,
		"helm_revision_uid":           s.Facts.RecordUID,
		"helm_configuration": recovery.Object{
			"schema":   1,
			"values":   s.Values,
			"manifest": s.Manifest,
		},
	}
}

func (h *helmRecovery) Submit(ctx context.Context, permit func(context.Context) error) error {
	if permit == nil {
		return errIdentity
	}
	if h.attempted {
		return errUnknown
	}
	h.attempted = true
	out, err := h.r.Rollback(ctx, h.before, h.saved, func(ctx context.Context, _ Snapshot) error {
		return permit(ctx)
	})
	h.restored = out.Facts
	return err
}

func (h *helmRecovery) RestoredHelmRevision() (int, string) {
	return h.restored.Revision, h.restored.AppVersion
}

func (h *helmRecovery) Verify(ctx context.Context, _ recovery.Object) (bool, error) {
	live, err := h.r.Snapshot(ctx)
	if err != nil {
		return false, err
	}
	if h.restored.RecordUID == "" || live.Facts != h.restored || live.Manifest != h.saved.Manifest || !reflect.DeepEqual(live.Values, h.saved.Values) {
		return false, errChanged
	}
	return true, nil
}

// DeploymentReadiness verifies that a submitted Helm release upgrade has converged to the recorded revision.
func DeploymentReadiness(ctx context.Context, m deployenv.Material, cfg, v readiness.Object) (readiness.Object, error) {
	ref, _ := cfg["target_ref"].(map[string]any)
	ns, _ := ref["namespace"].(string)
	name, _ := ref["release_name"].(string)
	chart, _ := ref["chart_name"].(string)
	target, _ := v["target"].(map[string]any)
	rel, _ := target["release"].(map[string]any)
	var wantRev int
	switch n := rel["version"].(type) {
	case json.Number:
		i, _ := n.Int64()
		wantRev = int(i)
	case float64:
		wantRev = int(n)
	case int:
		wantRev = n
	}
	wantVer, _ := target["chart_version"].(string)
	wantUID, _ := target["revision_uid"].(string)
	// Only the repository can corroborate a pre-receipt deployment against the original run.
	workloads, _ := target["workloads"].(readiness.Object)
	version, _ := v["legacy_helm_chart_version"].(string)
	legacy := len(workloads) > 0 && version != "" && target["chart_version"] == nil && target["revision_uid"] == nil && target["chart_digest"] == nil
	modern := wantVer != "" && wantUID != ""
	if target["kind"] != "helm_release" || wantRev <= 0 || (!modern && !legacy) {
		return readiness.Object{"outcome": "unsupported", "message": "Helm deployment evidence incomplete", "services": []any{}}, nil
	}
	r, err := Open(m, Target{Namespace: ns, Name: name, Chart: chart})
	if err != nil {
		return nil, err
	}
	if legacy {
		wantVer = version
	}
	live, err := r.facts(ctx)
	if err != nil {
		return readiness.Object{"outcome": "unknown", "message": err.Error(), "services": []any{}}, nil
	}
	if legacy && (live.Revision != wantRev || live.Version != version) {
		return readiness.Object{"outcome": "superseded", "message": "Helm deployment target changed", "services": []any{}}, nil
	}
	if status := revisionReadiness(live, wantRev, wantVer, wantUID); status["outcome"] != "healthy" {
		return status, nil
	}
	var marker string
	if modern && target["workloads"] == nil {
		marker, _ = v["helm_deployment_id"].(string)
		manifest, err := r.command(ctx, "get", "manifest", name, "--revision", strconv.Itoa(wantRev))
		if err != nil {
			return nil, err
		}
		workloads, err = runtimeprobe.HelmWorkloadTargets(ns, string(manifest))
		if err != nil || marker == "" {
			return readiness.Object{"outcome": "unsupported", "message": "Helm workload evidence incomplete", "services": []any{}}, nil
		}
	}
	k, err := runtimeprobe.NewKubernetes(m)
	if err != nil {
		return nil, err
	}
	defer k.Close()
	result, err := k.HelmWorkloadReadiness(ctx, ns, name, workloads, marker)
	if err != nil || result["outcome"] != "healthy" {
		return result, err
	}
	// Fence a release change while reading the workloads, including a reused revision number.
	again, err := r.facts(ctx)
	if err != nil {
		return nil, err
	}
	if again != live {
		return readiness.Object{"outcome": "superseded", "message": "Helm deployment target changed", "services": []any{}}, nil
	}
	return result, nil
}

func revisionReadiness(live facts, wantRev int, wantVer, wantUID string) readiness.Object {
	outcome, message := "healthy", "Helm release deployed and verified"
	switch {
	case live.Revision > wantRev:
		outcome, message = "superseded", "Intervening helm release revision detected"
	case live.Revision < wantRev || strings.HasPrefix(live.Status, "pending"):
		outcome, message = "pending", "Waiting for helm release revision convergence"
	case live.Version != wantVer || (wantUID != "" && live.RecordUID != wantUID):
		outcome, message = "superseded", "Helm release version or UID drifted"
	case live.Status != "deployed":
		outcome, message = "unhealthy", "Helm release status is "+live.Status
	}
	return readiness.Object{"outcome": outcome, "message": message, "services": []any{}}
}
