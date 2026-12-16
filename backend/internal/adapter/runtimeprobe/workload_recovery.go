package runtimeprobe

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/domain/legacyjson"
	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

var ErrRecoverySnapshot = errors.New("workload_snapshot_not_recoverable")

var recoveryPin = regexp.MustCompile(`^[^@\s]+@sha256:[0-9a-f]{64}$`)

type recoveryObject = map[string]any

func obj(v any) recoveryObject { m, _ := v.(map[string]any); return m }
func text(v any) string        { s, _ := v.(string); return s }

// RecoveryReview is private patch material, not authorization. Never expose a full spec in a task response or diagnostic.
type RecoveryReview struct {
	media, body                  string
	before, expectedSpec, images recoveryObject
	ref                          WorkloadRef
	comparison                   recovery.Comparison
}

func (RecoveryReview) String() string                    { return "private Kubernetes recovery review" }
func (r RecoveryReview) GoString() string                { return r.String() }
func (r RecoveryReview) Comparison() recovery.Comparison { return r.comparison }
func (k *Kubernetes) ReviewWorkloadRecovery(ctx context.Context, ref WorkloadRef, snapshot recoveryObject) (RecoveryReview, error) {
	path, e := k.workloadPath(ref)
	if e != nil {
		return RecoveryReview{}, e
	}
	var raw json.RawMessage
	if e = k.getJSON(ctx, path, &raw); e != nil {
		return RecoveryReview{}, e
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var live recoveryObject
	if d.Decode(&live) != nil {
		return RecoveryReview{}, ErrWorkload
	}
	return reviewWorkloadRecovery(ref, live, snapshot)
}
func recoverableStrategy(kind string, spec recoveryObject) bool {
	if spec == nil {
		return false
	}
	if v, ok := spec["paused"]; ok && v != false {
		return false
	}
	if kind != "DaemonSet" {
		if n, exists := spec["replicas"]; exists {
			v, _ := n.(json.Number)
			i, e := v.Int64()
			if e != nil || i < 1 {
				return false
			}
		}
	}
	if kind != "Deployment" {
		s := obj(spec["updateStrategy"])
		if typ, ok := s["type"]; ok && typ != "RollingUpdate" {
			return false
		}
		part := obj(s["rollingUpdate"])["partition"]
		if part != nil && part != json.Number("0") {
			return false
		}
	}
	return true
}
func pinnedRecoveryImage(s string) bool {
	return strings.IndexFunc(s, unicode.IsSpace) < 0 && recoveryPin.MatchString(s)
}
func imageRepository(s string) string {
	repo, _, _ := strings.Cut(s, "@")
	if i := strings.LastIndex(repo, ":"); i > strings.LastIndex(repo, "/") {
		return repo[:i]
	}
	return repo
}
func reviewWorkloadRecovery(ref WorkloadRef, live, snap recoveryObject) (RecoveryReview, error) {
	bad := RecoveryReview{}
	if snap["deployment_environment_type"] != "kubernetes" || snap["mode"] != "kubernetes_workload" || snap["kind"] != ref.Kind || snap["namespace"] != ref.Namespace || snap["name"] != ref.Name {
		return bad, ErrRecoverySnapshot
	}
	saved := obj(snap["workload"])
	before := obj(saved["metadata"])
	meta := obj(live["metadata"])
	uid, rv := text(meta["uid"]), text(meta["resourceVersion"])
	gen, _ := meta["generation"].(json.Number)
	g, e := gen.Int64()
	if live["apiVersion"] != "apps/v1" || live["kind"] != ref.Kind || meta["namespace"] != ref.Namespace || meta["name"] != ref.Name || uid == "" || before["uid"] != uid || rv == "" || e != nil || g < 1 {
		return bad, ErrWorkloadChanged
	}
	current := obj(live["spec"])
	if !recoverableStrategy(ref.Kind, current) {
		return bad, ErrRecoverySnapshot
	}
	images := obj(snap["containers"])
	if len(images) == 0 {
		return bad, ErrRecoverySnapshot
	}
	scope := snap["recovery_scope"]
	observed := recovery.ProjectSpec(current)
	if snap["requested_scope"] == "container_images" && scope == "workload_spec" {
		spec, err := projectRecoverySpec(ref, obj(saved["api_spec"]), before, images, obj(snap["artifact_evidence"]))
		if err != nil {
			return bad, err
		}
		images = containerImageMap(spec)
		scope = "container_images"
	}
	if raw, bound := snap["bound_services"]; bound && (scope == nil || scope == "container_images") {
		bindings, _ := raw.([]any)
		selected := recoveryObject{}
		for _, item := range bindings {
			name := text(obj(item)["service"])
			selected[name] = images[name]
		}
		if len(selected) == 0 {
			return bad, ErrRecoverySnapshot
		}
		images = selected
	}
	var body any
	var desired recoveryObject
	var expectedSpec recoveryObject
	media := "application/strategic-merge-patch+json"
	evidence := obj(snap["artifact_evidence"])
	if v := snap["artifact_evidence"]; v != nil && evidence == nil {
		return bad, ErrRecoverySnapshot
	}
	switch scope {
	case nil, "container_images":
		if evidence["status"] == "verified" && snap["recovery_scope"] != "workload_spec" {
			return bad, ErrRecoverySnapshot
		}
		pod := obj(obj(current["template"])["spec"])
		entries, _ := pod["containers"].([]any)
		names := map[string]bool{}
		for _, raw := range entries {
			names[text(obj(raw)["name"])] = true
		}
		keys := slices.Sorted(maps.Keys(images))
		changes := make([]recoveryObject, 0, len(keys))
		for _, name := range keys {
			image := text(images[name])
			if name == "" || !names[name] || !pinnedRecoveryImage(image) {
				return bad, ErrRecoverySnapshot
			}
			changes = append(changes, recoveryObject{"name": name, "image": image})
		}
		liveImages := containerImageMap(current)
		for name := range liveImages {
			if _, selected := images[name]; !selected {
				delete(liveImages, name)
			}
		}
		observed = recoveryObject{"images": liveImages}
		desired = recoveryObject{"images": images}
		body = recoveryObject{"metadata": recoveryObject{"uid": uid, "resourceVersion": rv}, "spec": recoveryObject{"template": recoveryObject{"spec": recoveryObject{"containers": changes}}}}
	case "workload_spec":
		spec := obj(saved["api_spec"])
		if !recoverableStrategy(ref.Kind, spec) {
			return bad, ErrRecoverySnapshot
		}
		immutable := []string{"selector"}
		if ref.Kind == "StatefulSet" {
			immutable = append(immutable, "serviceName", "podManagementPolicy", "volumeClaimTemplates")
		}
		for _, key := range immutable {
			if !reflect.DeepEqual(spec[key], current[key]) {
				return bad, ErrRecoverySnapshot
			}
		}
		spec, e = projectRecoverySpec(ref, spec, before, images, evidence)
		if e != nil {
			return bad, e
		}
		media = "application/json-patch+json"
		desired = recovery.ProjectSpec(spec)
		expectedSpec = spec
		images = containerImageMap(spec)
		body = []recoveryObject{{"op": "test", "path": "/metadata/uid", "value": uid}, {"op": "test", "path": "/metadata/resourceVersion", "value": rv}, {"op": "replace", "path": "/spec", "value": spec}}
	default:
		return bad, ErrRecoverySnapshot
	}
	b, e := json.Marshal(body)
	if e != nil {
		return bad, ErrRecoverySnapshot
	}
	return RecoveryReview{before: live, expectedSpec: expectedSpec, images: images, ref: ref, media: media, body: string(b), comparison: recovery.NewComparison(uid, observed, desired)}, nil
}

// Copy only the maps/slices we edit: snapshot data, including init containers and unrelated private spec fields, stays unchanged.
func projectRecoverySpec(ref WorkloadRef, spec, meta, images, evidence recoveryObject) (recoveryObject, error) {
	verified := evidence["status"] == "verified"
	resolved := obj(evidence["images"])
	if verified {
		rv, ok := meta["resourceVersion"]
		if !ok {
			rv = meta["resource_version"]
		}
		s, e := legacyjson.Compact(recoveryObject{"namespace": ref.Namespace, "name": ref.Name, "kind": ref.Kind, "uid": meta["uid"], "generation": meta["generation"], "resource_version": rv, "spec": spec})
		sum := sha256.Sum256([]byte(s))
		if e != nil || evidence["schema"] != json.Number("1") || evidence["binding"] != hex.EncodeToString(sum[:]) || len(resolved) != 2 {
			return nil, ErrRecoverySnapshot
		}
	}
	tpl := maps.Clone(obj(spec["template"]))
	pod := maps.Clone(obj(tpl["spec"]))
	if pod == nil {
		return nil, ErrRecoverySnapshot
	}
	names := map[string]bool{}
	for _, group := range []string{"containers", "initContainers"} {
		raw, present := pod[group]
		entries, ok := raw.([]any)
		if present && !ok || group == "containers" && (len(entries) == 0 || len(entries) != len(images)) {
			return nil, ErrRecoverySnapshot
		}
		pins := obj(resolved[group])
		if verified && (pins == nil || len(pins) != len(entries)) {
			return nil, ErrRecoverySnapshot
		}
		updated := slices.Clone(entries)
		for i, v := range entries {
			entry := obj(v)
			name, image := text(entry["name"]), text(entry["image"])
			if strings.TrimSpace(name) == "" || (image == "" || strings.IndexFunc(image, unicode.IsSpace) >= 0) || names[name] || group == "containers" && images[name] != image {
				return nil, ErrRecoverySnapshot
			}
			names[name] = true
			pin := image
			if verified {
				pin = text(pins[name])
				if imageRepository(image) != imageRepository(pin) || pinnedRecoveryImage(image) && pin != image {
					return nil, ErrRecoverySnapshot
				}
			}
			if !pinnedRecoveryImage(pin) {
				return nil, ErrRecoverySnapshot
			}
			if pin != image {
				copy := maps.Clone(entry)
				copy["image"] = pin
				updated[i] = copy
			}
		}
		if present {
			pod[group] = updated
		}
	}
	tpl["spec"] = pod
	out := maps.Clone(spec)
	out["template"] = tpl
	return out, nil
}
