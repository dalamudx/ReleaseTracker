package runtimeprobe

import (
	"context"
	"encoding/json"
	"reflect"
	"strconv"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
)

var replicaOwnerKeys = []string{"releasetracker.io/managed-by", "releasetracker.io/target-id", "releasetracker.io/schema", "releasetracker.io/deployment-id"}

type replicaImage struct {
	deployplan.SSHImageRecord
	Config recoveryObject
}

func (p *Portainer) inspectReplicaImage(ctx context.Context, ref string) (replicaImage, error) {
	var img replicaImage
	path, err := p.imageInspectPath(ref)
	if err != nil {
		return img, err
	}
	raw, err := p.get(ctx, path)
	if err != nil {
		return img, err
	}
	if json.Unmarshal(raw, &img) != nil || !pinnedDigest.MatchString(img.ID) {
		return img, ErrStack
	}
	return img, nil
}

// Resolve by immutable configuration ID first. A mutable tag may already point elsewhere.
func (p *Portainer) replicaImagePin(ctx context.Context, declared, iid, pin string) (string, error) {
	read := func(ref string) (replicaImage, error) {
		img, err := p.inspectReplicaImage(ctx, ref)
		if err == nil && img.ID != iid {
			err = ErrWorkloadChanged
		}
		return img, err
	}
	if !pinnedDigest.MatchString(iid) {
		return "", ErrStack
	}
	repo := imageRepository(declared)
	if _, digest, ok := strings.Cut(declared, "@"); ok {
		if pin != "" && pin != repo+"@"+digest {
			return "", ErrWorkloadChanged
		}
		pin = repo + "@" + digest
	}
	if pin == "" {
		img, err := read(iid)
		if err != nil {
			return "", err
		}
		for _, alias := range img.RepoDigests {
			_, digest, ok := strings.Cut(alias, "@")
			if ok && pinnedDigest.MatchString(digest) && img.HasRepositoryDigest(declared, digest) && (pin == "" || repo+"@"+digest < pin) {
				pin = repo + "@" + digest
			}
		}
	}
	name, digest, ok := strings.Cut(pin, "@")
	if !ok || name != repo || !pinnedDigest.MatchString(digest) {
		return "", ErrStack
	}
	img, err := read(pin)
	if err != nil || !img.HasRepositoryDigest(pin, digest) {
		return "", ErrWorkloadChanged
	}
	return pin, nil
}

func replicaOwner(member recoveryObject) (recoveryObject, error) {
	labels := obj(obj(member["Config"])["Labels"])
	owner := recoveryObject{}
	for _, k := range replicaOwnerKeys {
		if v, ok := labels[k]; ok {
			if text(v) == "" {
				return nil, ErrStack
			}
			owner[k] = v
		}
	}
	if len(owner) != 0 && (len(owner) != len(replicaOwnerKeys) || owner["releasetracker.io/schema"] != "1") {
		return nil, ErrStack
	}
	return owner, nil
}

// The initial manual capture is the only read allowed to discover the selected IDs.
func (s StackReview) currentReplicas(ctx context.Context, service string, point recoveryObject) (StackEvidence, []recoveryObject, string, string, error) {
	var none StackEvidence
	spec, err := stackServiceSpec(s.original)
	declared := spec[service].Image
	if err != nil || declared == "" {
		return none, nil, "", "", ErrStack
	}
	intent := obj(point["replica_intent"])
	pin := text(intent["approved_image"])
	configImage := declared
	var ids []string
	if point != nil {
		if intent["service"] != service || intent["declared_image"] != declared || pin == "" {
			return none, nil, "", "", ErrStack
		}
		configImage = pin
		if point["initial"] == true {
			configImage = declared
		}
		ids = []string{text(point["candidate_id"])}
		if slots, multi := intent["members"].([]any); multi {
			list := asReplicaList(point["candidate_ids"])
			if len(slots) != len(list) || len(list) < 2 {
				return none, nil, "", "", ErrStack
			}
			ids = make([]string, len(list))
			for n, id := range list {
				ids[n] = text(id)
			}
		}
	}
	inv, live, peers, err := s.recoveryMembers(ctx, service, declared, configImage, ids)
	if err != nil {
		return none, nil, "", "", err
	}
	if strings.HasPrefix(inv.Engine, "podman-compat-v1:") || point != nil && inv.Engine != intent["engine_id"] || point["image_id"] != nil && point["image_id"] != inv.Services[service].ImageID {
		return none, nil, "", "", ErrWorkloadChanged
	}
	pin, err = s.client.replicaImagePin(ctx, declared, inv.Services[service].ImageID, pin)
	if err != nil {
		return none, nil, "", "", err
	}
	for n, member := range live {
		owner, e := replicaOwner(member)
		if e != nil || point != nil && !reflect.DeepEqual(owner, point["owner"]) || text(member["Name"]) == "" || text(obj(member["State"])["StartedAt"]) == "" {
			return none, nil, "", "", ErrWorkloadChanged
		}
		if _, e = restoreReplicaBody(member, n+1, pin, inv.Services[service].ImageID); e != nil {
			return none, nil, "", "", e
		}
	}
	return inv, live, peers, pin, nil
}

func (s StackReview) replicaSnapshot(inv StackEvidence, live []recoveryObject, service, declared, pin string) (recoveryObject, error) {
	wire, err := s.snapshotBytes(inv)
	if err != nil {
		return nil, err
	}
	snap, err := stackJSON(wire)
	if err != nil {
		return nil, err
	}
	owner, err := replicaOwner(live[0])
	if err != nil {
		return nil, err
	}
	intent := recoveryObject{"service": service, "engine_id": inv.Engine, "declared_image": declared, "approved_image": pin}
	origin := recoveryObject{"replica_intent": intent, "owner": owner, "initial": obj(live[0]["Config"])["Image"] == declared}
	members, ids, slots := make([]any, len(live)), make([]any, len(live)), make([]any, len(live))
	for n, v := range live {
		if o, e := replicaOwner(v); e != nil || !reflect.DeepEqual(o, owner) {
			return nil, ErrStack
		}
		members[n], ids[n] = v, v["Id"]
		slots[n] = recoveryObject{"replica": strconv.Itoa(n + 1), "previous_container_id": v["Id"], "previous_image_id": v["Image"]}
	}
	if len(live) == 1 {
		snap["replica_restore_secret"], origin["candidate_id"] = members[0], ids[0]
	} else {
		snap["replica_restore_secret"], origin["candidate_ids"], intent["members"] = members, ids, slots
	}
	snap["replica_origin"], snap["stack_type"] = origin, "standalone_replica"
	snap["replica_service"] = service
	snap["replica_pin"], snap["image_at_capture"] = pin, pin
	return snap, nil
}

// CaptureBoundStackSnapshot never promotes a partial service binding to a Stack PUT.
func (p *Portainer) CaptureBoundStackSnapshot(ctx context.Context, ref recoveryObject, bound []string, point recoveryObject) (recoveryObject, error) {
	r := StackRef{portainerID(ref["endpoint_id"]), portainerID(ref["stack_id"]), text(ref["stack_name"])}
	s, err := p.ReviewStackImages(ctx, r, nil)
	if err != nil {
		return nil, err
	}
	spec, err := stackServiceSpec(s.original)
	if err != nil || len(bound) == 0 {
		return nil, ErrStack
	}
	var snap recoveryObject
	switch {
	case len(spec) == len(bound):
		wire, e := p.CaptureRecoverySnapshot(ctx, r)
		if e != nil {
			return nil, e
		}
		saved, inv, e := s.savedStack(wire, bound)
		if e != nil || saved.original != s.original || !reflect.DeepEqual(saved.env, s.env) {
			return nil, ErrWorkloadChanged
		}
		if e = saved.VerifyLocalImages(ctx, inv); e != nil {
			return nil, e
		}
		snap, err = stackJSON(wire)
	case len(bound) == 1:
		service := bound[0]
		inv, members, peers, pin, e := s.currentReplicas(ctx, service, point)
		if e != nil {
			return nil, e
		}
		snap, err = s.replicaSnapshot(inv, members, service, spec[service].Image, pin)
		if err != nil {
			return nil, err
		}
		after, e := p.ReviewStackImages(ctx, r, nil)
		if e != nil || s.original != after.original || !reflect.DeepEqual(s.env, after.env) {
			return nil, ErrWorkloadChanged
		}
		_, again, hash, _, e := after.currentReplicas(ctx, service, obj(snap["replica_origin"]))
		if e != nil || hash != peers {
			return nil, ErrWorkloadChanged
		}
		for n, m := range members {
			if !reflect.DeepEqual(replicaState(m), replicaState(again[n])) {
				return nil, ErrWorkloadChanged
			}
		}
	default:
		return nil, ErrUnselectedStackPull
	}
	if err != nil || !recovery.SameStackTarget(ref, snap) {
		return nil, ErrStack
	}
	return snap, nil
}
