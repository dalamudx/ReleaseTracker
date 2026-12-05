package deployplan

import (
	"context"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

type HelmTakeoverRead func(context.Context, runtimeconn.Material, Object) (HelmTakeoverLive, error)

// HelmTakeoverLive is trusted, freshly read material, not HTTP input. Never expose raw values, manifests, credentials or their unkeyed hashes in the preview.
type HelmTakeoverLive struct {
	Namespace, Release, Chart, Version, RecordUID, Status, Manifest string
	Revision                                                        int
	Values                                                          Object
}
type HelmTakeoverPreview struct {
	Task        int64  `json:"task_id"`
	Plan        int64  `json:"plan_id"`
	Namespace   string `json:"namespace"`
	Release     string `json:"release"`
	Chart       string `json:"chart"`
	Version     string `json:"chart_version"`
	Digest      string `json:"chart_digest"`
	Revision    int    `json:"revision"`
	Fingerprint string `json:"review_fingerprint"`
	Action      string `json:"action"`
}

const HelmReapplyAction = "reapply_selected_archive"
