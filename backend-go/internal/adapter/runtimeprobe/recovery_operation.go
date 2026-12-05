package runtimeprobe

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"io"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"
)

func containerImageMap(spec recoveryObject) recoveryObject {
	out := recoveryObject{}
	entries, _ := obj(obj(spec["template"])["spec"])["containers"].([]any)
	for _, v := range entries {
		e := obj(v)
		out[text(e["name"])] = e["image"]
	}
	return out
}

type kubeRecovery struct {
	RecoveryReview
	k         *Kubernetes
	attempted bool
	stable    string
	target    recoveryObject
	verify    func(context.Context, int64, string, string, string) string
}

func PrepareKubeRecovery(verify func(context.Context, int64, string, string, string) string) recovery.Prepare {
	return func(ctx context.Context, m runtimeconn.Material, ref, snap recoveryObject) (recovery.Prepared, error) {
		k, e := NewKubernetes(m)
		if e != nil {
			return nil, e
		}
		rr, e := k.ReviewWorkloadRecovery(ctx, WorkloadRef{Namespace: text(ref["namespace"]), Kind: text(ref["kind"]), Name: text(ref["name"])}, snap)
		if e != nil {
			k.Close()
			return nil, e
		}
		return &kubeRecovery{RecoveryReview: rr, k: k, verify: verify}, nil
	}
}
func (o *kubeRecovery) Close() error { return o.k.Close() }
func (o *kubeRecovery) Baseline() recoveryObject {
	spec := obj(o.before["spec"])
	meta := obj(o.before["metadata"])
	return recoveryObject{"mode": "kubernetes_workload", "runtime_type": "kubernetes", "kind": o.ref.Kind, "namespace": o.ref.Namespace, "name": o.ref.Name, "recovery_scope": "workload_spec", "workload": recoveryObject{"kind": o.ref.Kind, "api_spec": spec, "spec": spec, "metadata": recoveryObject{"uid": meta["uid"], "resourceVersion": meta["resourceVersion"], "generation": meta["generation"]}}, "containers": containerImageMap(spec)}
}

// Both patch formats carry the UID and resourceVersion read when the operation was prepared. Never repeat a PATCH after any transport or acknowledgment failure.
func (o *kubeRecovery) Submit(ctx context.Context, permit func(context.Context) error) error {
	if permit == nil {
		return ErrWorkload
	}
	if o.attempted {
		return ErrSubmissionUnknown
	}
	o.attempted = true
	k := o.k
	p, e := k.workloadPath(o.ref)
	if e != nil {
		return e
	}
	if k.mounted != nil {
		client, e := k.mounted()
		if e != nil {
			return e
		}
		defer client.Close()
		k = client
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodPatch, k.base+p, strings.NewReader(o.body))
	if e != nil {
		return ErrWorkload
	}
	req.Header.Set("Content-Type", o.media)
	if e := permit(ctx); e != nil {
		return e
	}
	res, e := k.client.Do(req)
	if e != nil {
		return ErrSubmissionUnknown
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return ErrSubmissionUnknown
	}
	const max = 8 << 20
	b, e := io.ReadAll(io.LimitReader(res.Body, max+1))
	if e != nil || len(b) > max || !json.Valid(b) {
		return ErrSubmissionUnknown
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var received recoveryObject
	if d.Decode(&received) != nil {
		return ErrSubmissionUnknown
	}
	before := obj(o.before["metadata"])
	meta := obj(received["metadata"])
	gen, _ := meta["generation"].(json.Number)
	old, _ := before["generation"].(json.Number)
	g, e := gen.Int64()
	prev, pe := old.Int64()
	if e != nil || pe != nil || g < prev || g > prev+1 || received["apiVersion"] != "apps/v1" || received["kind"] != o.ref.Kind || meta["name"] != o.ref.Name || meta["namespace"] != o.ref.Namespace || meta["uid"] != before["uid"] || text(meta["resourceVersion"]) == "" {
		return ErrSubmissionUnknown
	}
	spec := obj(received["spec"])
	if o.expectedSpec != nil && !reflect.DeepEqual(spec, o.expectedSpec) {
		return ErrSubmissionUnknown
	}
	out := containerImageMap(spec)
	digests := recoveryObject{}
	services := []any{}
	for s, im := range o.images {
		if out[s] != im || !pinnedRecoveryImage(text(im)) {
			return ErrSubmissionUnknown
		}
		_, dg, _ := strings.Cut(text(im), "@")
		digests[s] = dg
		services = append(services, recoveryObject{"service": s, "to_version": im})
	}
	key := o.ref.Kind + "/" + o.ref.Name
	o.target = recoveryObject{"baseline": recoveryObject{"workloads": recoveryObject{key: recoveryObject{"metadata": before}}}, "target": recoveryObject{"kind": "kubernetes_workload", "workloads": recoveryObject{key: recoveryObject{"metadata": meta}}, "submitted_images": o.images}, "target_digests": digests, "services": services, "submitted_at": json.Number(strconv.FormatInt(time.Now().Unix(), 10))}
	if o.expectedSpec != nil {
		inits := map[string]string{}
		pod := obj(obj(o.expectedSpec["template"])["spec"])
		ordered, _ := pod["initContainers"].([]any)
		for _, raw := range ordered {
			init := obj(raw)
			inits[text(init["name"])] = text(init["image"])
		}
		o.target["recovery_init_images"] = inits
	}
	if g == prev {
		o.target["submitted_at"] = json.Number("0")
	}
	return nil
}
func (o *kubeRecovery) Verify(ctx context.Context, cfg recoveryObject) (bool, error) {
	if o.target == nil {
		return false, ErrSubmissionUnknown
	}
	if o.expectedSpec != nil {
		path, e := o.k.workloadPath(o.ref)
		if e != nil {
			return false, e
		}
		var raw json.RawMessage
		if e = o.k.getJSON(ctx, path, &raw); e != nil {
			return false, e
		}
		var live recoveryObject
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		if d.Decode(&live) != nil || !reflect.DeepEqual(o.expectedSpec, live["spec"]) {
			return false, ErrWorkloadChanged
		}
	}
	res, e := o.k.deploymentReadiness(ctx, cfg, o.target, o.verify, true)
	if e != nil {
		return false, e
	}
	switch res["outcome"] {
	case "healthy":
		sample := text(res["pod_stability"])
		ready := sample != "" && o.stable == sample
		o.stable = sample
		return ready, nil
	case "pending", "unknown":
		o.stable = ""
		return false, nil
	default:
		return false, ErrWorkloadChanged
	}
}
