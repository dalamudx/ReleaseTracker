package runtimeprobe

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/readiness"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// SubmissionTarget uses the mutation response, never a subsequent GET. A nil fingerprint requires an exact generation match (also supported by 1.1.19).
func (w Workload) SubmissionTarget(changed map[string]string) readiness.Object {
	return readiness.Object{"kind": "kubernetes_workload", "workloads": map[string]any{w.Ref.Kind + "/" + w.Ref.Name: map[string]any{"metadata": map[string]any{"uid": w.UID, "generation": w.Generation}, "template_fingerprint": nil}}, "submitted_images": changed}
}

type podMeta struct {
	Namespace, UID    string
	CreationTimestamp time.Time
	DeletionTimestamp *time.Time
	OwnerReferences   []struct {
		UID, Kind  string
		Controller bool
	}
}

func (m podMeta) owner(kind string) string {
	for _, o := range m.OwnerReferences {
		if o.Controller && o.Kind == kind {
			return o.UID
		}
	}
	return ""
}

type listMeta struct{ Continue string }

var pinnedDigest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func result(outcome, msg string) readiness.Object {
	return readiness.Object{"outcome": outcome, "message": msg, "services": []any{}}
}

// DeploymentReadiness verifies controller convergence, owned ready Pods, and actual manifest identity. It cannot submit changes.
func (k *Kubernetes) DeploymentReadiness(verify func(context.Context, int64, string, string, string) string) readiness.Probe {
	return func(ctx context.Context, cfg, v readiness.Object) (readiness.Object, error) {
		return k.deploymentReadiness(ctx, cfg, v, verify, false)
	}
}
func (k *Kubernetes) deploymentReadiness(ctx context.Context, cfg, v readiness.Object, verify func(context.Context, int64, string, string, string) string, restoring bool) (readiness.Object, error) {
	ref, _ := cfg["target_ref"].(map[string]any)
	ns, _ := ref["namespace"].(string)
	name, _ := ref["name"].(string)
	kind, _ := ref["kind"].(string)
	r := WorkloadRef{Namespace: ns, Name: name, Kind: kind}
	path, e := k.workloadPath(r)
	if e != nil {
		return nil, e
	}
	target, _ := v["target"].(map[string]any)
	workloads, _ := target["workloads"].(map[string]any)
	sub, _ := workloads[kind+"/"+name].(map[string]any)
	meta, _ := sub["metadata"].(map[string]any)
	uid, _ := meta["uid"].(string)
	genN, _ := meta["generation"].(json.Number)
	gen, e := genN.Int64()
	images, _ := target["submitted_images"].(map[string]any)
	digests, _ := v["target_digests"].(map[string]any)
	at, _ := v["submitted_at"].(json.Number)
	submitted, te := at.Float64()
	// Older clients also stored a template hash. Never use it to excuse a generation change.
	fingerprint, _ := sub["template_fingerprint"].(string)
	if e != nil || te != nil || gen <= 0 || uid == "" || target["kind"] != "kubernetes_workload" || len(images) == 0 || sub["template_fingerprint"] != nil && !pinnedDigest.MatchString("sha256:"+fingerprint) {
		return result("unsupported", "Submitted workload evidence unavailable"), nil
	}
	base, _ := v["baseline"].(map[string]any)
	previous, _ := base["workloads"].(map[string]any)
	entry, _ := previous[kind+"/"+name].(map[string]any)
	prior, _ := entry["metadata"].(map[string]any)
	number, _ := prior["generation"].(json.Number)
	priorGen, err := number.Int64()
	if err != nil || priorGen <= 0 || prior["uid"] == nil {
		return result("unknown", "Pre-update identity unavailable"), nil
	}
	if prior["uid"] != uid || (gen != priorGen+1 && !(restoring && gen == priorGen)) {
		return result("superseded", "Intervening workload mutation"), nil
	}
	services, _ := v["services"].([]any)
	final := map[string]string{}
	for _, row := range services {
		service, _ := row.(map[string]any)
		s, _ := service["service"].(string)
		im, _ := service["to_version"].(string)
		if s != "" && im != "" {
			final[s] = im
		}
	}
	for s, im := range images {
		if final[s] != im {
			return result("superseded", "Submitted images differ from finalization"), nil
		}
	}
	var doc workloadDocument
	if e = k.getJSON(ctx, path, &doc); e != nil {
		return nil, e
	}
	w, e := doc.project(r)
	if e != nil {
		return nil, e
	}
	if w.Generation != gen || w.UID != uid {
		return result("superseded", "Workload identity or generation changed"), nil
	}
	expected := map[string]string{}
	for _, c := range w.Containers {
		expected[c.Name] = c.Image
	}
	for s, raw := range images {
		im, ok := raw.(string)
		if !ok || im == "" || expected[s] != im {
			return result("superseded", "Submitted image no longer present"), nil
		}
		if _, ok := digests[s]; !ok {
			return result("unknown", readiness.ImageUnverified), nil
		}
	}
	for service, d := range digests {
		digest, ok := d.(string)
		if !ok || !pinnedDigest.MatchString(digest) || expected[service] == "" || strings.Contains(expected[service], "@") && !strings.HasSuffix(expected[service], "@"+digest) {
			return result("unknown", readiness.ImageUnverified), nil
		}
	}
	if restoring && kind == "Deployment" {
		for _, c := range doc.Status.Conditions {
			if c.Type == "Progressing" && c.Status == "False" && c.Reason == "ProgressDeadlineExceeded" {
				return result("pending", "Deployment progress deadline exceeded"), nil
			}
		}
	}
	sample, err := k.rolloutReadiness(ctx, doc, expected, cfg, v, submitted, verify, restoring)
	if err == nil && !restoring {
		sample["services"] = []any{workloadProgress(doc, sample)}
	}
	return sample, err
}

func workloadProgress(doc workloadDocument, sample readiness.Object) readiness.Object {
	n, _, _ := doc.rollout(doc.Metadata.Generation)
	ready, updated := doc.Status.ReadyReplicas, doc.Status.UpdatedReplicas
	if doc.Kind == "DaemonSet" {
		ready, updated = doc.Status.NumberReady, doc.Status.UpdatedNumberScheduled
	}
	row := readiness.Object{"service": doc.Kind + "/" + doc.Metadata.Name, "method": "kubernetes_rollout", "status": sample["outcome"], "replicas": n, "ready_replicas": ready, "updated_replicas": updated}
	if sample["outcome"] != "healthy" {
		row["message"] = sample["message"]
	}
	return row
}

func (k *Kubernetes) rolloutReadiness(ctx context.Context, doc workloadDocument, expected map[string]string, cfg, v readiness.Object, submitted float64, verify func(context.Context, int64, string, string, string) string, restoring bool) (readiness.Object, error) {
	kind, name, ns, uid := doc.Kind, doc.Metadata.Name, doc.Metadata.Namespace, doc.Metadata.UID
	digests, _ := v["target_digests"].(map[string]any)
	var e error
	n, outcome, reason := doc.rollout(doc.Metadata.Generation)
	diagnose := !restoring && kind == "Deployment" && outcome == "pending"
	if outcome != "healthy" && !diagnose {
		return result(outcome, reason), nil
	}
	if len(doc.Spec.Selector.MatchExpressions) != 0 || len(doc.Spec.Selector.MatchLabels) == 0 {
		if diagnose {
			return result(outcome, reason), nil
		}
		return result("unknown", "Workload selector evidence unavailable"), nil
	}
	labels := []string{}
	for key, value := range doc.Spec.Selector.MatchLabels {
		labels = append(labels, key+"="+value)
	}
	slices.Sort(labels)
	query := "?" + url.Values{"limit": {"101"}, "labelSelector": {strings.Join(labels, ",")}}.Encode()
	parent := kind
	owned := map[string]bool{uid: true}
	if kind == "Deployment" {
		parent = "ReplicaSet"
		owned = map[string]bool{}
		var sets struct {
			Metadata listMeta
			Items    []struct{ Metadata podMeta }
		}
		if e = k.getJSON(ctx, "/apis/apps/v1/namespaces/"+ns+"/replicasets"+query, &sets); e != nil {
			if diagnose && ctx.Err() == nil {
				return result(outcome, reason), nil
			}
			return nil, e
		}
		if sets.Items == nil || len(sets.Items) > 100 || sets.Metadata.Continue != "" {
			if diagnose {
				return result(outcome, reason), nil
			}
			return result("unknown", "ReplicaSet list incomplete"), nil
		}
		for _, s := range sets.Items {
			m := s.Metadata
			if m.Namespace == ns && m.UID != "" && m.DeletionTimestamp == nil && m.owner(kind) == uid {
				owned[m.UID] = true
			}
		}
	}
	var pods struct {
		Metadata listMeta
		Items    []struct {
			Metadata podMeta
			Spec     struct {
				Containers     []ContainerImage
				InitContainers []recoveryInitSpec
			}
			Status struct {
				Phase                 string
				Conditions            []struct{ Type, Status string }
				InitContainerStatuses []recoveryInitStatus
				ContainerStatuses     []struct {
					Name, ImageID string
					Ready         bool
					State         podContainerState
					RestartCount  *int
				}
			}
		}
	}
	if e = k.getJSON(ctx, "/api/v1/namespaces/"+ns+"/pods"+query, &pods); e != nil {
		if diagnose && ctx.Err() == nil {
			return result(outcome, reason), nil
		}
		return nil, e
	}
	if pods.Items == nil || len(pods.Items) > 100 || pods.Metadata.Continue != "" {
		if diagnose {
			return result(outcome, reason), nil
		}
		return result("unknown", "Pod list incomplete"), nil
	}
	if diagnose {
		res := result(outcome, reason)
		for _, pod := range pods.Items {
			m := pod.Metadata
			if m.Namespace != ns || m.UID == "" || m.DeletionTimestamp != nil || !owned[m.owner(parent)] || m.CreationTimestamp.IsZero() || float64(m.CreationTimestamp.UnixMilli())/1000 < submitted-30 {
				continue
			}
			got := map[string]string{}
			for _, c := range pod.Spec.Containers {
				got[c.Name] = c.Image
			}
			if len(got) != len(pod.Spec.Containers) || !maps.Equal(got, expected) {
				continue
			}
			for _, c := range pod.Status.ContainerStatuses {
				if _, ok := expected[c.Name]; !ok {
					continue
				}
				code := c.State.diagnosis()
				if code == "" {
					continue
				}
				if code != "image_pull_retrying" {
					return result("unhealthy", code), nil
				}
				res["message"] = code
				res["retryable_pull"] = true
				if doc.Spec.Strategy.Type == "Recreate" {
					res["service_interruption_risk"] = true
				}
			}
		}
		return res, nil
	}
	bound := map[string]int64{}
	bindings, _ := cfg["service_bindings"].([]any)
	for _, raw := range bindings {
		b, _ := raw.(map[string]any)
		service, _ := b["service"].(string)
		num, _ := b["tracker_source_id"].(json.Number)
		id, _ := num.Int64()
		if _, dup := bound[service]; dup {
			id = 0
		}
		bound[service] = id
	}
	checked := map[[3]string]string{}
	proof := map[string]map[string]int{}
	for _, pod := range pods.Items {
		m := pod.Metadata
		if m.Namespace != ns || m.DeletionTimestamp != nil || !owned[m.owner(parent)] {
			continue
		}
		ready := slices.ContainsFunc(pod.Status.Conditions, func(c struct{ Type, Status string }) bool {
			return c.Type == "Ready" && c.Status == "True"
		})
		if !ready || m.UID == "" || proof[m.UID] != nil || m.CreationTimestamp.IsZero() || float64(m.CreationTimestamp.Unix()) < submitted-30 || len(pod.Spec.Containers) != len(expected) || pod.Status.Phase != "Running" {
			return result("pending", "Waiting for submitted Pods"), nil
		}
		for _, c := range pod.Spec.Containers {
			if expected[c.Name] != c.Image {
				return result("pending", "Waiting for replacement Pods"), nil
			}
		}
		if restoring {
			if saved, ok := v["recovery_init_images"].(map[string]string); ok {
				if why := checkRecoveryInit(saved, pod.Spec.InitContainers, pod.Status.InitContainerStatuses); why != "" {
					return result("unknown", why), nil
				}
			}
		}
		restarts := map[string]int{}
		for _, c := range pod.Status.ContainerStatuses {
			if _, ok := expected[c.Name]; !ok || !c.Ready || c.RestartCount == nil || *c.RestartCount < 0 {
				return result("pending", "Container not ready"), nil
			}
			if d, ok := digests[c.Name].(string); ok {
				_, actual, ok := strings.Cut(strings.TrimPrefix(c.ImageID, "docker-pullable://"), "@")
				if !ok || !pinnedDigest.MatchString(actual) {
					return result("unknown", readiness.ImageUnverified), nil
				}
				if actual != d {
					key := [3]string{c.Name, d, actual}
					verdict, found := checked[key]
					if !found && verify != nil && bound[c.Name] > 0 {
						verdict = verify(ctx, bound[c.Name], expected[c.Name], d, actual)
						checked[key] = verdict
					}
					switch verdict {
					case "confirmed":
					case "mismatch":
						if strings.Contains(expected[c.Name], "@") {
							return result("superseded", "image_digest_mismatch"), nil
						}
						return result("unhealthy", "image_digest_mismatch"), nil
					default:
						return result("unknown", readiness.ImageUnverified), nil
					}
				}
			}
			restarts[c.Name] = *c.RestartCount
		}
		if len(restarts) != len(expected) {
			return result("pending", "Container status incomplete"), nil
		}
		proof[m.UID] = restarts
	}
	if len(proof) != n {
		return result("pending", "Waiting for all owned replicas"), nil
	}
	b, _ := json.Marshal(proof)
	h := sha256.Sum256(b)
	sample := readiness.Object{"outcome": "healthy", "pod_stability": hex.EncodeToString(h[:]), "services": []any{map[string]any{"service": kind + "/" + name, "status": "healthy", "method": "kubernetes_rollout"}}}
	return sample, nil
}
