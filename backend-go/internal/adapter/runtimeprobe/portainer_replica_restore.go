package runtimeprobe

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
	"maps"
	"reflect"
	"strings"
)

type replicaRecovery struct {
	stack                                                  StackReview
	ref, snapshot, live, desired, body, baseline, identity recoveryObject
	service, to, image, engine, candidate, peers           string
	review                                                 recovery.Comparison
	attempted                                              bool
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
func (s StackReview) recoveryMember(ctx context.Context, service, pin, id string) (StackEvidence, recoveryObject, string, error) {
	var none StackEvidence
	specs, e := stackServiceSpec(s.original)
	d, ok := specs[service]
	if e != nil || !ok || len(specs) < 2 || d.Replicas != 1 || !nativeContainerID.MatchString(id) {
		return none, nil, "", ErrStack
	}
	d.Image = pin
	specs[service] = d
	raw := map[string][]byte{}
	inv, e := s.captureNativeSpec(ctx, nil, raw, specs)
	if e != nil {
		return none, nil, "", e
	}
	var live recoveryObject
	peers := recoveryObject{}
	for cid, b := range raw {
		v, e := stackJSON(b)
		if e != nil {
			return none, nil, "", e
		}
		if cid == id {
			labels := obj(obj(v["Config"])["Labels"])
			if labels["com.docker.compose.service"] != service || labels["com.docker.compose.container-number"] != "1" {
				return none, nil, "", ErrStack
			}
			live = v
		} else {
			peers[cid] = replicaState(v)
		}
	}
	if live == nil || len(peers) == 0 {
		return none, nil, "", ErrStack
	}
	hash, e := replicaHash(peers)
	return inv, live, hash, e
}
func (p *Portainer) prepareReplicaRecovery(ctx context.Context, ref, snap recoveryObject) (*replicaRecovery, error) {
	sub := obj(snap["replica_receipt"])
	if sub == nil {
		return nil, recovery.ErrReview
	}
	i := obj(sub["replica_intent"])
	old := obj(snap["replica_restore_secret"])
	service := text(i["service"])
	cid, from, oldImage := text(sub["candidate_id"]), text(i["approved_image"]), text(old["Image"])
	if !nativeContainerID.MatchString(cid) || cid == i["previous_container_id"] || !pinnedDigest.MatchString(oldImage) || old["Id"] != i["previous_container_id"] || oldImage != i["previous_image_id"] || i["replica"] != "1" {
		return nil, ErrStack
	}
	labels := obj(obj(old["Config"])["Labels"])
	if obj(old["Config"])["Image"] != i["declared_image"] || labels["com.docker.compose.project"] != ref["stack_name"] || labels["com.docker.compose.service"] != service {
		return nil, ErrStack
	}
	s, e := p.ReviewStackImages(ctx, StackRef{portainerID(ref["endpoint_id"]), portainerID(ref["stack_id"]), text(ref["stack_name"])}, nil)
	if e != nil {
		return nil, e
	}
	if s.original != text(snap["stack_file"]) || !reflect.DeepEqual(s.env, snap["env"]) {
		return nil, ErrWorkloadChanged
	}
	repo, digest, ok := strings.Cut(from, "@")
	if !ok || !pinnedDigest.MatchString(digest) || repo != imageRepository(text(i["declared_image"])) {
		return nil, ErrStack
	}
	inv, live, peers, e := s.recoveryMember(ctx, service, from, cid)
	if e != nil {
		return nil, e
	}
	if inv.Engine != i["engine_id"] || inv.Engine != obj(snap["recovery_evidence"])["engine_id"] || live["Name"] != old["Name"] || obj(live["State"])["Running"] != true {
		return nil, ErrWorkloadChanged
	}
	owner := map[string]string{}
	for _, k := range []string{"managed-by", "target-id", "schema", "deployment-id"} {
		k = "releasetracker.io/" + k
		v := text(obj(sub["owner"])[k])
		if v == "" || obj(obj(live["Config"])["Labels"])[k] != v {
			return nil, ErrWorkloadChanged
		}
		owner[k] = v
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
	if e != nil || cur.ID != live["Image"] || !cur.HasRepositoryDigest(from, digest) {
		return nil, ErrWorkloadChanged
	}
	// The review shows an image transition only. It must not silently undo other runtime edits.
	deployed, e := replicaBody(old, 1, from, cur.ID, owner)
	if e != nil || checkReplicaConfig(old, live, deployed, cur.ID) != nil {
		return nil, recovery.ErrReview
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
	body, e := replicaBody(old, 1, to, oldImage, owner)
	if e != nil {
		return nil, e
	}
	body["Labels"] = maps.Clone(labels)
	hash, e := replicaHash(replicaState(live))
	if e != nil {
		return nil, e
	}
	identity := recoveryObject{"id": cid, "engine": inv.Engine, "live": hash, "peers": peers}
	base := maps.Clone(snap)
	delete(base, "replica_receipt")
	base["replica_restore_secret"] = live
	raw, e := json.Marshal(inv)
	if e != nil {
		return nil, e
	}
	base["recovery_evidence"], e = stackJSON(raw)
	if e != nil {
		return nil, e
	}
	return &replicaRecovery{stack: s, ref: ref, snapshot: snap, live: live, desired: old, body: body, baseline: base, identity: identity, service: service, to: to, image: oldImage, engine: inv.Engine, peers: peers, review: recovery.NewReplicaComparison(ref, service, identity, from, to)}, nil
}

// ReplicaCandidateID is set only after Portainer returns a native create receipt.
func (r *replicaRecovery) ReplicaCandidateID() string { return r.candidate }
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
	return n.stack.replaceReplica(ctx, n.live, n.desired, n.body, n.image, n.engine, permit, func(ctx context.Context, id string) error {
		r.candidate = id
		return permit(ctx)
	})
}
func (r *replicaRecovery) Verify(ctx context.Context, _ recovery.Object) (bool, error) {
	if !r.attempted || r.candidate == "" {
		return false, ErrStack
	}
	s, e := r.stack.client.ReviewStackImages(ctx, r.stack.ref, nil)
	if e != nil {
		return false, e
	}
	if s.original != r.stack.original || !reflect.DeepEqual(s.env, r.stack.env) {
		return false, ErrWorkloadChanged
	}
	inv, v, h, e := s.recoveryMember(ctx, r.service, r.to, r.candidate)
	if e != nil {
		return false, e
	}
	if inv.Engine != r.engine || h != r.peers || v["Name"] != r.desired["Name"] || checkReplicaConfig(r.desired, v, r.body, r.image) != nil {
		return false, ErrWorkloadChanged
	}
	state := obj(v["State"])
	if state["Running"] != true || state["Paused"] == true || state["Restarting"] == true || state["Dead"] == true {
		return false, nil
	}
	if inv.Services[r.service].Healthcheck && obj(state["Health"])["Status"] != "healthy" {
		return false, nil
	}
	return true, nil
}
