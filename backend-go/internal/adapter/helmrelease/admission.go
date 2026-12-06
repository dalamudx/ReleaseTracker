package helmrelease

import (
	"context"
	"reflect"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/runtimeprobe"
)

// ReadAdmission captures an existing release and workload markers. Old coordinates alone cannot establish the installed chart digest.
func ReadAdmission(ctx context.Context, m runtimeconn.Material, ref map[string]any, key []byte, selected map[string]any, installed Artifact) (deployplan.Evidence, error) {
	var zero deployplan.Evidence
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	ns, _ := ref["namespace"].(string)
	name, _ := ref["release_name"].(string)
	chart, _ := ref["chart_name"].(string)
	r, e := Open(m, Target{ns, name, chart})
	if e != nil {
		return zero, e
	}
	s, e := r.Snapshot(ctx)
	if e != nil {
		return zero, e
	}
	k, e := runtimeprobe.NewKubernetes(m)
	if e != nil {
		return zero, e
	}
	defer k.Close()
	markers, e := k.HelmMarkers(ctx, ns, name)
	if e != nil {
		return zero, e
	}
	again, e := r.facts(ctx)
	if e != nil || !reflect.DeepEqual(s.Facts, again) {
		return zero, errChanged
	}
	return s.admissionEvidence(m, ref, key, selected, installed, markers)
}

func (s Snapshot) admissionEvidence(m runtimeconn.Material, ref map[string]any, key []byte, selected map[string]any, installed Artifact, markers []map[string]any) (deployplan.Evidence, error) {
	if s.Facts.Status != "deployed" || s.Facts.RecordUID == "" || s.Facts.Revision < 1 {
		return deployplan.Evidence{}, errIdentity
	}
	var digest *string
	if installed.Digest != "" && s.At(installed.Version, installed.Digest, installed) {
		digest = &installed.Digest
	}
	snapshot := map[string]any{"mode": "helm_release", "runtime_type": "kubernetes", "namespace": s.Target.Namespace, "release_name": s.Target.Name, "chart_name": s.Facts.Chart, "chart_version": s.Facts.Version, "revision": s.Facts.Revision,
		"helm_configuration": map[string]any{"schema": 1, "values": s.Values, "manifest": s.Manifest}}
	ev, e := deployplan.HelmAdmissionEvidence(m, ref, snapshot, selected, digest, markers, key)
	if e != nil {
		return deployplan.Evidence{}, e
	}
	// Reinstalling identical declarations must invalidate the old review, even without a usable receipt.
	ev.Configuration["helm_revision_uid"] = s.Facts.RecordUID
	return ev, nil
}
