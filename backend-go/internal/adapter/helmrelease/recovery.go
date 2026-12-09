package helmrelease

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/readiness"
)

func parseHelmSnapshot(ref, snap recovery.Object) (Target, Snapshot, error) {
	if ref == nil || snap == nil || ref["mode"] != "helm_release" || snap["mode"] != "helm_release" {
		return Target{}, Snapshot{}, recovery.ErrReview
	}
	ns, _ := ref["namespace"].(string)
	name, _ := ref["release_name"].(string)
	chart, _ := ref["chart_name"].(string)
	if ns == "" || name == "" || chart == "" {
		return Target{}, Snapshot{}, recovery.ErrReview
	}
	if sNS, _ := snap["namespace"].(string); sNS != ns {
		return Target{}, Snapshot{}, recovery.ErrReview
	}
	if sName, _ := snap["release_name"].(string); sName != name {
		return Target{}, Snapshot{}, recovery.ErrReview
	}
	if sChart, _ := snap["chart_name"].(string); sChart != "" && sChart != chart {
		return Target{}, Snapshot{}, recovery.ErrReview
	}
	var rev int
	switch v := snap["revision"].(type) {
	case json.Number:
		n, err := v.Int64()
		if err == nil {
			rev = int(n)
		}
	case float64:
		rev = int(v)
	case int:
		rev = v
	}
	ver, _ := snap["chart_version"].(string)
	uid, _ := snap["helm_revision_uid"].(string)
	if uid == "" {
		uid, _ = snap["revision_uid"].(string)
	}
	cfg, _ := snap["helm_configuration"].(recovery.Object)
	values, _ := cfg["values"].(recovery.Object)
	manifest, _ := cfg["manifest"].(string)
	if rev <= 0 || ver == "" || manifest == "" {
		return Target{}, Snapshot{}, recovery.ErrReview
	}
	if values == nil {
		values = recovery.Object{}
	}
	target := Target{Namespace: ns, Name: name, Chart: chart}
	return target, Snapshot{
		Target:   target,
		Facts:    facts{Status: "deployed", Revision: rev, Chart: chart, Version: ver, RecordUID: uid},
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
	ref        recovery.Object
	before     Snapshot
	saved      Snapshot
	comparison recovery.Comparison
	attempted  bool
}

// ReadRecovery builds a live diff and review fingerprint for a Helm release snapshot rollback.
func ReadRecovery(ctx context.Context, m runtimeconn.Material, ref, snap recovery.Object) (recovery.Comparison, error) {
	op, err := PrepareRecovery(ctx, m, ref, snap)
	if err != nil {
		return recovery.Comparison{}, err
	}
	defer op.Close()
	return op.Comparison(), nil
}

// PrepareRecovery opens a Helm release and prepares an immutable rollback against the saved revision.
func PrepareRecovery(ctx context.Context, m runtimeconn.Material, ref, snap recovery.Object) (recovery.Prepared, error) {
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
	comp := recovery.NewHelmComparison(ref, before.Facts.RecordUID, helmComparisonObject(before), helmComparisonObject(saved))
	return &helmRecovery{r: r, ref: ref, before: before, saved: saved, comparison: comp}, nil
}

func (h *helmRecovery) Comparison() recovery.Comparison { return h.comparison }
func (h *helmRecovery) Close() error                    { return nil }

func (h *helmRecovery) Baseline() recovery.Object {
	return recovery.Object{
		"mode":              "helm_release",
		"runtime_type":      "kubernetes",
		"namespace":         h.before.Target.Namespace,
		"release_name":      h.before.Target.Name,
		"chart_name":        h.before.Facts.Chart,
		"chart_version":     h.before.Facts.Version,
		"revision":          h.before.Facts.Revision,
		"helm_revision_uid": h.before.Facts.RecordUID,
		"helm_configuration": recovery.Object{
			"schema":   1,
			"values":   h.before.Values,
			"manifest": h.before.Manifest,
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
	_, err := h.r.Rollback(ctx, h.before, h.saved, func(ctx context.Context, _ Snapshot) error {
		return permit(ctx)
	})
	return err
}

func (h *helmRecovery) Verify(ctx context.Context, _ recovery.Object) (bool, error) {
	live, err := h.r.Snapshot(ctx)
	if err != nil {
		return false, err
	}
	return live.Facts.Status == "deployed" &&
		live.Facts.Revision == h.before.Facts.Revision+1 &&
		live.Facts.Version == h.saved.Facts.Version &&
		live.Manifest == h.saved.Manifest &&
		reflect.DeepEqual(live.Values, h.saved.Values), nil
}

// DeploymentReadiness verifies that a submitted Helm release upgrade has converged to the recorded revision.
func DeploymentReadiness(ctx context.Context, m runtimeconn.Material, cfg, v readiness.Object) (readiness.Object, error) {
	ref, _ := cfg["target_ref"].(map[string]any)
	ns, _ := ref["namespace"].(string)
	name, _ := ref["release_name"].(string)
	chart, _ := ref["chart_name"].(string)
	r, err := Open(m, Target{Namespace: ns, Name: name, Chart: chart})
	if err != nil {
		return nil, err
	}
	target, _ := v["target"].(map[string]any)
	if target["kind"] != "helm_release" {
		return readiness.Object{"outcome": "unknown", "message": "Submitted helm target unavailable", "services": []any{}}, nil
	}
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
	if wantRev <= 0 || wantVer == "" {
		return readiness.Object{"outcome": "unknown", "message": "Submitted helm revision evidence unavailable", "services": []any{}}, nil
	}
	live, err := r.Snapshot(ctx)
	if err != nil {
		return readiness.Object{"outcome": "unknown", "message": err.Error(), "services": []any{}}, nil
	}
	if live.Facts.Revision > wantRev {
		return readiness.Object{"outcome": "superseded", "message": "Intervening helm release revision detected", "services": []any{}}, nil
	}
	if live.Facts.Revision < wantRev || strings.HasPrefix(live.Facts.Status, "pending") {
		return readiness.Object{"outcome": "waiting", "message": "Waiting for helm release revision convergence", "services": []any{}}, nil
	}
	if live.Facts.Status != "deployed" {
		return readiness.Object{"outcome": "failed", "message": "Helm release status is " + live.Facts.Status, "services": []any{}}, nil
	}
	if live.Facts.Version != wantVer || (wantUID != "" && live.Facts.RecordUID != wantUID) {
		return readiness.Object{"outcome": "superseded", "message": "Helm release version or UID drifted", "services": []any{}}, nil
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return nil, ctx.Err()
	}
	return readiness.Object{"outcome": "succeeded", "message": "Helm release deployed and verified", "services": []any{}}, nil
}
