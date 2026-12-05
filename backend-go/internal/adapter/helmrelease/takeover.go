package helmrelease

import (
	"context"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)
import "github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"

func (s Snapshot) legacyMatch(target, installed Artifact) bool {
	return installed.RecordUID == "" && installed.Digest != "" && s.Facts.Status == "deployed" && s.Facts.RecordUID != "" && s.Facts.Version == target.Version && installed.Version == target.Version && installed.Revision == s.Facts.Revision && installed.Digest == target.Digest
}
func (s Snapshot) TakeoverLive() deployplan.HelmTakeoverLive {
	return deployplan.HelmTakeoverLive{Namespace: s.Target.Namespace, Release: s.Target.Name, Chart: s.Facts.Chart, Version: s.Facts.Version, RecordUID: s.Facts.RecordUID, Revision: s.Facts.Revision, Status: s.Facts.Status, Values: s.Values, Manifest: s.Manifest}
}
func ReadTakeover(ctx context.Context, m runtimeconn.Material, ref deployplan.Object) (deployplan.HelmTakeoverLive, error) {
	ns, _ := ref["namespace"].(string)
	name, _ := ref["release_name"].(string)
	chart, _ := ref["chart_name"].(string)
	r, e := Open(m, Target{ns, name, chart})
	if e != nil {
		return deployplan.HelmTakeoverLive{}, e
	}
	s, e := r.Snapshot(ctx)
	if e != nil {
		return deployplan.HelmTakeoverLive{}, e
	}
	return s.TakeoverLive(), nil
}
