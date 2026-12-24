package runtimeprobe

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend/usecase/readiness"
)

// A revision-only receipt must match its original deployment marker and manifest instead of a controller UID.
// A restart may advance the generation without changing either identity or image.
func (k *Kubernetes) HelmWorkloadReadiness(ctx context.Context, ns, release string, workloads readiness.Object, marker string) (readiness.Object, error) {
	const missing = "Helm workload evidence incomplete"
	const changed = "Helm workload identity or image changed"
	if len(workloads) == 0 {
		return result("unsupported", missing), nil
	}
	services := make([]any, 0, len(workloads))
	stability := sha256.New()
	var incomplete readiness.Object
	for _, key := range slices.Sorted(maps.Keys(workloads)) {
		kind, name, _ := strings.Cut(key, "/")
		drift := func() readiness.Object {
			sample := result("superseded", changed)
			sample["services"] = []any{readiness.Object{"service": key, "method": "kubernetes_rollout", "status": "superseded", "message": changed}}
			return sample
		}
		ref := WorkloadRef{Namespace: ns, Kind: kind, Name: name}
		path, err := k.workloadPath(ref)
		row := obj(workloads[key])
		meta := obj(row["metadata"])
		uid, _ := meta["uid"].(string)
		n, _ := meta["generation"].(json.Number)
		gen, genErr := n.Int64()
		containers, _ := row["containers"].([]any)
		if err != nil || row["kind"] != kind || marker == "" && (uid == "" || genErr != nil || gen <= 0) || len(containers) == 0 {
			return result("unsupported", missing), nil
		}
		images := map[string]string{}
		digests := map[string]any{}
		for _, raw := range containers {
			c := obj(raw)
			service, _ := c["name"].(string)
			image, _ := c["image"].(string)
			if service == "" || image == "" || images[service] != "" {
				return result("unsupported", missing), nil
			}
			images[service] = image
			if _, digest, pinned := strings.Cut(image, "@"); pinned {
				if !pinnedDigest.MatchString(digest) {
					return result("unsupported", missing), nil
				}
				digests[service] = digest
			}
		}
		var doc workloadDocument
		if err = k.getJSON(ctx, path, &doc); err == ErrMissing {
			return drift(), nil
		} else if err != nil {
			return nil, err
		}
		w, err := doc.project(ref)
		if err != nil {
			return nil, err
		}
		m := doc.Metadata
		identityChanged := w.UID != uid || w.Generation < gen
		if marker != "" {
			identityChanged = m.Annotations["releasetracker.io/deployment-id"] != marker
		}
		if identityChanged || m.Labels["app.kubernetes.io/managed-by"] != "Helm" || m.Annotations["meta.helm.sh/release-name"] != release || m.Annotations["meta.helm.sh/release-namespace"] != ns || len(w.Containers) != len(images) {
			return drift(), nil
		}
		for _, c := range w.Containers {
			if images[c.Name] != c.Image {
				return drift(), nil
			}
		}
		// An unchanged chart component can have Pods older than the release.
		sample, err := k.rolloutReadiness(ctx, doc, images, nil, readiness.Object{"target_digests": digests}, 0, nil, false)
		if err != nil {
			return nil, err
		}
		service := workloadProgress(doc, sample)
		services = append(services, service)
		if sample["outcome"] != "healthy" {
			if incomplete == nil || incomplete["outcome"] == "pending" || incomplete["outcome"] == "unknown" && sample["outcome"] != "pending" {
				incomplete = sample
			}
			continue
		}
		// Workload order is fixed and each Pod set contributes one fixed-length digest.
		digest, _ := sample["pod_stability"].(string)
		stability.Write([]byte(digest))
	}
	if incomplete != nil {
		incomplete["services"] = services
		return incomplete, nil
	}
	return readiness.Object{"outcome": "healthy", "message": "Helm release deployed and verified", "services": services, "pod_stability": hex.EncodeToString(stability.Sum(nil))}, nil
}
