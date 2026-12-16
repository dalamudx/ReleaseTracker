package runtimeprobe

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
)

// CaptureRecoverySnapshot binds the original Compose bytes and environment to native image IDs. The private result is for snapshot storage, never task diagnostics.
func (p *Portainer) CaptureRecoverySnapshot(ctx context.Context, ref StackRef) (json.RawMessage, error) {
	s, e := p.ReviewStackImages(ctx, ref, nil)
	if e != nil {
		return nil, e
	}
	inventory, e := s.CaptureNative(ctx)
	if e != nil {
		return nil, e
	}
	now, e := p.ReviewStackImages(ctx, ref, nil)
	if e != nil {
		return nil, e
	}
	if now.original != s.original || !reflect.DeepEqual(now.env, s.env) {
		return nil, ErrWorkloadChanged
	}
	return s.snapshotBytes(inventory)
}

func validStackEnvironment(env []any) bool {
	for _, row := range env {
		m := obj(row)
		_, name := m["name"].(string)
		_, value := m["value"].(string)
		if !name || !value {
			return false
		}
	}
	return env != nil
}

func (current StackReview) savedStack(wire json.RawMessage, bound []string) (StackReview, StackEvidence, error) {
	var s struct {
		Replica  json.RawMessage `json:"replica_restore_secret"`
		Runtime  string          `json:"deployment_environment_type"`
		Kind     string          `json:"stack_type"`
		Endpoint int64           `json:"endpoint_id"`
		ID       int64           `json:"stack_id"`
		Name     string          `json:"stack_name"`
		File     string          `json:"stack_file"`
		Env      []any           `json:"env"`
		Evidence StackEvidence   `json:"recovery_evidence"`
	}
	var zero StackReview
	var empty StackEvidence
	if json.Unmarshal(wire, &s) != nil || s.Replica != nil || s.Runtime != "portainer" || s.Kind != "standalone" || current.ref != (StackRef{s.Endpoint, s.ID, s.Name}) || !validStackEnvironment(s.Env) || s.Evidence.Schema != 1 || strings.TrimSpace(s.Evidence.Engine) == "" {
		return zero, empty, ErrStack
	}
	// Missing or null healthcheck must not decode to evidence of a disabled probe.
	raw, err := stackJSON(wire)
	if err != nil {
		return zero, empty, err
	}
	rows := obj(obj(raw["recovery_evidence"])["services"])
	seen := map[string]bool{}
	for _, name := range bound {
		if seen[name] || name == "" {
			return zero, empty, ErrUnselectedStackPull
		}
		seen[name] = true
	}
	for _, file := range []string{current.original, s.File} {
		spec, err := stackServiceSpec(file)
		if err != nil {
			return zero, empty, err
		}
		if len(spec) != len(bound) || len(rows) != len(bound) {
			return zero, empty, ErrUnselectedStackPull
		}
		for name := range spec {
			if !seen[name] {
				return zero, empty, ErrUnselectedStackPull
			}
			if _, ok := obj(rows[name])["healthcheck"].(bool); !ok {
				return zero, empty, ErrStack
			}
		}
	}
	return StackReview{client: current.client, ref: current.ref, original: s.File, env: s.Env}, s.Evidence, nil
}
func (s StackReview) snapshotBytes(inventory StackEvidence) (json.RawMessage, error) {
	env := s.env
	if env == nil {
		env = []any{}
	}
	if !validStackEnvironment(env) {
		return nil, ErrStack
	}
	var image any
	for _, v := range inventory.Services {
		if image != nil && image != v.Image {
			image = nil
			break
		}
		image = v.Image
	}
	return json.Marshal(map[string]any{"deployment_environment_type": "portainer", "stack_type": "standalone", "project_name": s.ref.Name, "stack_name": s.ref.Name, "endpoint_id": s.ref.Endpoint, "stack_id": s.ref.ID, "stack_file": s.original, "env": env, "recovery_evidence": inventory, "image_at_capture": image})
}
