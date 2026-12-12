package runtimeprobe

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"reflect"
	"strings"
)

var ErrWorkloadChanged = errors.New("workload_changed_since_review")
var ErrSubmissionUnknown = errors.New("workload_submission_unconfirmed")

// WorkloadUpdate is a private, immutable review created from a live GET. The API never accepts an arbitrary patch or path.
type WorkloadUpdate struct {
	k       *Kubernetes
	before  Workload
	body    string
	images  map[string]ContainerImage
	markers map[string]string
}

func (WorkloadUpdate) String() string     { return "Kubernetes workload image review" }
func (u WorkloadUpdate) GoString() string { return u.String() }
func (u WorkloadUpdate) Matches(w Workload) bool {
	return reflect.DeepEqual(w, u.before)
}
func (u WorkloadUpdate) Fingerprint() string {
	b, _ := json.Marshal([]any{u.before.Ref, u.body})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
func (k *Kubernetes) ReviewWorkloadUpdate(ctx context.Context, ref WorkloadRef, targets map[string]WorkloadImage, markers map[string]string) (*WorkloadUpdate, error) {
	w, e := k.Workload(ctx, ref)
	if e != nil {
		return nil, e
	}
	patch, e := w.ImagePatch(targets, markers)
	if e != nil || patch == nil {
		return nil, e
	}
	body, e := json.Marshal(patch)
	if e != nil {
		return nil, ErrWorkload
	}
	images := map[string]ContainerImage{}
	for _, c := range w.Containers {
		if target, ok := targets[c.Name]; ok {
			if c.Image == target.Image && target.RefreshSameTag && !strings.Contains(c.Image, "@") {
				c.ImagePullPolicy = "Always"
			}
			c.Image = target.Image
		}
		images[c.Name] = c
	}
	return &WorkloadUpdate{k: k, before: w, body: string(body), images: images, markers: maps.Clone(markers)}, nil
}

// Submit requires a durable checkpoint for this exact review immediately before the single request. Any missing acknowledgment after it is uncertain; never retry the mutation here.
func (u *WorkloadUpdate) Submit(ctx context.Context, checkpoint func(context.Context, string) error) (Workload, error) {
	if u == nil || u.k == nil || checkpoint == nil {
		return Workload{}, ErrWorkload
	}
	k := u.k
	path, e := k.workloadPath(u.before.Ref)
	if e != nil {
		return Workload{}, e
	}
	if k.mounted != nil {
		client, e := k.mounted()
		if e != nil {
			return Workload{}, e
		}
		defer client.Close()
		k = client
	}
	var live workloadDocument
	if e = k.getJSON(ctx, path, &live); e != nil {
		return Workload{}, e
	}
	w, e := live.project(u.before.Ref)
	if e != nil || !u.Matches(w) {
		return Workload{}, ErrWorkloadChanged
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodPatch, k.base+path, strings.NewReader(u.body))
	if e != nil {
		return Workload{}, ErrWorkload
	}
	req.Header.Set("Content-Type", "application/strategic-merge-patch+json")
	if e = ctx.Err(); e != nil {
		return Workload{}, e
	}
	if e = checkpoint(ctx, u.Fingerprint()); e != nil {
		return Workload{}, e
	}
	res, e := k.client.Do(req)
	if e != nil {
		return Workload{}, ErrSubmissionUnknown
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusConflict {
		return Workload{}, ErrWorkloadChanged
	}
	if res.StatusCode != http.StatusOK {
		return Workload{}, ErrSubmissionUnknown
	}
	const max = 8 << 20
	b, e := io.ReadAll(io.LimitReader(res.Body, max+1))
	var received workloadDocument
	if e != nil || len(b) > max || json.Unmarshal(b, &received) != nil {
		return Workload{}, ErrSubmissionUnknown
	}
	out, e := received.project(u.before.Ref)
	if e != nil || out.UID != w.UID || out.ResourceVersion == w.ResourceVersion || out.Generation != w.Generation+1 || len(out.Containers) != len(u.images) {
		return Workload{}, ErrSubmissionUnknown
	}
	for key, value := range u.markers {
		if actual, ok := received.Spec.Template.Metadata.Annotations[key]; !ok || actual != value {
			return Workload{}, ErrSubmissionUnknown
		}
	}
	for _, c := range out.Containers {
		if u.images[c.Name] != c {
			return Workload{}, ErrSubmissionUnknown
		}
	}
	return out, nil
}
