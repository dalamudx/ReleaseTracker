package recovery

import (
	"context"
	"encoding/json"
	"maps"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
)

func ScopedSnapshot(snap Object, scope string) (Object, error) {
	if scope == "" {
		return snap, nil
	}
	if snap["mode"] != "kubernetes_workload" || scope != "container_images" && scope != "workload_spec" || scope == "workload_spec" && snap["recovery_scope"] != scope {
		return nil, ErrReview
	}
	out := maps.Clone(snap)
	out["requested_scope"] = scope
	return out, nil
}

func ScopedRead(read Read, scope string) Read {
	if read == nil {
		return nil
	}
	return func(ctx context.Context, m deployenv.Material, ref, snap Object) (Comparison, error) {
		selected := scope
		if selected == "" && ref["mode"] == "kubernetes_workload" && snap["recovery_scope"] == "workload_spec" {
			selected = "container_images"
		}
		in, err := ScopedSnapshot(snap, selected)
		if err != nil {
			return Comparison{}, err
		}
		return read(ctx, m, ref, in)
	}
}

func ValidateHelmSnapshot(ref, snap Object) string {
	if snap["deployment_environment_type"] != "kubernetes" || snap["mode"] != "helm_release" || ref["mode"] != snap["mode"] {
		return "Snapshot is not a Helm release."
	}
	for _, key := range []string{"namespace", "release_name", "chart_name"} {
		if value, _ := snap[key].(string); value == "" || value != ref[key] {
			return "Snapshot does not match the selected Helm release."
		}
	}
	uid, _ := snap["helm_revision_uid"].(string)
	version, _ := snap["chart_version"].(string)
	config, _ := snap["helm_configuration"].(Object)
	values, _ := config["values"].(Object)
	manifest, _ := config["manifest"].(string)
	rev := HelmRevision(snap)
	if rev <= 0 || uid == "" || version == "" || manifest == "" || values == nil {
		return "Snapshot lacks the Helm revision identity or configuration."
	}
	return ""
}

func HelmRevision(snap Object) int {
	rev, _ := snap["revision"].(int)
	if n, ok := snap["revision"].(json.Number); ok {
		i, err := n.Int64()
		if err == nil {
			return int(i)
		}
	}
	return rev
}
