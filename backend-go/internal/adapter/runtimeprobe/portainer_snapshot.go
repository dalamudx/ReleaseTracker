package runtimeprobe

import (
	"context"
	"encoding/json"
	"reflect"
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

func (s StackReview) snapshotBytes(inventory StackEvidence) (json.RawMessage, error) {
	env := s.env
	if env == nil {
		env = []any{}
	}
	for _, row := range env {
		m := obj(row)
		_, name := m["name"].(string)
		_, value := m["value"].(string)
		if !name || !value {
			return nil, ErrStack
		}
	}
	var image any
	for _, v := range inventory.Services {
		if image != nil && image != v.Image {
			image = nil
			break
		}
		image = v.Image
	}
	return json.Marshal(map[string]any{"runtime_type": "portainer", "stack_type": "standalone", "project_name": s.ref.Name, "stack_name": s.ref.Name, "endpoint_id": s.ref.Endpoint, "stack_id": s.ref.ID, "stack_file": s.original, "env": env, "recovery_evidence": inventory, "image_at_capture": image})
}
