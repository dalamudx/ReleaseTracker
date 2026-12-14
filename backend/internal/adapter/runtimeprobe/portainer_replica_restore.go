package runtimeprobe

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"strconv"

	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
)

type replicaRecovery struct {
	stack                                       StackReview
	ref, snapshot, baseline, identity           recoveryObject
	service, declared, to, image, engine, peers string
	members                                     []restoreReplica
	pendingSlot                                 int
	review                                      recovery.Comparison
	attempted                                   bool
}
type restoreReplica struct {
	live, desired, body recoveryObject
	candidate           string
}

func (r *replicaRecovery) Close() error                    { return r.stack.client.Close() }
func (r *replicaRecovery) Comparison() recovery.Comparison { return r.review }
func (r *replicaRecovery) Baseline() recovery.Object       { return r.baseline }
func replicaState(v recoveryObject) recoveryObject {
	return recoveryObject{"id": v["Id"], "name": v["Name"], "image": v["Image"], "started": obj(v["State"])["StartedAt"], "running": obj(v["State"])["Running"], "config": v["Config"], "host": v["HostConfig"], "mounts": v["Mounts"], "networks": obj(v["NetworkSettings"])["Networks"]}
}
func replicaHash(v recoveryObject) (string, error) {
	b, e := json.Marshal(v)
	if e != nil {
		return "", ErrStack
	}
	return fmt.Sprintf("%x", sha256.Sum256(b)), nil
}

// Match the reviewed IDs to their exact Compose slots, never discover replacements by name.
func (s StackReview) recoveryMembers(ctx context.Context, service, declared, pin string, ids []string) (StackEvidence, []recoveryObject, string, error) {
	var none StackEvidence
	specs, e := stackServiceSpec(s.original)
	d, ok := specs[service]
	if e != nil || !ok || len(specs) < 2 || ids != nil && d.Replicas != len(ids) || d.Image != declared {
		return none, nil, "", ErrStack
	}
	d.Image = pin
	specs[service] = d
	raw := map[string][]byte{}
	inv, e := s.captureNativeSpec(ctx, nil, raw, specs)
	if e != nil {
		return none, nil, "", e
	}
	live := make([]recoveryObject, d.Replicas)
	peers := recoveryObject{}
	for cid, b := range raw {
		v, e := stackJSON(b)
		if e != nil {
			return none, nil, "", e
		}
		labels := obj(obj(v["Config"])["Labels"])
		if labels["com.docker.compose.service"] != service {
			peers[cid] = replicaState(v)
			continue
		}
		n, e := strconv.Atoi(text(labels["com.docker.compose.container-number"]))
		if e != nil || n < 1 || n > len(live) || strconv.Itoa(n) != labels["com.docker.compose.container-number"] || ids != nil && ids[n-1] != cid || live[n-1] != nil {
			return none, nil, "", ErrStack
		}
		live[n-1] = v
	}
	for _, v := range live {
		if v == nil {
			return none, nil, "", ErrStack
		}
	}
	if len(peers) == 0 {
		return none, nil, "", ErrStack
	}
	h, e := replicaHash(peers)
	return inv, live, h, e
}
func (p *Portainer) prepareReplicaRecovery(ctx context.Context, ref, snap recoveryObject) (*replicaRecovery, error) {
	point := obj(snap["replica_receipt"])
	intent := obj(point["replica_intent"])
	service, declared := text(intent["service"]), text(intent["declared_image"])
	if service == "" || declared == "" {
		return nil, recovery.ErrReview
	}
	s, err := p.ReviewStackImages(ctx, StackRef{portainerID(ref["endpoint_id"]), portainerID(ref["stack_id"]), text(ref["stack_name"])}, nil)
	if err != nil {
		return nil, err
	}
	if s.original != text(snap["stack_file"]) || !reflect.DeepEqual(s.env, snap["env"]) {
		return nil, ErrWorkloadChanged
	}
	inv, live, peers, from, err := s.currentReplicas(ctx, service, point)
	if err != nil {
		return nil, err
	}
	evidence := obj(snap["recovery_evidence"])
	saved := obj(obj(evidence["services"])[service])
	oldImage := text(saved["image_id"])
	olds := []any{snap["replica_restore_secret"]}
	if len(live) > 1 {
		olds = asReplicaList(snap["replica_restore_secret"])
	}
	if len(olds) != len(live) || inv.Engine != evidence["engine_id"] || evidence["schema"] != json.Number("1") || saved["replicas"] != json.Number(strconv.Itoa(len(live))) {
		return nil, ErrWorkloadChanged
	}
	to, err := p.replicaImagePin(ctx, declared, oldImage, text(snap["replica_pin"]))
	if err != nil {
		return nil, err
	}
	if saved["image"] != declared && saved["image"] != to {
		return nil, ErrStack
	}
	base, err := s.replicaSnapshot(inv, live, service, declared, from)
	if err != nil {
		return nil, err
	}
	r := &replicaRecovery{stack: s, ref: ref, snapshot: snap, service: service, declared: declared, to: to, image: oldImage, engine: inv.Engine, peers: peers, baseline: base}
	identity := recoveryObject{"engine": inv.Engine, "peers": peers}
	var fingerprints []any
	var targetOwner recoveryObject
	seen := map[string]bool{}
	for n, v := range live {
		old := obj(olds[n])
		labels := obj(obj(old["Config"])["Labels"])
		id := text(old["Id"])
		if seen[id] || old["Image"] != oldImage || labels["com.docker.compose.project"] != ref["stack_name"] || labels["com.docker.compose.service"] != service || obj(old["Config"])["Image"] != saved["image"] || v["Name"] != old["Name"] {
			return nil, ErrWorkloadChanged
		}
		seen[id] = true
		owner, e := replicaOwner(old)
		if e != nil || n > 0 && !reflect.DeepEqual(owner, targetOwner) {
			return nil, ErrStack
		}
		targetOwner = owner
		// Compare the exact ownership transition and any new, image-provided environment keys.
		deployed, e := restoreReplicaBody(old, n+1, text(obj(v["Config"])["Image"]), text(v["Image"]))
		if e != nil {
			return nil, e
		}
		current := obj(point["owner"])
		for _, k := range replicaOwnerKeys {
			if len(current) == 0 {
				delete(obj(deployed["Labels"]), k)
			} else if len(owner) > 0 && k != "releasetracker.io/deployment-id" && owner[k] != current[k] {
				return nil, ErrWorkloadChanged
			} else {
				obj(deployed["Labels"])[k] = current[k]
			}
		}
		observed := v
		if !reflect.DeepEqual(deployed["Env"], obj(v["Config"])["Env"]) {
			// A reverse recovery can have the newer image on either side. Only fill missing keys.
			observed = maps.Clone(v)
			cfg := maps.Clone(obj(v["Config"]))
			observed["Config"] = cfg
			shorter, iid := deployed, text(v["Image"])
			if len(asReplicaList(deployed["Env"])) > len(asReplicaList(cfg["Env"])) {
				shorter, iid = cfg, oldImage
			}
			img, err := p.inspectReplicaImage(ctx, iid)
			if err != nil || img.ID != iid || mergeImageEnv(shorter, img.Config) != nil {
				return nil, recovery.ErrReview
			}
		}
		if checkReplicaConfig(old, observed, deployed, text(v["Image"])) != nil {
			return nil, recovery.ErrReview
		}
		body, e := restoreReplicaBody(old, n+1, to, oldImage)
		if e != nil {
			return nil, e
		}
		r.members = append(r.members, restoreReplica{live: v, desired: old, body: body})
		hash, e := replicaHash(replicaState(v))
		if e != nil {
			return nil, e
		}
		fingerprints = append(fingerprints, recoveryObject{"id": v["Id"], "live": hash})
	}
	// This records the intended state, not authority: only a verified task may supply the new IDs.
	next := recoveryObject{"service": service, "engine_id": inv.Engine, "declared_image": declared, "approved_image": to}
	if len(live) == 1 {
		next["replica"], next["previous_container_id"], next["previous_image_id"] = "1", live[0]["Id"], live[0]["Image"]
	} else {
		next["members"] = obj(obj(base["replica_origin"])["replica_intent"])["members"]
	}
	base["replica_successor"] = recoveryObject{"replica_intent": next, "owner": targetOwner, "image_id": oldImage}
	identity["members"] = fingerprints
	r.identity = identity
	r.review = recovery.NewReplicaComparison(ref, service, identity, from, to)
	return r, nil
}

// Expose a receipt only between create and permission to stop the previous member.
func (r *replicaRecovery) ReplicaCandidate() (int, string) {
	if r.pendingSlot == 0 {
		return 0, ""
	}
	return r.pendingSlot, r.members[r.pendingSlot-1].candidate
}
func (r *replicaRecovery) Submit(ctx context.Context, permit func(context.Context) error) error {
	if r.attempted || permit == nil {
		return ErrStack
	}
	r.attempted = true
	n, e := r.stack.client.prepareReplicaRecovery(ctx, r.ref, r.snapshot)
	if e != nil {
		return e
	}
	if !reflect.DeepEqual(n.identity, r.identity) || n.to != r.to {
		return ErrWorkloadChanged
	}
	for j, m := range n.members {
		if j > 0 {
			again, e := r.stack.client.ReviewStackImages(ctx, r.stack.ref, nil)
			if e != nil {
				return e
			}
			if again.original != r.stack.original || !reflect.DeepEqual(again.env, r.stack.env) {
				return ErrWorkloadChanged
			}
		}
		e = n.stack.replaceReplica(ctx, m.live, m.desired, m.body, n.image, n.engine, permit, func(ctx context.Context, id string) error {
			r.members[j].candidate = id
			r.pendingSlot = j + 1
			e := permit(ctx)
			r.pendingSlot = 0
			return e
		})
		if e != nil {
			return e
		}
	}
	return nil
}
func (r *replicaRecovery) Verify(ctx context.Context, _ recovery.Object) (bool, error) {
	ids := make([]string, len(r.members))
	for j, m := range r.members {
		if !r.attempted || m.candidate == "" {
			return false, ErrStack
		}
		ids[j] = m.candidate
	}
	s, e := r.stack.client.ReviewStackImages(ctx, r.stack.ref, nil)
	if e != nil {
		return false, e
	}
	if s.original != r.stack.original || !reflect.DeepEqual(s.env, r.stack.env) {
		return false, ErrWorkloadChanged
	}
	inv, live, h, e := s.recoveryMembers(ctx, r.service, r.declared, r.to, ids)
	if e != nil {
		return false, e
	}
	if inv.Engine != r.engine || h != r.peers {
		return false, ErrWorkloadChanged
	}
	if _, e := s.client.replicaImagePin(ctx, r.declared, r.image, r.to); e != nil {
		return false, e
	}
	for n, v := range live {
		m := r.members[n]
		if v["Name"] != m.desired["Name"] || checkReplicaConfig(m.desired, v, m.body, r.image) != nil {
			return false, ErrWorkloadChanged
		}
		state := obj(v["State"])
		if state["Running"] != true || state["Paused"] == true || state["Restarting"] == true || state["Dead"] == true || inv.Services[r.service].Healthcheck && obj(state["Health"])["Status"] != "healthy" {
			return false, nil
		}
	}
	return true, nil
}
