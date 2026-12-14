package runtimeprobe

import (
	"context"
	"encoding/json"
	"maps"
	"net/url"
	"reflect"
	"slices"
	"strings"
)

// Keep the original until the daemon has acknowledged the replacement, the receipt is saved,
// and inspect confirms the approved image and the effective configuration on the stopped candidate.
func (e *Engine) replaceDockerUpdate(ctx context.Context, ref, snap map[string]any, target, pin string, owner map[string]string, permit func(context.Context) error, record func(context.Context, string) error) error {
	repo, digest, ok := dockerUpdatePin(pin)
	if !ok || permit == nil || record == nil || target != pin && (!strings.HasPrefix(target, repo+":") || strings.Contains(target, "@") || imageRepository(target) != repo) {
		return ErrResponse
	}
	before, err := e.inspectDockerRecovery(ctx, ref, snap)
	if err != nil {
		return err
	}
	oldID := text(before["Id"])
	name := text(snap["container_name"])
	if !nativeContainerID.MatchString(oldID) || oldID != snap["container_id"] || name == "" || before["Name"] != "/"+name || obj(before["State"])["Running"] != true {
		return ErrWorkloadChanged
	}
	live, err := e.dockerRecoveryBaseline(ctx, ref, snap)
	if err != nil || !reflect.DeepEqual(live, snap) {
		return ErrWorkloadChanged
	}
	body, err := e.dockerUpdateCreate(ctx, snap, pin)
	if err != nil {
		return err
	}
	img, err := e.localImageRecord(ctx, target)
	if err != nil {
		return err
	}
	if !pinnedDigest.MatchString(img.ID) || !img.HasRepositoryDigest(repo, digest) {
		return ErrWorkloadChanged
	}
	// A create by tag can race a local retag. Verify the candidate's immutable ID before stopping anything.
	body["Image"] = target
	labels := maps.Clone(obj(body["Labels"]))
	if labels == nil {
		labels = map[string]any{}
	}
	for _, key := range []string{"managed-by", "target-id", "schema", "deployment-id"} {
		k := "releasetracker.io/" + key
		v := owner[k]
		if v == "" || key != "deployment-id" && labels[k] != nil && labels[k] != v {
			return ErrWorkloadChanged
		}
		labels[k] = v
	}
	body["Labels"] = labels
	// Preserve the CLI's explicit empty option lists; inspect distinguishes them from null.
	for key := range dockerHostFields {
		if v, ok := obj(before["HostConfig"])[key].([]any); ok && len(v) == 0 && obj(body["HostConfig"])[key] == nil {
			obj(body["HostConfig"])[key] = v
		}
	}
	extra := splitDockerEndpoints(body)
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	write := func(method, path string, b []byte, status int) ([]byte, error) {
		if err := e.verifySnapshotDaemon(ctx, snap); err != nil {
			return nil, err
		}
		return e.recoveryWrite(ctx, permit, method, path, b, status)
	}
	res, err := write("POST", "/containers/create?name=rt-candidate-"+oldID, raw, 201)
	if err != nil {
		return err
	}
	var reply struct {
		ID string `json:"Id"`
	}
	if json.Unmarshal(res, &reply) != nil || !nativeContainerID.MatchString(reply.ID) || reply.ID == oldID {
		return ErrSubmissionUnknown
	}
	cid := reply.ID
	if err := record(ctx, cid); err != nil {
		return err
	}
	inspect := func(id string) (map[string]any, error) {
		ref := map[string]any{"mode": "container", "container_id": id}
		c, err := e.inspectContainer(ctx, ref)
		if err != nil {
			return nil, err
		}
		return currentContainer(c, ref)
	}
	staged, err := inspect(cid)
	if err != nil {
		return err
	}
	want := maps.Clone(obj(before["Config"]))
	want["Image"] = target
	want["Labels"] = labels
	if body["Env"] != nil {
		want["Env"] = body["Env"]
	}
	if err := checkStagedReplica(before, staged, want, img.ID); err != nil {
		return err
	}
	now, err := inspect(oldID)
	if err != nil {
		return err
	}
	for _, k := range []string{"Config", "HostConfig", "Name", "Mounts", "Image", "NetworkSettings"} {
		if !reflect.DeepEqual(before[k], now[k]) {
			return ErrWorkloadChanged
		}
	}
	if obj(now["State"])["Running"] != true || obj(now["State"])["StartedAt"] != obj(before["State"])["StartedAt"] {
		return ErrWorkloadChanged
	}
	for _, step := range []string{oldID + "/stop", oldID + "/rename?name=rt-retired-" + oldID, cid + "/rename?name=" + url.QueryEscape(name)} {
		if _, err := write("POST", "/containers/"+step, nil, 204); err != nil {
			return err
		}
	}
	if err := connectDockerEndpoints(cid, extra, write); err != nil {
		return err
	}
	if _, err := write("POST", "/containers/"+cid+"/start", nil, 204); err != nil {
		return err
	}
	started, err := inspect(cid)
	if err != nil {
		return err
	}
	if started["Name"] != before["Name"] || obj(started["State"])["Running"] != true {
		return ErrWorkloadChanged
	}
	if err := checkReplicaConfig(before, started, want, img.ID); err != nil {
		return err
	}
	for net, raw := range obj(obj(before["NetworkSettings"])["Networks"]) {
		actual := obj(obj(obj(started["NetworkSettings"])["Networks"])[net])
		if text(obj(raw)["NetworkID"]) == "" || actual["NetworkID"] != obj(raw)["NetworkID"] || !reflect.DeepEqual(actual["IPAMConfig"], obj(raw)["IPAMConfig"]) || !slices.Equal(dockerEndpointAliases(actual, cid), dockerEndpointAliases(obj(raw), oldID)) {
			return ErrWorkloadChanged
		}
	}
	_, err = write("DELETE", "/containers/"+oldID, nil, 204)
	return err
}
