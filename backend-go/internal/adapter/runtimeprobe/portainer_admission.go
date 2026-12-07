package runtimeprobe

import (
	"context"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	pool "github.com/dalamudx/ReleaseTracker/backend-go/usecase/runtimeconn"
	"maps"
	"reflect"
	"slices"
	"strings"
)

// StackAdmissionReader borrows one client for the whole read; it cannot submit a Stack update.
func StackAdmissionReader(clients *pool.Pool[*Portainer], executor int64) deployplan.ServiceAdmissionRead {
	return func(ctx context.Context, m runtimeconn.Material, ref deployplan.Object, key []byte, bindings deployplan.BoundServices) (deployplan.Evidence, error) {
		var ev deployplan.Evidence
		err := clients.UseReviewed(ctx, executor, m, func(ctx context.Context, p *Portainer) error {
			var err error
			ev, err = p.stackAdmission(ctx, m, ref, key, bindings, nil, nil, nil)
			return err
		})
		return ev, err
	}
}

// SubmitStackDeployment uses only the queue-selected coordinates. It does not settle the task on HTTP acknowledgement.
func SubmitStackDeployment(ctx context.Context, m runtimeconn.Material, ref map[string]any, key []byte, bindings deployplan.BoundServices, owner map[string]string, checkpoint deployplan.StackCheckpoint) error {
	if checkpoint == nil {
		return ErrStack
	}
	_, err := stackAdmission(ctx, m, ref, key, bindings, owner, checkpoint, nil)
	return err
}

// SubmitStackReplica submits only the reviewed native member. There is no Stack PUT fallback.
func SubmitStackReplica(ctx context.Context, m runtimeconn.Material, ref map[string]any, key []byte, bindings deployplan.BoundServices, owner map[string]string, checkpoint deployplan.StackCheckpoint, candidate func(context.Context, string) error) error {
	if candidate == nil || checkpoint == nil {
		return ErrStack
	}
	_, err := stackAdmission(ctx, m, ref, key, bindings, owner, checkpoint, candidate)
	return err
}

func stackAdmission(ctx context.Context, m runtimeconn.Material, ref map[string]any, key []byte, bindings deployplan.BoundServices, owner map[string]string, checkpoint deployplan.StackCheckpoint, candidate func(context.Context, string) error) (deployplan.Evidence, error) {
	var zero deployplan.Evidence
	p, e := NewPortainer(m)
	if e != nil {
		return zero, e
	}
	defer p.Close()
	return p.stackAdmission(ctx, m, ref, key, bindings, owner, checkpoint, candidate)
}

func (p *Portainer) stackAdmission(ctx context.Context, m runtimeconn.Material, ref map[string]any, key []byte, bindings deployplan.BoundServices, owner map[string]string, checkpoint deployplan.StackCheckpoint, candidate func(context.Context, string) error) (deployplan.Evidence, error) {
	var zero deployplan.Evidence
	r := StackRef{portainerID(ref["endpoint_id"]), portainerID(ref["stack_id"]), text(ref["stack_name"])}
	s, e := p.ReviewStackImages(ctx, r, nil)
	if e != nil {
		return zero, e
	}
	declared, e := stackServiceSpec(s.original)
	if e != nil {
		return zero, e
	}
	current := map[string]string{}
	for name, v := range declared {
		current[name] = v.Image
	}
	targets, e := bindings.Resolve(current)
	if e != nil {
		return zero, e
	}
	patch, e := stackImages(s.original, targets)
	if e != nil {
		return zero, e
	}
	s.patched, s.changed, s.selected = patch.patched, patch.changed, patch.selected
	c, e := s.captureConfiguration(ctx)
	if e != nil {
		return zero, e
	}
	markers := []deployplan.Object{}
	stack := recoveryObject{}
	for _, k := range []string{"releasetracker.io/managed-by", "releasetracker.io/target-id", "releasetracker.io/schema"} {
		if v, ok := s.labels[k].(string); ok {
			stack[k] = v
		}
	}
	if len(stack) > 0 {
		markers = append(markers, stack)
	}
	services := obj(obj(c.observed["compose"])["services"])
	for _, name := range slices.Sorted(maps.Keys(services)) {
		m := recoveryObject{}
		labels := obj(services[name])["labels"]
		switch v := labels.(type) {
		case map[string]any:
			for k, x := range v {
				if t, ok := x.(string); ok {
					m[k] = t
				}
			}
		case []any:
			for _, x := range v {
				k, t, ok := strings.Cut(text(x), "=")
				if ok && k != "" && t != "" {
					m[k] = t
				}
			}
		}
		markers = append(markers, m)
	}
	byRank := map[int]deployplan.Object{}
	aliasIDs := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(bindings)) {
		record := c.images[c.evidence.Services[name].ImageID]
		var img deployplan.SSHImageRecord
		b, e := json.Marshal(record)
		if e != nil || json.Unmarshal(b, &img) != nil {
			return zero, ErrStack
		}
		for _, subject := range bindings[name].Proofs {
			target := targets[name]
			proof, e := deployplan.StackArtifactProof(subject.Selected, subject.Channel, name, current[name], target, img, img.ID)
			if e != nil {
				return zero, e
			}
			if proof["same_artifact"] == true {
				id, ok := aliasIDs[target]
				if !ok {
					path, e := p.imageInspectPath(target)
					if e != nil {
						return zero, e
					}
					b, e := p.get(ctx, path)
					if e != nil && e != ErrMissing {
						return zero, e
					}
					if e == nil {
						o, e := stackJSON(b)
						if e != nil {
							return zero, e
						}
						id = text(o["Id"])
					}
					aliasIDs[target] = id
				}
				proof, e = deployplan.StackArtifactProof(subject.Selected, subject.Channel, name, current[name], target, img, id)
				if e != nil {
					return zero, e
				}
			}
			if _, ok := byRank[subject.Rank]; ok {
				return zero, ErrStack
			}
			byRank[subject.Rank] = proof
		}
	}
	proofs := []deployplan.Object{}
	for _, rank := range slices.Sorted(maps.Keys(byRank)) {
		proofs = append(proofs, byRank[rank])
	}
	b, e := json.Marshal(c.evidence)
	if e != nil {
		return zero, ErrStack
	}
	inventory, e := stackJSON(b)
	if e != nil {
		return zero, e
	}
	ev, e := deployplan.StackAdmissionEvidence(m, ref, c.observed, c.desired, c.live, c.overrides, inventory, targets, markers, proofs, key)
	if e == nil && len(bindings) == 1 && len(declared) > 1 && !strings.HasPrefix(c.evidence.Engine, "podman-compat-v1:") {
		for name, binding := range bindings {
			decl := declared[name]
			if binding.Reference == "tag" && targets[name] == decl.Image && pinnedDigest.MatchString(binding.Digest) {
				intent, err := s.replicaIntent(c, name, decl.Image, binding.Digest, key)
				if err != nil {
					return zero, err
				}
				if intent != nil {
					ev.Configuration["replica_intent"] = intent
				}
			}
		}
	}
	if candidate != nil && e == nil {
		return ev, s.submitReplica(ctx, c, ev, key, owner, checkpoint, candidate)
	}
	if e != nil || checkpoint == nil {
		return ev, e
	}
	if len(s.changed) == 0 {
		return zero, ErrStack
	}
	wire, e := s.snapshotBytes(c.evidence)
	if e != nil {
		return zero, e
	}
	snapshot, e := stackJSON(wire)
	if e != nil {
		return zero, e
	}
	if e = s.markDeployment(owner); e != nil {
		return zero, e
	}
	e = s.SubmitImages(ctx, c.evidence, func(ctx context.Context) error {
		now, e := p.ReviewStackImages(ctx, r, nil)
		if e != nil {
			return e
		}
		if now.original != s.original || !reflect.DeepEqual(now.env, s.env) || !reflect.DeepEqual(now.labels, s.labels) {
			return ErrWorkloadChanged
		}
		fresh, e := now.captureConfiguration(ctx)
		if e != nil {
			return e
		}
		if !reflect.DeepEqual(fresh.live, c.live) || !reflect.DeepEqual(fresh.evidence, c.evidence) {
			return ErrWorkloadChanged
		}
		return checkpoint(ctx, ev, snapshot, deployplan.Object{"kind": "portainer_stack", "containers": fresh.containers})
	})
	return ev, e
}
