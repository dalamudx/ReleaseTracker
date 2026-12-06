package runtimeprobe

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"maps"
	"net/url"
	"slices"
	"strings"
)

// ReadStackAdmission reads the named Stack and native containers. A partial desired state can be reviewed, but it is never permission to submit a Stack PUT.
func ReadStackAdmission(ctx context.Context, m runtimeconn.Material, ref map[string]any, key []byte, bindings deployplan.BoundServices) (deployplan.Evidence, error) {
	var zero deployplan.Evidence
	p, e := NewPortainer(m)
	if e != nil {
		return zero, e
	}
	defer p.Close()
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
	s.patched = patch.patched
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
					parts := strings.Split(target, "/")
					for i, part := range parts {
						if part == "" || part == "." || part == ".." {
							return zero, ErrStack
						}
						parts[i] = url.PathEscape(part)
					}
					b, e := p.get(ctx, fmt.Sprintf("%s/%d/docker/images/%s/json", p.target, r.Endpoint, strings.Join(parts, "/")))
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
	return deployplan.StackAdmissionEvidence(m, ref, c.observed, c.desired, c.live, c.overrides, inventory, targets, markers, proofs, key)
}
