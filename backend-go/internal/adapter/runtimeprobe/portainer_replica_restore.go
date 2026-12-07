package runtimeprobe

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"strconv"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
)

type replicaRecovery struct {
	stack                             StackReview
	ref, snapshot, baseline, identity recoveryObject
	service, to, image, engine, peers string
	members                           []restoreReplica
	pendingSlot                       int
	review                            recovery.Comparison
	attempted                         bool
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
	if e != nil || !ok || len(specs) < 2 || d.Replicas != len(ids) || d.Image != declared {
		return none, nil, "", ErrStack
	}
	d.Image = pin
	specs[service] = d
	raw := map[string][]byte{}
	inv, e := s.captureNativeSpec(ctx, nil, raw, specs)
	if e != nil {
		return none, nil, "", e
	}
	live := make([]recoveryObject, len(ids))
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
		if e != nil || n < 1 || n > len(ids) || ids[n-1] != cid || live[n-1] != nil {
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
	sub := obj(snap["replica_receipt"])
	if sub == nil {
		return nil, recovery.ErrReview
	}
	i := obj(sub["replica_intent"])
	service, declared, from := text(i["service"]), text(i["declared_image"]), text(i["approved_image"])
	slots, olds, receipts := []any{i}, []any{snap["replica_restore_secret"]}, []any{sub["candidate_id"]}
	if v, ok := i["members"]; ok {
		slots, _ = v.([]any)
		olds, _ = snap["replica_restore_secret"].([]any)
		receipts, _ = sub["candidate_ids"].([]any)
		if len(slots) < 2 {
			return nil, ErrStack
		}
	}
	if len(slots) != len(olds) || len(slots) != len(receipts) {
		return nil, ErrStack
	}
	oldImage := text(obj(olds[0])["Image"])
	if !pinnedDigest.MatchString(oldImage) {
		return nil, ErrStack
	}
	ids := make([]string, len(slots))
	seen := map[string]bool{}
	for n, v := range slots {
		slot, old := obj(v), obj(olds[n])
		id, cid := text(old["Id"]), text(receipts[n])
		if !nativeContainerID.MatchString(id) || !nativeContainerID.MatchString(cid) || id == cid || seen[id] || seen[cid] || id != slot["previous_container_id"] || old["Image"] != oldImage || slot["previous_image_id"] != oldImage || slot["replica"] != strconv.Itoa(n+1) {
			return nil, ErrStack
		}
		seen[id], seen[cid] = true, true
		ids[n] = cid
	}
	s, e := p.ReviewStackImages(ctx, StackRef{portainerID(ref["endpoint_id"]), portainerID(ref["stack_id"]), text(ref["stack_name"])}, nil)
	if e != nil {
		return nil, e
	}
	if s.original != text(snap["stack_file"]) || !reflect.DeepEqual(s.env, snap["env"]) {
		return nil, ErrWorkloadChanged
	}
	repo, digest, ok := strings.Cut(from, "@")
	if !ok || !pinnedDigest.MatchString(digest) || repo != imageRepository(declared) {
		return nil, ErrStack
	}
	inv, live, peers, e := s.recoveryMembers(ctx, service, declared, from, ids)
	if e != nil {
		return nil, e
	}
	if inv.Engine != i["engine_id"] || inv.Engine != obj(snap["recovery_evidence"])["engine_id"] {
		return nil, ErrWorkloadChanged
	}
	readImage := func(ref string) (deployplan.SSHImageRecord, error) {
		var img deployplan.SSHImageRecord
		path, e := p.imageInspectPath(ref)
		if e != nil {
			return img, e
		}
		b, e := p.get(ctx, path)
		if e != nil {
			return img, e
		}
		if json.Unmarshal(b, &img) != nil || !pinnedDigest.MatchString(img.ID) {
			return img, ErrStack
		}
		return img, nil
	}
	cur, e := readImage(from)
	if e != nil || cur.ID != inv.Services[service].ImageID || !cur.HasRepositoryDigest(from, digest) {
		return nil, ErrWorkloadChanged
	}
	img, e := readImage(oldImage)
	if e != nil || img.ID != oldImage {
		return nil, ErrStack
	}
	to := ""
	for _, pin := range img.RepoDigests {
		name, d, ok := strings.Cut(pin, "@")
		if name == repo && ok && pinnedDigest.MatchString(d) && (to == "" || pin < to) {
			to = pin
		}
	}
	if to == "" {
		return nil, ErrStack
	}
	resolved, e := readImage(to)
	if e != nil || resolved.ID != oldImage {
		return nil, ErrWorkloadChanged
	}
	owner := map[string]string{}
	for _, k := range []string{"managed-by", "target-id", "schema", "deployment-id"} {
		k = "releasetracker.io/" + k
		owner[k] = text(obj(sub["owner"])[k])
		if owner[k] == "" {
			return nil, ErrWorkloadChanged
		}
	}
	r := &replicaRecovery{stack: s, ref: ref, snapshot: snap, service: service, to: to, image: oldImage, engine: inv.Engine, peers: peers, baseline: maps.Clone(snap)}
	identity := recoveryObject{"engine": inv.Engine, "peers": peers}
	var fingerprints []any
	for n, v := range live {
		old := obj(olds[n])
		labels := obj(obj(old["Config"])["Labels"])
		if labels["com.docker.compose.project"] != ref["stack_name"] || labels["com.docker.compose.service"] != service || obj(old["Config"])["Image"] != declared || v["Name"] != old["Name"] || v["Image"] != cur.ID || obj(v["State"])["Running"] != true {
			return nil, ErrWorkloadChanged
		}
		for k, value := range owner {
			if obj(obj(v["Config"])["Labels"])[k] != value {
				return nil, ErrWorkloadChanged
			}
		}
		// The preview shows an image change, not permission to overwrite other runtime edits.
		deployed, e := replicaBody(old, n+1, from, cur.ID, owner)
		if e != nil || checkReplicaConfig(old, v, deployed, cur.ID) != nil {
			return nil, recovery.ErrReview
		}
		body, e := replicaBody(old, n+1, to, oldImage, owner)
		if e != nil {
			return nil, e
		}
		body["Labels"] = maps.Clone(labels)
		r.members = append(r.members, restoreReplica{live: v, desired: old, body: body})
		hash, e := replicaHash(replicaState(v))
		if e != nil {
			return nil, e
		}
		fingerprints = append(fingerprints, recoveryObject{"id": ids[n], "live": hash})
	}
	if len(live) == 1 {
		maps.Copy(identity, obj(fingerprints[0]))
		r.baseline["replica_restore_secret"] = live[0]
	} else {
		identity["members"] = fingerprints
		current := make([]any, len(live))
		for n, v := range live {
			current[n] = v
		}
		r.baseline["replica_restore_secret"] = current
	}
	delete(r.baseline, "replica_receipt")
	raw, e := json.Marshal(inv)
	if e != nil {
		return nil, e
	}
	r.baseline["recovery_evidence"], e = stackJSON(raw)
	if e != nil {
		return nil, e
	}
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
	inv, live, h, e := s.recoveryMembers(ctx, r.service, text(obj(r.members[0].desired["Config"])["Image"]), r.to, ids)
	if e != nil {
		return false, e
	}
	if inv.Engine != r.engine || h != r.peers {
		return false, ErrWorkloadChanged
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
