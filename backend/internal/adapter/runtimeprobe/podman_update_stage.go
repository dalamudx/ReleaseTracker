package runtimeprobe

import (
	"context"
	"encoding/json"
	"maps"
	"net/url"
	"reflect"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
)

// Do not grant a cutover until the stopped candidate's receipt is durable and its native configuration matches.
func (e *Engine) replacePodmanUpdate(ctx context.Context, snap, member map[string]any, target, pin, iid string, owner map[string]string, permit func(context.Context) error, record func(context.Context, string) error) (string, error) {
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
	if err = checkPodmanUpdateMember(before, member, snap); err != nil {
		return "", err
	}
	image, err := e.containerImage(ctx, before)
	if err != nil {
		return "", err
	}
	fresh, err := e.podmanReplacementReview(ctx, before, image, snap)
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
	body["image"], body["labels"] = target, labels
	return e.cutoverPodman(ctx, snap, snap, member, before, body, iid, permit, record)
}

func (e *Engine) cutoverPodman(ctx context.Context, current, snap, member, before, body map[string]any, iid string, permit func(context.Context) error, record func(context.Context, string) error) (string, error) {
	old := text(current["container_id"])
	ref := map[string]any{"mode": "container", "container_id": old}
	name := "rt-candidate-" + old
	target := text(body["image"])
	labels := obj(body["labels"])
	body["name"] = name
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
	verify := func(name string, running bool) error {
		inspect, err := e.inspectContainer(ctx, map[string]any{"mode": "container", "container_id": reply.ID})
		if err != nil {
			return err
		}
		if inspect["Id"] != reply.ID || inspect["Name"] != name || obj(inspect["State"])["Running"] != running {
			return ErrWorkloadChanged
		}
		image, err := e.containerImage(ctx, inspect)
		if err != nil {
			return err
		}
		if target != iid && image != target || "sha256:"+strings.TrimPrefix(text(inspect["Image"]), "sha256:") != iid {
			return ErrWorkloadChanged
		}
		review, err := e.podmanReplacementReview(ctx, inspect, image, snap)
		if err != nil {
			return err
		}
		got, err := recovery.ProjectEngineContainer(review)
		if err != nil {
			return err
		}
		want, err := recovery.ProjectEngineContainer(snap)
		if err != nil {
			return err
		}
		cfg := obj(want["create_config"])
		cfg["name"], cfg["image"] = name, iid
		if labels != nil {
			cfg["labels"] = labels
		}
		if added := obj(body["env"]); len(added) > 0 {
			env := obj(cfg["environment"])
			if env == nil {
				env = map[string]any{}
				cfg["environment"] = env
			}
			maps.Copy(env, added)
		}
		// Libpod adds the inherited HOSTNAME only at start. Verify it in full after start.
		if !running && body["pod"] != nil && obj(body["env"])["HOSTNAME"] == nil {
			env := obj(cfg["environment"])
			if text(cfg["hostname"]) != "" && env["HOSTNAME"] == cfg["hostname"] {
				delete(env, "HOSTNAME")
			}
		}
		// Before start, libpod reports an empty slirp endpoint that disappears at start.
		if !running && obj(body["netns"])["nsmode"] == "slirp4netns" && snap["pod_id"] == nil && len(obj(obj(want["networks"])["endpoints"])) == 0 && stoppedSlirpEndpoint(obj(inspect["NetworkSettings"])["Networks"]) {
			obj(obj(want["networks"])["endpoints"])["slirp4netns"] = map[string]any{}
		}
		// Libpod exposes addresses only once the network namespace exists.
		if !running {
			for network := range obj(body["networks"]) {
				ep := obj(obj(obj(want["networks"])["endpoints"])[network])
				for _, key := range []string{"ipv4_address", "ipv6_address", "mac_address"} {
					delete(ep, key)
				}
			}
		} else if err := e.checkPodmanBridges(ctx, review, snap, body); err != nil {
			return err
		}
		if !reflect.DeepEqual(got, want) {
			return replicaConfigDifference("native create", cfg, obj(got["create_config"]))
		}
		return nil
	}
	if err := verify(name, false); err != nil {
		return "", err
	}
	now, err := e.inspectContainer(ctx, ref)
	if err != nil {
		return "", err
	}
	if err = checkPodmanUpdateMember(now, member, current); err != nil {
		return "", err
	}
	for _, k := range []string{"Config", "HostConfig", "Mounts", "Image", "Name", "NetworkSettings"} {
		if !reflect.DeepEqual(now[k], before[k]) {
			return "", ErrWorkloadChanged
		}
	}
	running, ok := obj(before["State"])["Running"].(bool)
	if !ok || obj(now["State"])["Running"] != running || obj(now["State"])["StartedAt"] != obj(before["State"])["StartedAt"] {
		return "", ErrWorkloadChanged
	}
	if err := e.checkPodmanBridges(ctx, current, snap, body); err != nil {
		return "", err
	}
	original := text(snap["container_name"])
	if running {
		if _, err := e.recoveryWrite(ctx, permit, "POST", "/containers/"+old+"/stop", nil, 204); err != nil {
			return "", err
		}
	}
	for _, step := range []struct {
		path   string
		status int
	}{{old + "/rename?name=rt-retired-" + old, 204}, {reply.ID + "/rename?name=" + url.QueryEscape(original), 204}, {reply.ID + "/start", 204}} {
		if _, err := e.recoveryWrite(ctx, permit, "POST", "/containers/"+step.path, nil, step.status); err != nil {
			return "", err
		}
	}
	if err := verify(original, true); err != nil {
		return "", err
	}
	removed, err := e.recoveryWrite(ctx, permit, "DELETE", "/containers/"+old+"?volumes=false", nil, 200)
	if err != nil {
		return "", err
	}
	var report []struct {
		ID  string
		Err any
	}
	if json.Unmarshal(removed, &report) != nil || len(report) != 1 || report[0].ID != old || report[0].Err != nil {
		return "", ErrSubmissionUnknown
	}
	return reply.ID, nil
}

func checkPodmanUpdateMember(inspect, member, snap map[string]any) error {
	pod := text(snap["pod_id"])
	if pod == "" && member["service"] == nil {
		return checkPodmanMember(inspect, member)
	}
	if pod != "" && !nativeContainerID.MatchString(pod) || text(inspect["Pod"]) != pod || inspect["Id"] != member["container_id"] || inspect["Name"] != member["name"] {
		return ErrWorkloadChanged
	}
	labels := engineComposeLabels(inspect, true)
	project := text(labels["com.docker.compose.project"])
	if project == "" {
		project = text(labels["io.podman.compose.project"])
	}
	if project == "" || project != member["project"] || text(labels["com.docker.compose.service"]) == "" || labels["com.docker.compose.service"] != member["service"] || recovery.PodmanReplicaSlot(labels, text(member["name"])) != member["replica"] {
		return ErrWorkloadChanged
	}
	return checkPodmanMarkers(inspect, member)
}

func stoppedSlirpEndpoint(raw any) bool {
	ep := map[string]any{
		"NetworkID": "slirp4netns", "EndpointID": "", "IPAMConfig": nil, "DriverOpts": nil, "Links": nil,
		"IPAddress": "", "Gateway": "", "IPPrefixLen": json.Number("0"), "MacAddress": "",
		"GlobalIPv6Address": "", "IPv6Gateway": "", "GlobalIPv6PrefixLen": json.Number("0"),
	}
	return reflect.DeepEqual(raw, map[string]any{"slirp4netns": ep})
}
func (e *Engine) podmanReplacementReview(ctx context.Context, inspect map[string]any, image string, snap map[string]any) (map[string]any, error) {
	if text(snap["pod_id"]) == "" {
		return engineReviewSnapshot("podman", inspect, image, nil)
	}
	if inspect["Pod"] != snap["pod_id"] {
		return nil, ErrWorkloadChanged
	}
	rel, err := e.composePodRelation(ctx, inspect, engineComposeLabels(inspect, true))
	if err != nil {
		return nil, err
	}
	if !reflect.DeepEqual(rel, snap["pod_relation_payload"]) {
		return nil, ErrWorkloadChanged
	}
	return engineMemberReview("podman", inspect, image, nil, rel)
}
