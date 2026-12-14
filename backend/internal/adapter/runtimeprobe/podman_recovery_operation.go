package runtimeprobe

import (
	"context"
	"maps"
	"reflect"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend/domain/runtimeconn"
)

// Podman uses the recorded member rather than the runtime's per-request daemon ID.
type podmanRecovery struct {
	dockerRecovery
	member, restored map[string]any
	before           map[string]any
	pending          string
}

func PreparePodmanRecovery(ctx context.Context, m runtimeconn.Material, ref, snap, member recovery.Object) (recovery.Prepared, error) {
	if m.Kind == "podman" && ref["mode"] == "docker_compose" {
		rows, _ := member["members"].([]map[string]any)
		if len(rows) == 0 {
			return nil, ErrResponse
		}
		e, err := NewEngine(m)
		if err != nil {
			return nil, err
		}
		op, err := e.prepareComposeRecovery(ctx, ref, snap, "podman", rows)
		if err != nil {
			e.Close()
			return nil, err
		}
		return op, nil
	}
	if m.Kind != "podman" || member == nil {
		return nil, ErrResponse
	}
	if msg, err := recovery.EngineReviewMetadata("podman", ref, snap); err != nil || msg != "" {
		return nil, ErrResponse
	}
	e, err := NewEngine(m)
	if err != nil {
		return nil, err
	}
	o := &podmanRecovery{dockerRecovery: dockerRecovery{e: e, ref: ref, snap: snap}, member: member}
	o.base, o.body, err = o.prepare(ctx)
	if err == nil {
		err = e.checkCapturedImage(ctx, o.base)
	}
	if err == nil {
		o.comp, err = recovery.CompareEngineContainer(o.base, snap)
	}
	if err != nil {
		e.Close()
		return nil, err
	}
	return o, nil
}

func (o *podmanRecovery) prepare(ctx context.Context) (map[string]any, map[string]any, error) {
	inspect, id, err := o.e.podmanRecoveryPreflight(ctx, o.ref, o.snap, o.member)
	if err != nil {
		return nil, nil, err
	}
	image, err := o.e.containerImage(ctx, inspect)
	if err != nil {
		return nil, nil, err
	}
	base, err := engineReviewSnapshot("podman", inspect, image, nil)
	if err != nil {
		return nil, nil, err
	}
	body, err := o.e.podmanReplacementBody(ctx, base, o.snap, id)
	if err != nil {
		return nil, nil, err
	}
	if body["name"] != o.member["name"] {
		return nil, nil, ErrResponse
	}
	historical, _ := obj(o.snap["podman_target_lineage"])["members"].([]any)
	if len(historical) != 1 {
		return nil, nil, ErrResponse
	}
	old := obj(historical[0])
	if !reflect.DeepEqual(old["markers"], o.member["markers"]) || old["container_id"] != o.snap["container_id"] || checkPodmanMember(map[string]any{"Config": map[string]any{"Labels": body["labels"]}, "Id": o.snap["container_id"], "Name": body["name"]}, old) != nil {
		return nil, nil, ErrResponse
	}
	o.restored = maps.Clone(old)
	o.before = inspect
	return base, body, nil
}

func (e *Engine) podmanReplacementBody(ctx context.Context, current, snap map[string]any, id string) (map[string]any, error) {
	// Do not acquire another container's port or silently drop an existing binding.
	if !reflect.DeepEqual(obj(snap["create_config"])["ports"], obj(current["create_config"])["ports"]) {
		return nil, ErrWorkloadChanged
	}
	var info struct {
		Host struct{ CgroupVersion string }
	}
	if err := e.getJSON(ctx, strings.TrimSuffix(e.target, "/version")+"/info", &info); err != nil {
		return nil, err
	}
	projected, err := recovery.ProjectEngineContainer(snap)
	if err != nil {
		return nil, err
	}
	network := obj(projected["networks"])
	endpoints := obj(network["endpoints"])
	mode := text(network["network_mode"])
	if obj(snap["network_config"])["dropped_empty_network_count"] != nil || mode != text(obj(snap["create_config"])["network_mode"]) {
		return nil, ErrResponse
	}
	cfg := obj(snap["create_config"])
	binds, err := podmanComposeBinds(cfg, obj(current["create_config"]))
	if err != nil {
		return nil, err
	}
	if len(binds) != 0 {
		snap = maps.Clone(snap)
		cfg = maps.Clone(cfg)
		delete(cfg, "mounts")
		snap["create_config"] = cfg
	}
	body, err := podmanRecoveryBody(snap, id, info.Host.CgroupVersion)
	if err != nil {
		return nil, err
	}
	if len(binds) != 0 {
		body["mounts"] = binds
	}
	if mode == "bridge" {
		bridge, err := e.podmanBridges(ctx, current, snap, endpoints)
		if err != nil {
			return nil, err
		}
		maps.Copy(body, bridge)
	} else {
		for name, options := range endpoints {
			if name != mode || mode != "none" && mode != "host" || !reflect.DeepEqual(options, map[string]any{}) {
				return nil, ErrResponse
			}
		}
	}
	volumes, _ := body["volumes"].([]any)
	for _, v := range volumes {
		name := text(obj(v)["Name"])
		var vol struct{ Name string }
		if err = e.getJSON(ctx, strings.TrimSuffix(e.target, "/version")+"/volumes/"+name+"/json", &vol); err != nil {
			return nil, err
		}
		if vol.Name != name {
			return nil, ErrWorkloadChanged
		}
	}
	return body, nil
}
func (o *podmanRecovery) ReplicaCandidate() (int, string) {
	if o.pending == "" {
		return 0, ""
	}
	return 1, o.pending
}
func (o *podmanRecovery) Submit(ctx context.Context, permit func(context.Context) error) error {
	if o.attempted || permit == nil {
		return ErrSubmissionUnknown
	}
	o.attempted = true
	base, body, err := o.prepare(ctx)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(o.base, base) || !reflect.DeepEqual(o.body, body) {
		return recovery.ErrReview
	}
	id, err := o.e.cutoverPodman(ctx, base, o.snap, o.member, o.before, body, text(body["image"]), permit, func(ctx context.Context, id string) error {
		o.pending = id
		defer func() { o.pending = "" }()
		return permit(ctx)
	})
	if err != nil {
		return err
	}
	o.created, o.restored["container_id"] = id, id
	return nil
}

func (o *podmanRecovery) Verify(ctx context.Context, _ recovery.Object) (bool, error) {
	if !nativeContainerID.MatchString(o.created) {
		return false, ErrResponse
	}
	inspect, err := o.e.inspectContainer(ctx, map[string]any{"mode": "container", "container_id": o.created})
	if err != nil {
		return false, err
	}
	if err = checkPodmanMember(inspect, o.restored); err != nil {
		return false, err
	}
	image, err := o.e.containerImage(ctx, inspect)
	if err != nil {
		return false, err
	}
	live, err := engineReviewSnapshot("podman", inspect, image, nil)
	if err != nil {
		return false, err
	}
	return o.verifyLive(live, inspect)
}
