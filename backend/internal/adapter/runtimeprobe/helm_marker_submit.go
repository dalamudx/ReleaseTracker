package runtimeprobe

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
)

// HelmWorkloadTargets keeps only controller names and images, never private Pod templates.
func HelmWorkloadTargets(ns, manifest string) (map[string]any, error) {
	declared, err := deployplan.HelmDeclarations(manifest)
	if err != nil {
		return nil, err
	}
	targets := map[string]any{}
	for _, raw := range declared {
		doc := obj(raw)
		kind := text(doc["kind"])
		if doc["apiVersion"] != "apps/v1" || kind != "Deployment" && kind != "StatefulSet" && kind != "DaemonSet" {
			continue
		}
		meta := obj(doc["metadata"])
		if namespace := text(meta["namespace"]); namespace != "" && namespace != ns {
			return nil, ErrNamespace
		}
		key := kind + "/" + text(meta["name"])
		template := obj(obj(doc["spec"])["template"])
		containers, _ := obj(template["spec"])["containers"].([]any)
		if len(containers) == 0 || targets[key] != nil {
			return nil, ErrWorkload
		}
		images := make([]any, 0, len(containers))
		for _, raw := range containers {
			c := obj(raw)
			if text(c["name"]) == "" || text(c["image"]) == "" {
				return nil, ErrWorkload
			}
			images = append(images, map[string]any{"name": c["name"], "image": c["image"]})
		}
		targets[key] = map[string]any{"kind": kind, "containers": images}
	}
	return targets, nil
}

func (k *Kubernetes) MarkHelmWorkloads(ctx context.Context, ns, release string, revision int, uid, manifest string, owner map[string]string) (map[string]any, error) {
	if uid == "" || len(owner) != 4 || owner["releasetracker.io/managed-by"] == "" || owner["releasetracker.io/target-id"] == "" || owner["releasetracker.io/schema"] != "1" || owner["releasetracker.io/deployment-id"] == "" {
		return nil, ErrWorkload
	}
	declared, err := HelmWorkloadTargets(ns, manifest)
	if err != nil {
		return nil, err
	}
	type member struct {
		path     string
		Metadata struct {
			Name, Namespace, UID, ResourceVersion string
			Generation                            json.Number
			Labels, Annotations                   map[string]string
		}
	}
	var members []member
	const media = "application/json;as=PartialObjectMetadata;g=meta.k8s.io;v=v1"
	for key, raw := range declared {
		doc := obj(raw)
		kind := text(doc["kind"])
		name := key[len(kind)+1:]
		path, err := k.workloadPath(WorkloadRef{Namespace: ns, Kind: kind, Name: name})
		if err != nil {
			return nil, err
		}
		var item member
		item.path = path
		if err := k.getAs(ctx, path, media, &item); err != nil {
			return nil, err
		}
		m := item.Metadata
		if m.Name != name || m.Namespace != ns || m.UID == "" || m.ResourceVersion == "" || m.Annotations["meta.helm.sh/release-name"] != release || m.Annotations["meta.helm.sh/release-namespace"] != ns {
			return nil, ErrWorkloadChanged
		}
		for key, value := range owner {
			if _, exists := m.Labels[key]; exists {
				return nil, ErrWorkloadChanged
			}
			if prior, exists := m.Annotations[key]; exists && key != "releasetracker.io/deployment-id" && prior != value {
				return nil, ErrWorkloadChanged
			}
		}
		if generation, err := m.Generation.Int64(); err != nil || generation <= 0 {
			return nil, ErrWorkload
		}
		doc["metadata"] = map[string]any{"uid": m.UID, "generation": m.Generation}
		members = append(members, item)
	}
	if len(members) == 0 {
		return nil, ErrWorkload
	}
	for _, item := range members {
		if current, err := k.helmRecordUID(ctx, ns, release, revision, true); err != nil || current != uid {
			return nil, ErrWorkloadChanged
		}
		m := item.Metadata
		body, err := json.Marshal(map[string]any{"metadata": map[string]any{"uid": m.UID, "resourceVersion": m.ResourceVersion, "annotations": owner}})
		if err != nil {
			return nil, err
		}
		if err = k.patchHelmMarkers(ctx, item.path, body, media, m.UID, owner); err != nil {
			return nil, err
		}
	}
	return declared, nil
}

func (k *Kubernetes) patchHelmMarkers(ctx context.Context, path string, body []byte, media, uid string, owner map[string]string) error {
	if k.mounted != nil {
		client, err := k.mounted()
		if err != nil {
			return err
		}
		defer client.Close()
		k = client
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, k.base+path, bytes.NewReader(body))
	if err != nil {
		return ErrWorkload
	}
	req.Header.Set("Content-Type", "application/merge-patch+json")
	req.Header.Set("Accept", media)
	res, err := k.client.Do(req)
	if err != nil {
		return ErrSubmissionUnknown
	}
	defer res.Body.Close()
	var ack struct {
		Metadata struct {
			UID         string
			Annotations map[string]string
		}
	}
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&ack) != nil || ack.Metadata.UID != uid {
		return ErrSubmissionUnknown
	}
	for key, value := range owner {
		if ack.Metadata.Annotations[key] != value {
			return ErrSubmissionUnknown
		}
	}
	return nil
}
