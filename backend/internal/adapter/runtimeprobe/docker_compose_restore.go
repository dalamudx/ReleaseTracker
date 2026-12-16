package runtimeprobe

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"reflect"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
)

type composeRecovery struct {
	e                           *Engine
	ref, baseline, saved, peers map[string]any
	comp                        recovery.Comparison
	native                      map[string]podmanRestoreSlot
	ops                         []*dockerRecovery
	attempted                   bool
	slot                        int
	cid                         string
}

func (g *composeRecovery) Baseline() recovery.Object       { return g.baseline }
func (g *composeRecovery) Comparison() recovery.Comparison { return g.comp }
func (g *composeRecovery) Close() error                    { return g.e.Close() }
func (g *composeRecovery) ReplicaCandidate() (int, string) { return g.slot, g.cid }
func (g *composeRecovery) RestoredReplicaIDs() []string {
	ids := make([]string, len(g.ops))
	for i, o := range g.ops {
		ids[i] = o.created
	}
	return ids
}

func (e *Engine) prepareComposeRecovery(ctx context.Context, ref, snap map[string]any, kind string, current []map[string]any) (*composeRecovery, error) {
	point := obj(ref["compose_receipt"])
	members, _ := point["members"].([]any)
	if recovery.ValidateEngineCompose(kind, ref, snap) != "" || len(members) == 0 || point["project"] != ref["project"] || kind == "docker" && point["engine_id"] != obj(snap["engine_identity"])["daemon_id"] {
		return nil, recovery.ErrReview
	}
	live, err := e.composeReview(ctx, ref)
	if err != nil {
		return nil, err
	}
	if !reflect.DeepEqual(live["engine_identity"], snap["engine_identity"]) {
		return nil, ErrWorkloadChanged
	}
	g := &composeRecovery{e: e, ref: ref, baseline: maps.Clone(live), saved: snap, peers: map[string]any{}}
	g.comp, err = recovery.CompareEngineCompose(kind, live, snap)
	if kind == "podman" && !g.comp.MatchesPodmanGroup(current) {
		return nil, ErrWorkloadChanged
	}
	if err != nil {
		return nil, err
	}
	completeComposeSnapshot(g.baseline, ref)
	for _, raw := range live["snapshots"].([]any) {
		row := obj(raw)
		g.peers[text(row["container_id"])] = row
	}
	historical := map[string]any{}
	for _, raw := range snap["snapshots"].([]any) {
		row := obj(raw)
		if !reflect.DeepEqual(row["engine_identity"], live["engine_identity"]) {
			return nil, ErrWorkloadChanged
		}
		historical[text(row["container_id"])] = row
	}
	for _, raw := range members {
		m := obj(raw)
		old, cid := text(m["previous_id"]), text(m["candidate_id"])
		saved, now := obj(historical[old]), obj(g.peers[cid])
		if !nativeContainerID.MatchString(cid) || !nativeContainerID.MatchString(old) || saved == nil || now == nil {
			return nil, ErrWorkloadChanged
		}
		for _, row := range []map[string]any{saved, now} {
			if row["container_name"] != m["name"] || row["compose_project"] != ref["project"] || row["compose_service"] != m["service"] || obj(obj(row["create_config"])["labels"])["com.docker.compose.container-number"] != m["replica"] {
				return nil, ErrWorkloadChanged
			}
		}
		if err := e.checkCapturedImage(ctx, now); err != nil {
			return nil, err
		}
		base := maps.Clone(now)
		delete(base, "compose_project")
		delete(base, "compose_service")
		if deployment := obj(m["deployment"]); deployment != nil {
			if deployment["candidate_id"] != cid || deployment["name"] != m["name"] || deployment["engine_id"] != point["engine_id"] {
				return nil, ErrWorkloadChanged
			}
			if kind == "podman" {
				_, err = e.readPodmanReplacement(ctx, deployment, text(m["pod_id"]))
			} else {
				_, err = e.readDockerReplacement(ctx, deployment)
			}
			if err != nil {
				return nil, err
			}
		} else {
			// A manual capture or verified recovery has a local image ID, not a deployment tag.
			image, err := recovery.CapturedEngineImage(now)
			if err != nil || image != m["image_id"] {
				return nil, ErrWorkloadChanged
			}
		}
		if kind == "podman" {
			if now["pod_id"] != m["pod_id"] {
				return nil, ErrWorkloadChanged
			}
			slot := podmanRestoreSlot{}
			for _, m := range current {
				if m["container_id"] == cid {
					slot.current = m
				}
			}
			hist, _ := obj(snap["podman_target_lineage"])["members"].([]any)
			for _, v := range hist {
				if obj(v)["container_id"] == old {
					slot.saved = obj(v)
				}
			}
			iid, err := recovery.CapturedEngineImage(saved)
			if err != nil {
				return nil, err
			}
			if _, err = e.localRecoveryImage(ctx, iid); err != nil {
				return nil, err
			}
			if _, err = e.podmanComposeCreate(ctx, base, saved, iid); err != nil {
				return nil, fmt.Errorf("native replica restore spec: %w", err)
			}
			if g.native == nil {
				g.native = map[string]podmanRestoreSlot{}
			}
			g.native[cid] = slot
			g.ops = append(g.ops, &dockerRecovery{e: e, ref: map[string]any{"container_id": cid}, snap: saved, base: base})
		} else {
			r := map[string]any{"mode": "container", "container_id": cid, "container_name": m["name"]}
			body, err := e.dockerRecoveryCreate(ctx, r, saved, cid)
			if err != nil {
				return nil, err
			}
			g.ops = append(g.ops, &dockerRecovery{e: e, ref: r, snap: saved, base: base, body: body})
		}
		delete(historical, old)
		delete(g.peers, cid)
	}
	// A historical unbound member is evidence, never a write target. Do not confirm a diff we cannot restore.
	if len(historical) != len(g.peers) {
		return nil, ErrWorkloadChanged
	}
	for id, row := range historical {
		if !reflect.DeepEqual(row, g.peers[id]) {
			return nil, ErrWorkloadChanged
		}
	}
	again, err := e.composeReview(ctx, ref)
	if err != nil {
		return nil, err
	}
	if !reflect.DeepEqual(again, live) {
		return nil, ErrWorkloadChanged
	}
	return g, nil
}

func (g *composeRecovery) Submit(ctx context.Context, permit func(context.Context) error) error {
	if g.attempted || permit == nil {
		return ErrSubmissionUnknown
	}
	g.attempted = true
	fresh, err := g.e.composeReview(ctx, g.ref)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(fresh["snapshots"], g.baseline["snapshots"]) || !reflect.DeepEqual(fresh["engine_identity"], g.baseline["engine_identity"]) {
		return ErrWorkloadChanged
	}
	for i, o := range g.ops {
		if g.native != nil {
			s := g.native[text(o.ref["container_id"])]
			id, err := g.e.restorePodmanReplica(ctx, o.base, o.snap, s.current, s.saved, permit, func(ctx context.Context, id string) error {
				g.slot, g.cid = i+1, id
				defer func() { g.slot, g.cid = 0, "" }()
				return permit(ctx)
			})
			if err != nil {
				return err
			}
			o.created = id
			continue
		}
		if err := g.restoreMember(ctx, i+1, o, permit); err != nil {
			return err
		}
	}
	return nil
}
func (g *composeRecovery) restoreMember(ctx context.Context, slot int, o *dockerRecovery, permit func(context.Context) error) error {
	old, name := text(o.ref["container_id"]), text(o.ref["container_name"])
	body, err := o.e.dockerRecoveryCreate(ctx, o.ref, o.snap, old)
	if err != nil || !reflect.DeepEqual(body, o.body) {
		return ErrWorkloadChanged
	}
	extra := splitDockerEndpoints(body)
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	res, err := o.write(ctx, permit, "POST", "/containers/create?name=rt-restore-"+old, raw, 201)
	if err != nil {
		return err
	}
	var reply struct {
		ID string `json:"Id"`
	}
	if json.Unmarshal(res, &reply) != nil || !nativeContainerID.MatchString(reply.ID) || reply.ID == old {
		return ErrSubmissionUnknown
	}
	o.created = reply.ID
	g.slot, g.cid = slot, o.created
	err = permit(ctx)
	g.slot, g.cid = 0, ""
	if err != nil {
		return err
	}
	stageRef := map[string]any{"mode": "container", "container_id": o.created, "container_name": "rt-restore-" + old}
	c, err := o.e.inspectDockerRecovery(ctx, stageRef, map[string]any{"container_id": o.created, "engine_identity": o.snap["engine_identity"], "deployment_environment_type": "docker"})
	if err != nil {
		return err
	}
	if c["Image"] != body["Image"] || obj(c["State"])["Status"] != "created" {
		return ErrWorkloadChanged
	}
	stage, err := engineReviewSnapshot("docker", c, text(o.snap["image"]), obj(o.snap["engine_identity"]))
	if err != nil {
		return err
	}
	cfg := obj(stage["create_config"])
	cfg["name"] = name
	if !reflect.DeepEqual(cfg, o.snap["create_config"]) {
		return ErrWorkloadChanged
	}
	current, err := o.e.dockerRecoveryBaseline(ctx, o.ref, o.snap)
	if err != nil || !reflect.DeepEqual(current, o.base) {
		return ErrWorkloadChanged
	}
	for _, step := range []string{old + "/stop", old + "/rename?name=rt-retired-" + old, o.created + "/rename?name=" + url.QueryEscape(name)} {
		if _, err := o.write(ctx, permit, "POST", "/containers/"+step, nil, 204); err != nil {
			return err
		}
	}
	if err := connectDockerEndpoints(o.created, extra, func(method, path string, b []byte, status int) ([]byte, error) {
		return o.write(ctx, permit, method, path, b, status)
	}); err != nil {
		return err
	}
	if _, err = o.write(ctx, permit, "POST", "/containers/"+o.created+"/start", nil, 204); err != nil {
		return err
	}
	// Keep the retired container until the restored member passes its health and restart checks.
	for {
		ready, err := o.Verify(ctx, nil)
		if err != nil {
			return err
		}
		if ready {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	_, err = o.write(ctx, permit, "DELETE", "/containers/"+old, nil, 204)
	return err
}
func (g *composeRecovery) Verify(ctx context.Context, _ recovery.Object) (bool, error) {
	live, err := g.e.composeReview(ctx, g.ref)
	if err != nil {
		return false, err
	}
	if !reflect.DeepEqual(live["engine_identity"], g.saved["engine_identity"]) {
		return false, ErrWorkloadChanged
	}
	byID := map[string]any{}
	for _, raw := range live["snapshots"].([]any) {
		byID[text(obj(raw)["container_id"])] = raw
	}
	ready := true
	for _, o := range g.ops {
		if byID[o.created] == nil {
			return false, ErrWorkloadChanged
		}
		delete(byID, o.created)
		var ok bool
		var err error
		if g.native != nil {
			ok, err = g.verifyPodmanReplica(ctx, o)
		} else {
			ok, err = o.Verify(ctx, nil)
		}
		if err != nil {
			return false, err
		}
		ready = ready && ok
	}
	if !reflect.DeepEqual(byID, g.peers) {
		return false, ErrWorkloadChanged
	}
	return ready, nil
}
