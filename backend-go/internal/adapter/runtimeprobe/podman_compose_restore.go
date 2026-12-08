package runtimeprobe

import (
	"context"
	"maps"
	"reflect"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
)

// The recorded current ID authorizes the slot; only the historical snapshot supplies the create spec and image.
type podmanRestoreSlot struct{ current, saved map[string]any }

func (g *composeRecovery) verifyPodmanReplica(ctx context.Context, o *dockerRecovery) (bool, error) {
	m := maps.Clone(g.native[text(o.ref["container_id"])].saved)
	m["container_id"] = o.created
	inspect, err := g.e.inspectContainer(ctx, map[string]any{"mode": "container", "container_id": o.created})
	if err != nil {
		return false, err
	}
	if err = checkPodmanUpdateMember(inspect, m, o.snap); err != nil {
		return false, err
	}
	image, err := g.e.containerImage(ctx, inspect)
	if err != nil {
		return false, err
	}
	live, err := g.e.podmanReplacementReview(ctx, inspect, image, o.snap)
	if err != nil {
		return false, err
	}
	return o.verifyLive(live, inspect)
}
func (e *Engine) restorePodmanReplica(ctx context.Context, current, saved, member, historical map[string]any, permit func(context.Context) error, record func(context.Context, string) error) (string, error) {
	if permit == nil || record == nil || member["container_id"] != current["container_id"] || historical["container_id"] != saved["container_id"] || current["container_id"] == saved["container_id"] || !nativeContainerID.MatchString(text(saved["pod_id"])) {
		return "", ErrWorkloadChanged
	}
	for _, k := range []string{"project", "service", "replica", "name", "markers"} {
		if !reflect.DeepEqual(member[k], historical[k]) {
			return "", ErrWorkloadChanged
		}
	}
	if member["marker_state"] != "managed" || checkPodmanUpdateMember(map[string]any{"Pod": saved["pod_id"], "Id": saved["container_id"], "Name": saved["container_name"], "Config": map[string]any{"Labels": obj(saved["create_config"])["labels"]}}, historical, saved) != nil {
		return "", ErrWorkloadChanged
	}
	before, err := e.inspectContainer(ctx, map[string]any{"mode": "container", "container_id": current["container_id"]})
	if err != nil {
		return "", err
	}
	if err = checkPodmanUpdateMember(before, member, current); err != nil {
		return "", err
	}
	if obj(before["State"])["Running"] != true {
		return "", ErrWorkloadChanged
	}
	iid, err := recovery.CapturedEngineImage(saved)
	if err != nil {
		return "", err
	}
	if _, err = e.localRecoveryImage(ctx, iid); err != nil {
		return "", err
	}
	body, err := e.podmanComposeCreate(ctx, current, saved, iid)
	if err != nil {
		return "", err
	}
	return e.cutoverPodman(ctx, current, saved, member, before, body, iid, permit, record)
}
