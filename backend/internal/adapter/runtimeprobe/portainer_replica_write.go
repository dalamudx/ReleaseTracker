package runtimeprobe

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
)

// Build a stopped candidate on the original Compose network. Do not forward opaque host privileges,
// bind mounts, devices, static addresses or runtime-assigned ports from an inspect record.
func restoreReplicaBody(old recoveryObject, number int, pin, iid string) (recoveryObject, error) {
	cfg := obj(old["Config"])
	labels := obj(cfg["Labels"])
	h := obj(old["HostConfig"])
	net := text(h["NetworkMode"])
	nets := obj(obj(old["NetworkSettings"])["Networks"])
	ep := obj(nets[net])
	id := text(old["Id"])
	if !nativeContainerID.MatchString(id) || cfg == nil || !nativeContainerID.MatchString(strings.TrimPrefix(iid, "sha256:")) || labels["com.docker.compose.image"] != old["Image"] || number < 1 || labels["com.docker.compose.container-number"] != strconv.Itoa(number) || text(labels["com.docker.compose.project"]) == "" || obj(old["State"])["Running"] != true || len(nets) != 1 || ep == nil || text(ep["NetworkID"]) == "" || inspectNonempty(ep["IPAMConfig"]) || inspectNonempty(ep["Links"]) || h["Privileged"] != false || h["AutoRemove"] != false || inspectNonempty(h["PortBindings"]) || inspectNonempty(h["Devices"]) || inspectNonempty(h["VolumesFrom"]) {
		return nil, ErrStack
	}
	body := maps.Clone(cfg)
	newLabels := maps.Clone(labels)
	newLabels["com.docker.compose.image"] = iid
	body["Labels"] = newLabels
	body["Image"] = pin
	if body["Hostname"] == id[:12] {
		delete(body, "Hostname")
	}
	host := recoveryObject{"NetworkMode": net}
	for _, k := range []string{"ExtraHosts", "LogConfig", "RestartPolicy", "ShmSize", "ReadonlyRootfs", "Init", "Memory", "MemorySwap", "MemoryReservation", "NanoCpus", "CpuQuota", "CpuPeriod", "CpuShares", "CpusetCpus", "PidsLimit", "Ulimits", "GroupAdd", "Dns", "DnsOptions", "DnsSearch", "CapDrop", "OomKillDisable", "MemorySwappiness", "Tmpfs", "OomScoreAdj", "SecurityOpt"} {
		if v, ok := h[k]; ok {
			host[k] = v
		}
	}
	mounts, _ := old["Mounts"].([]any)
	var binds []string
	for _, raw := range mounts {
		m := obj(raw)
		name, dest := text(m["Name"]), text(m["Destination"])
		if m["Type"] != "volume" || name == "" || !strings.HasPrefix(dest, "/") || strings.ContainsAny(name+dest, ":\x00") || m["RW"] != true {
			return nil, ErrStack
		}
		binds = append(binds, name+":"+dest+":rw")
	}
	if len(binds) > 0 {
		host["Binds"] = binds
	}
	body["HostConfig"] = host
	body["NetworkingConfig"] = recoveryObject{"EndpointsConfig": recoveryObject{net: recoveryObject{"Aliases": ep["Aliases"]}}}
	return body, nil
}

func replicaBody(old recoveryObject, number int, pin, iid string, owner map[string]string) (recoveryObject, error) {
	body, err := restoreReplicaBody(old, number, pin, iid)
	if err != nil {
		return nil, err
	}
	labels := obj(body["Labels"])
	for _, k := range replicaOwnerKeys {
		v := owner[k]
		if v == "" || k != "releasetracker.io/deployment-id" && labels[k] != nil && labels[k] != v {
			return nil, ErrStack
		}
		labels[k] = v
	}
	return body, nil
}

func (s StackReview) submitReplica(ctx context.Context, c stackConfiguration, ev deployplan.Evidence, key []byte, owner map[string]string, checkpoint deployplan.StackCheckpoint, record func(context.Context, string) error) error {
	i := obj(ev.Configuration["replica_intent"])
	if i == nil {
		return ErrUnselectedStackPull
	}
	members, multi := i["members"].([]any)
	if !multi {
		members = []any{i}
	}
	if len(members) == 0 {
		return ErrStack
	}
	pin := text(i["approved_image"])
	_, digest, ok := strings.Cut(pin, "@")
	if !ok {
		return ErrStack
	}
	p := s.client
	img, e := p.inspectReplicaImage(ctx, pin)
	if e != nil {
		return e
	}
	if !img.HasRepositoryDigest(pin, digest) {
		return ErrStack
	}
	olds := make([]any, len(members))
	bodies := make([]recoveryObject, len(members))
	for n, v := range members {
		member := obj(v)
		old, e := stackJSON(c.inspections[text(member["previous_container_id"])])
		if e != nil || old["Image"] == img.ID || old["Image"] != member["previous_image_id"] {
			return ErrStack
		}
		body, e := replicaBody(old, n+1, pin, img.ID, owner)
		if e != nil {
			return e
		}
		if e = mergeImageEnv(body, img.Config); e != nil {
			return e
		}
		olds[n], bodies[n] = old, body
	}
	wire, e := s.snapshotBytes(c.evidence)
	if e != nil {
		return e
	}
	snap, e := stackJSON(wire)
	if e != nil {
		return e
	}
	// A legacy full-Stack recovery must not accept this snapshot after rebinding.
	snap["stack_type"] = "standalone_replica"
	service := text(i["service"])
	previous := c.evidence.Services[service]
	oldPin, e := p.replicaImagePin(ctx, previous.Image, previous.ImageID, "")
	if e != nil {
		return e
	}
	snap["replica_service"] = service
	snap["replica_pin"], snap["image_at_capture"] = oldPin, oldPin
	// Both Go and 1.1.19 mask the entire private inspect object by the _secret suffix.
	if multi {
		snap["replica_restore_secret"] = olds
	} else {
		snap["replica_restore_secret"] = olds[0]
	}
	fresh, e := p.ReviewStackImages(ctx, s.ref, nil)
	if e != nil {
		return e
	}
	if fresh.original != s.original || !reflect.DeepEqual(fresh.env, s.env) || !reflect.DeepEqual(fresh.labels, s.labels) {
		return ErrWorkloadChanged
	}
	now, e := fresh.captureConfiguration(ctx)
	if e != nil {
		return e
	}
	again, e := fresh.replicaIntent(now, service, text(i["declared_image"]), digest, key)
	if e != nil || !reflect.DeepEqual(again, i) || !reflect.DeepEqual(c.live, now.live) {
		return ErrWorkloadChanged
	}
	permit := func(ctx context.Context) error {
		return checkpoint(ctx, ev, snap, recoveryObject{"kind": "portainer_stack", "containers": recoveryObject{service: c.containers[service]}})
	}
	for n, body := range bodies {
		old := obj(olds[n])
		if n > 0 {
			live, e := p.ReviewStackImages(ctx, s.ref, nil)
			if e != nil {
				return e
			}
			if live.original != s.original || !reflect.DeepEqual(live.env, s.env) {
				return ErrWorkloadChanged
			}
		}
		if e = s.replaceReplica(ctx, old, old, body, img.ID, c.evidence.Engine, permit, record); e != nil {
			return e
		}
	}
	return nil
}

func (s StackReview) replaceReplica(ctx context.Context, old, desired, body recoveryObject, imageID, engineID string, permit func(context.Context) error, record func(context.Context, string) error) error {
	p := s.client
	previous := text(old["Id"])
	if !nativeContainerID.MatchString(previous) || !pinnedDigest.MatchString(imageID) || engineID == "" || permit == nil || record == nil {
		return ErrStack
	}
	base := fmt.Sprintf("%s/%d/docker/containers/", p.target, s.ref.Endpoint)
	get := func(id string) (recoveryObject, error) {
		b, e := p.get(ctx, base+id+"/json")
		if e != nil {
			return nil, e
		}
		v, e := stackJSON(b)
		if e != nil || v["Id"] != id {
			return nil, ErrStack
		}
		return v, nil
	}
	if e := permit(ctx); e != nil {
		return e
	}
	data, e := p.replicaWrite(ctx, http.MethodPost, base+"create?name=rt-candidate-"+previous, body, 201)
	if e != nil {
		return e
	}
	created, e := stackJSON(data)
	cid := text(created["Id"])
	if e != nil || !nativeContainerID.MatchString(cid) || cid == previous {
		return ErrSubmissionUnknown
	}
	if e = record(ctx, cid); e != nil {
		return e
	}
	staged, e := get(cid)
	if e != nil {
		return e
	}
	if e = checkStagedReplica(desired, staged, body, imageID); e != nil {
		return e
	}
	live, e := get(previous)
	if e != nil {
		return e
	}
	for _, k := range []string{"Image", "Name", "Config", "HostConfig", "Mounts", "NetworkSettings"} {
		if !reflect.DeepEqual(live[k], old[k]) {
			return ErrWorkloadChanged
		}
	}
	if obj(live["State"])["Running"] != true || obj(live["State"])["StartedAt"] != obj(old["State"])["StartedAt"] {
		return ErrWorkloadChanged
	}
	engine, e := p.StackEngineIdentity(ctx, s.ref.Endpoint)
	if e != nil || engine != engineID {
		return ErrWorkloadChanged
	}
	name := strings.TrimPrefix(text(old["Name"]), "/")
	if name == "" {
		return ErrStack
	}
	for _, step := range []string{previous + "/stop", previous + "/rename?name=rt-retired-" + previous, cid + "/rename?name=" + url.QueryEscape(name), cid + "/start"} {
		if _, e = p.replicaWrite(ctx, http.MethodPost, base+step, nil, 204); e != nil {
			return e
		}
	}
	started, e := get(cid)
	if e != nil || started["Name"] != old["Name"] || started["Image"] != imageID || obj(started["State"])["Running"] != true {
		return ErrWorkloadChanged
	}
	_, e = p.replicaWrite(ctx, http.MethodDelete, base+previous, nil, 204)
	return e
}

func checkStagedReplica(old, staged, body recoveryObject, iid string) error {
	if obj(staged["State"])["Status"] != "created" {
		return ErrWorkloadChanged
	}
	return checkReplicaConfig(old, staged, body, iid)
}

func checkReplicaConfig(old, staged, body recoveryObject, iid string) error {
	if staged["Image"] != iid || !reflect.DeepEqual(staged["Mounts"], old["Mounts"]) {
		return ErrWorkloadChanged
	}
	cfg := maps.Clone(obj(staged["Config"]))
	want := maps.Clone(body)
	delete(want, "NetworkingConfig")
	delete(want, "HostConfig")
	id := text(staged["Id"])
	if len(id) == 64 && cfg["Hostname"] == id[:12] && want["Hostname"] == nil {
		delete(cfg, "Hostname")
	}
	if !reflect.DeepEqual(cfg, want) {
		return replicaConfigDifference("Config", cfg, want)
	}
	h1, h2 := maps.Clone(obj(old["HostConfig"])), maps.Clone(obj(staged["HostConfig"])) // Effective mounts above account for the equivalent Bind/Mount encodings.
	for _, h := range []recoveryObject{h1, h2} {
		// Docker can report unset ports as {} or null, and the default OOM flag only after start.
		if ports, ok := h["PortBindings"].(map[string]any); h["PortBindings"] == nil || ok && len(ports) == 0 {
			delete(h, "PortBindings")
		}
		if h["OomKillDisable"] == nil || h["OomKillDisable"] == false {
			delete(h, "OomKillDisable")
		}
		delete(h, "Binds")
		delete(h, "Mounts")
	}
	if !reflect.DeepEqual(h1, h2) {
		return replicaConfigDifference("HostConfig", h1, h2)
	}
	n := text(h1["NetworkMode"])
	a, b := obj(obj(obj(old["NetworkSettings"])["Networks"])[n]), obj(obj(obj(staged["NetworkSettings"])["Networks"])[n])
	aliases := func(ep recoveryObject) []string {
		var out []string
		for _, v := range asReplicaList(ep["Aliases"]) {
			out = append(out, text(v))
		}
		slices.Sort(out)
		return out
	}
	if b == nil || b["NetworkID"] != a["NetworkID"] && b["NetworkID"] != "" || !slices.Equal(aliases(a), aliases(b)) {
		return fmt.Errorf("%w: candidate network", ErrWorkloadChanged)
	}
	return nil
}
func replicaConfigDifference(group string, a, b recoveryObject) error {
	for _, m := range []recoveryObject{a, b} {
		for _, k := range slices.Sorted(maps.Keys(m)) {
			x, ok := a[k]
			y, exists := b[k]
			if ok != exists || !reflect.DeepEqual(x, y) {
				return fmt.Errorf("%w: candidate %s.%s", ErrWorkloadChanged, group, k)
			}
		}
	}
	return ErrWorkloadChanged
}
func asReplicaList(v any) []any { a, _ := v.([]any); return a }
func (p *Portainer) replicaWrite(ctx context.Context, method, path string, body recoveryObject, status int) ([]byte, error) {
	var payload []byte
	var e error
	if body != nil {
		payload, e = json.Marshal(body)
		if e != nil {
			return nil, e
		}
	}
	call, cancel := context.WithTimeout(ctx, p.writeTimeout)
	defer cancel()
	req, e := http.NewRequestWithContext(call, method, path, bytes.NewReader(payload))
	if e != nil {
		return nil, ErrStack
	}
	req.Header.Set("X-API-Key", p.key)
	req.Header.Set("Content-Type", "application/json")
	res, e := p.client.Do(req)
	if e != nil {
		return nil, ErrSubmissionUnknown
	}
	defer res.Body.Close()
	// Portainer CE can return 200 for create; the caller still requires a new ID and verifies it.
	if res.StatusCode != status && !(method == http.MethodPost && status == http.StatusCreated && res.StatusCode == http.StatusOK) {
		return nil, ErrSubmissionUnknown
	}
	b, e := io.ReadAll(io.LimitReader(res.Body, 65537))
	if e != nil || len(b) > 65536 {
		return nil, ErrSubmissionUnknown
	}
	return b, nil
}
