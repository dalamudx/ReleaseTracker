package runtimeprobe

import (
	"context"
	"encoding/json"
	"maps"
	"reflect"
	"slices"

	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend/domain/runtimeconn"
)

type stackRecovery struct {
	current, saved StackReview
	live, original StackEvidence
	base           recovery.Object
	review         recovery.Comparison
	attempted      bool
}

func PrepareStackRecovery(ctx context.Context, m runtimeconn.Material, ref, snapshot recovery.Object) (recovery.Prepared, error) {
	if m.Kind != "portainer" || !recovery.SameStackTarget(ref, snapshot) {
		return nil, ErrStack
	}
	p, err := NewPortainer(m)
	if err != nil {
		return nil, err
	}
	if snapshot["stack_type"] == "standalone_replica" {
		op, e := p.prepareReplicaRecovery(ctx, ref, snapshot)
		if e != nil {
			p.Close()
			return nil, e
		}
		return op, nil
	}
	op, err := p.prepareStackRecovery(ctx, ref, snapshot)
	if err != nil {
		p.Close()
		return nil, err
	}
	return op, nil
}

func (p *Portainer) prepareStackRecovery(ctx context.Context, ref, snapshot recovery.Object) (*stackRecovery, error) {
	r := StackRef{portainerID(ref["endpoint_id"]), portainerID(ref["stack_id"]), text(ref["stack_name"])}
	s, err := p.ReviewStackImages(ctx, r, nil)
	if err != nil {
		return nil, err
	}
	live, err := s.CaptureNative(ctx)
	if err != nil {
		return nil, err
	}
	wire, err := json.Marshal(snapshot)
	if err != nil {
		return nil, ErrStack
	}
	saved, original, err := s.savedStack(wire, slices.Sorted(maps.Keys(live.Services)))
	if err != nil || original.Engine != live.Engine {
		return nil, ErrStack
	}
	if err = saved.VerifyLocalImages(ctx, original); err != nil {
		return nil, err
	}
	after, err := p.ReviewStackImages(ctx, r, nil)
	if err != nil || after.original != s.original || !reflect.DeepEqual(after.env, s.env) {
		return nil, ErrWorkloadChanged
	}
	current, err := stackDocument(s.original)
	if err != nil {
		return nil, err
	}
	desired, err := stackDocument(saved.original)
	if err != nil {
		return nil, err
	}
	raw, err := s.snapshotBytes(live)
	if err != nil {
		return nil, err
	}
	base, err := stackJSON(raw)
	if err != nil {
		return nil, err
	}
	comparison := recovery.NewNativeStackComparison(ref, recovery.Object{"compose": current, "env": base["env"]}, recovery.Object{"compose": desired, "env": saved.env}, obj(base["recovery_evidence"]))
	return &stackRecovery{current: s, saved: saved, live: live, original: original, base: base, review: comparison}, nil
}

func (o *stackRecovery) Close() error                    { return o.current.client.Close() }
func (o *stackRecovery) Comparison() recovery.Comparison { return o.review }
func (o *stackRecovery) Baseline() recovery.Object       { return o.base }
func (o *stackRecovery) Submit(ctx context.Context, permit func(context.Context) error) error {
	if permit == nil || o.attempted {
		return ErrStack
	}
	o.attempted = true
	return o.current.restoreSaved(ctx, o.saved, o.live, o.original, permit)
}
func (o *stackRecovery) Verify(ctx context.Context, _ recovery.Object) (bool, error) {
	if !o.attempted {
		return false, ErrStack
	}
	err := o.saved.WaitRestored(ctx, o.original)
	return err == nil, err
}
