package runtimeprobe

import (
	"context"
	"encoding/json"
	"maps"
	"reflect"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
)

// Do not grant a cutover until the stopped candidate's receipt is durable and its native configuration matches.
func (e *Engine) stagePodmanUpdate(ctx context.Context, snap, member map[string]any, target, pin, iid string, owner map[string]string, permit func(context.Context) error, record func(context.Context, string) error) (string, error) {
	old := text(snap["container_id"])
	repo, digest, ok := dockerUpdatePin(pin)
	if !ok || permit == nil || record == nil || !nativeContainerID.MatchString(old) || target != pin && (!strings.HasPrefix(target, repo+":") || strings.Contains(target, "@") || imageRepository(target) != repo) {
		return "", ErrResponse
	}
	ref := map[string]any{"mode": "container", "container_id": old}
	before, err := e.inspectContainer(ctx, ref)
	if err != nil {
		return "", err
	}
	if err = checkPodmanMember(before, member); err != nil {
		return "", err
	}
	image, err := e.containerImage(ctx, before)
	if err != nil {
		return "", err
	}
	fresh, err := engineReviewSnapshot("podman", before, image, nil)
	if err != nil {
		return "", err
	}
	if !reflect.DeepEqual(fresh, snap) || obj(before["State"])["Running"] != true {
		return "", ErrWorkloadChanged
	}
	body, err := e.podmanUpdateCreate(ctx, snap, pin, iid)
	if err != nil {
		return "", err
	}
	alias, err := e.localImageRecord(ctx, target)
	if err != nil {
		return "", err
	}
	if !alias.HasRepositoryDigest(repo, digest) || "sha256:"+strings.TrimPrefix(alias.ID, "sha256:") != iid {
		return "", ErrWorkloadChanged
	}
	labels := maps.Clone(obj(body["labels"]))
	if labels == nil {
		labels = map[string]any{}
	}
	for _, k := range []string{"managed-by", "schema", "target-id", "deployment-id"} {
		k = "releasetracker.io/" + k
		v := owner[k]
		if v == "" || k != "releasetracker.io/deployment-id" && obj(member["markers"])[k] != v {
			return "", ErrWorkloadChanged
		}
		labels[k] = v
	}
	name := "rt-candidate-" + old
	body["name"], body["image"], body["labels"] = name, target, labels
	raw, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	res, err := e.recoveryWrite(ctx, permit, "POST", "/containers/create", raw, 201)
	if err != nil {
		return "", err
	}
	var reply struct{ ID string }
	if json.Unmarshal(res, &reply) != nil || !nativeContainerID.MatchString(reply.ID) || old == reply.ID {
		return "", ErrSubmissionUnknown
	}
	if err = record(ctx, reply.ID); err != nil {
		return "", err
	}
	staged, err := e.inspectContainer(ctx, map[string]any{"mode": "container", "container_id": reply.ID})
	if err != nil {
		return "", err
	}
	if staged["Id"] != reply.ID || staged["Name"] != name || obj(staged["State"])["Running"] != false || inspectNonempty(staged["Pod"]) {
		return "", ErrWorkloadChanged
	}
	refImage, err := e.containerImage(ctx, staged)
	if err != nil {
		return "", err
	}
	if refImage != target {
		return "", ErrWorkloadChanged
	}
	review, err := engineReviewSnapshot("podman", staged, refImage, nil)
	if err != nil {
		return "", err
	}
	got, err := recovery.ProjectEngineContainer(review)
	if err != nil {
		return "", err
	}
	want, err := recovery.ProjectEngineContainer(snap)
	if err != nil {
		return "", err
	}
	cfg := obj(want["create_config"])
	cfg["name"], cfg["image"], cfg["labels"] = name, iid, labels
	if !reflect.DeepEqual(got, want) {
		return "", replicaConfigDifference("native create", obj(want["create_config"]), obj(got["create_config"]))
	}
	return reply.ID, nil
}
