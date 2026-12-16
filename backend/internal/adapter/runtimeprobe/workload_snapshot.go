package runtimeprobe

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend/domain/legacyjson"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

func artifactBinding(ref WorkloadRef, live recoveryObject) (string, error) {
	meta := obj(live["metadata"])
	s, e := legacyjson.Compact(recoveryObject{"namespace": ref.Namespace, "kind": ref.Kind, "name": ref.Name, "uid": meta["uid"], "generation": meta["generation"], "resource_version": meta["resourceVersion"], "spec": live["spec"]})
	if e != nil {
		return "", ErrArtifactEvidence
	}
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:]), nil
}
func artifactWorkload(ref WorkloadRef, live recoveryObject) (workloadDocument, error) {
	var doc workloadDocument
	b, e := json.Marshal(live)
	if e != nil || json.Unmarshal(b, &doc) != nil {
		return doc, ErrArtifactEvidence
	}
	if _, e := doc.project(ref); e != nil {
		return doc, e
	}
	return doc, nil
}

// WorkloadAdmissionSnapshot is a bounded read-only capture. Tagged images require converged, owned Pods; it never pulls a tag or submits a workload change.
func (k *Kubernetes) WorkloadAdmissionSnapshot(ctx context.Context, ref WorkloadRef) (recoveryObject, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	path, e := k.workloadPath(ref)
	if e != nil {
		return nil, e
	}
	live, e := k.artifactObject(ctx, path)
	if e != nil {
		return nil, e
	}
	doc, e := artifactWorkload(ref, live)
	if e != nil {
		return nil, e
	}
	spec := artifactSpec(obj(live["spec"]))
	live["spec"] = spec
	expected, e := workloadArtifactGroups(spec)
	if e != nil {
		return nil, e
	}
	images := recoveryObject{}
	pinned := true
	for group, entries := range expected {
		for service, image := range entries {
			pinned = pinned && pinnedRecoveryImage(image)
			if group == "containers" {
				images[service] = image
			}
		}
	}
	meta := obj(live["metadata"])
	snapshot := recoveryObject{"mode": "kubernetes_workload", "deployment_environment_type": "kubernetes", "kind": ref.Kind, "namespace": ref.Namespace, "name": ref.Name, "recovery_scope": "workload_spec", "containers": images,
		"workload": recoveryObject{"kind": ref.Kind, "metadata": meta, "api_spec": spec, "spec": spec, "status": live["status"], "annotations": meta["annotations"]}}
	if pinned {
		snapshot["artifact_evidence"] = recoveryObject{"status": "not_required"}
		return snapshot, nil
	}
	n, state, _ := doc.rolloutLimit(doc.Metadata.Generation, 128)
	if state != "healthy" || !recoverableStrategy(ref.Kind, spec) {
		return nil, ErrArtifactEvidence
	}
	selectSpec := obj(spec["selector"])
	labels := obj(selectSpec["matchLabels"])
	expressions, ok := selectSpec["matchExpressions"].([]any)
	if len(labels) == 0 || len(expressions) != 0 || selectSpec["matchExpressions"] != nil && !ok {
		return nil, ErrArtifactEvidence
	}
	parts := []string{}
	for key, value := range labels {
		v, ok := value.(string)
		if !ok {
			return nil, ErrArtifactEvidence
		}
		parts = append(parts, key+"="+v)
	}
	slices.Sort(parts)
	query := "?" + url.Values{"limit": {"128"}, "labelSelector": {strings.Join(parts, ",")}}.Encode()
	owner, e := k.artifactController(ctx, ref, live, expected, query)
	if e != nil {
		return nil, e
	}
	listed, e := k.artifactObject(ctx, "/api/v1/namespaces/"+ref.Namespace+"/pods"+query)
	if e != nil {
		return nil, e
	}
	rows, e := completeArtifactList(listed)
	if e != nil {
		return nil, e
	}
	proofs := []any{}
	seen, names, nodes := map[string]bool{}, map[string]bool{}, map[string]bool{}
	var resolved workloadImageGroups
	for _, raw := range rows {
		pod := obj(raw)
		uid, kind := artifactOwner(pod)
		if uid == "" || !owner.owned[uid] {
			continue
		}
		m := obj(pod["metadata"])
		if uid != owner.uid || kind != owner.kind || obj(m["labels"])[owner.label] != owner.revision {
			return nil, ErrArtifactEvidence
		}
		sample, e := podArtifactImages(ref.Namespace, pod, expected)
		if e != nil || resolved != nil && !reflect.DeepEqual(sample, resolved) {
			return nil, ErrArtifactEvidence
		}
		resolved = sample
		podUID, name, node := text(m["uid"]), text(m["name"]), text(obj(pod["spec"])["nodeName"])
		if seen[podUID] || name == "" {
			return nil, ErrArtifactEvidence
		}
		if ref.Kind == "DaemonSet" && (node == "" || nodes[node]) {
			return nil, ErrArtifactEvidence
		}
		seen[podUID], names[name], nodes[node] = true, true, true
		proofs = append(proofs, recoveryObject{"uid": podUID, "name": name, "resource_version": m["resourceVersion"], "revision": owner.revision})
	}
	if len(proofs) != n {
		return nil, ErrArtifactEvidence
	}
	if ref.Kind == "StatefulSet" {
		start := int64(0)
		if raw, exists := obj(spec["ordinals"])["start"]; exists {
			number, ok := raw.(json.Number)
			var err error
			start, err = number.Int64()
			if !ok || err != nil || start < 0 || start > 2147483647 {
				return nil, ErrArtifactEvidence
			}
		}
		for i := range n {
			if !names[ref.Name+"-"+strconv.FormatInt(start+int64(i), 10)] {
				return nil, ErrArtifactEvidence
			}
		}
	}
	binding, e := artifactBinding(ref, live)
	if e != nil {
		return nil, e
	}
	latest, e := k.artifactObject(ctx, path)
	if e != nil {
		return nil, e
	}
	latest["spec"] = artifactSpec(obj(latest["spec"]))
	latestBinding, e := artifactBinding(ref, latest)
	if e != nil || binding != latestBinding {
		return nil, ErrArtifactEvidence
	}
	next, e := artifactWorkload(ref, latest)
	if e != nil {
		return nil, e
	}
	if _, state, _ := next.rolloutLimit(next.Metadata.Generation, 128); state != "healthy" {
		return nil, ErrArtifactEvidence
	}
	artifactImages := recoveryObject{}
	for group, entries := range resolved {
		values := recoveryObject{}
		for name, image := range entries {
			values[name] = image
		}
		artifactImages[group] = values
	}
	snapshot["artifact_evidence"] = recoveryObject{"status": "verified", "schema": json.Number("1"), "binding": binding, "images": artifactImages, "pods": proofs, "pod_list_resource_version": obj(listed["metadata"])["resourceVersion"]}
	return snapshot, nil
}
