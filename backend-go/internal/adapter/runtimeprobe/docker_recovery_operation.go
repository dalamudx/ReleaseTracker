package runtimeprobe

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

type dockerRecovery struct {
	e                     *Engine
	ref, snap, base, body map[string]any
	comp                  recovery.Comparison
	attempted             bool
	created, stable       string
}

func PrepareDockerRecovery(ctx context.Context, m runtimeconn.Material, ref, snap recovery.Object) (recovery.Prepared, error) {
	if m.Kind != "docker" {
		return nil, ErrResponse
	}
	e, err := NewEngine(m)
	if err != nil {
		return nil, err
	}
	if ref["mode"] == "docker_compose" {
		op, err := e.prepareComposeRecovery(ctx, ref, snap)
		if err != nil {
			e.Close()
			return nil, err
		}
		return op, nil
	}
	o := &dockerRecovery{e: e, ref: ref, snap: snap}
	o.base, err = e.dockerRecoveryBaseline(ctx, ref, snap)
	if err == nil {
		o.comp, err = recovery.CompareEngineContainer(o.base, snap)
	}
	if err == nil {
		o.body, err = e.dockerRecoveryCreate(ctx, ref, snap, text(o.base["container_id"]))
	}
	if err != nil {
		e.Close()
		return nil, err
	}
	return o, nil
}
func (o *dockerRecovery) Close() error                    { return o.e.Close() }
func (o *dockerRecovery) Baseline() recovery.Object       { return o.base }
func (o *dockerRecovery) Comparison() recovery.Comparison { return o.comp }
func (o *dockerRecovery) RestoredContainerID() string     { return o.created }

// Mutations use Engine's authenticated transport but never HTTP retry semantics (especially DELETE).
func (o *dockerRecovery) write(ctx context.Context, permit func(context.Context) error, method, path string, body []byte, status int) ([]byte, error) {
	if err := o.e.verifySnapshotDaemon(ctx, o.snap); err != nil {
		return nil, err
	}
	return o.e.recoveryWrite(ctx, permit, method, path, body, status)
}

func (e *Engine) recoveryWrite(ctx context.Context, permit func(context.Context) error, method, path string, body []byte, status int) ([]byte, error) {
	if err := permit(ctx); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(e.target, "/version")+path, nil)
	if err != nil {
		return nil, ErrResponse
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
		req.Body = io.NopCloser(bytes.NewReader(body))
		req.ContentLength = int64(len(body))
	}
	req.Close = true
	// An empty idempotent request may be replayed by net/http after a stale connection. Never reuse a connection for a mutation.
	transport, ok := e.client.Transport.(*http.Transport)
	if !ok {
		return nil, ErrResponse
	}
	wire := transport.Clone()
	wire.DisableKeepAlives = true
	defer wire.CloseIdleConnections()
	client := *e.client
	client.Transport = wire
	resp, err := client.Do(req)
	if err != nil {
		return nil, ErrSubmissionUnknown
	}
	defer resp.Body.Close()
	if resp.StatusCode != status {
		return nil, ErrSubmissionUnknown
	}
	const max = 1 << 20
	b, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil || len(b) > max {
		return nil, ErrSubmissionUnknown
	}
	return b, nil
}

func (o *dockerRecovery) Submit(ctx context.Context, permit func(context.Context) error) error {
	if o.attempted || permit == nil {
		return ErrSubmissionUnknown
	}
	o.attempted = true
	current, err := o.e.dockerRecoveryBaseline(ctx, o.ref, o.snap)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(current, o.base) {
		return recovery.ErrReview
	}
	body, err := o.e.dockerRecoveryCreate(ctx, o.ref, o.snap, text(current["container_id"]))
	if err != nil || !reflect.DeepEqual(o.body, body) {
		return recovery.ErrReview
	}
	// Older Docker APIs accept only the primary endpoint at create time.
	endpoints := obj(obj(body["NetworkingConfig"])["EndpointsConfig"])
	primary := text(obj(body["HostConfig"])["NetworkMode"])
	if len(endpoints) > 1 {
		body["NetworkingConfig"] = map[string]any{"EndpointsConfig": map[string]any{primary: endpoints[primary]}}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return ErrResponse
	}
	name := text(o.base["container_name"])
	if name == "" || name != text(obj(o.snap["create_config"])["name"]) {
		return ErrResponse
	}
	id := text(o.base["container_id"])
	if !nativeContainerID.MatchString(id) {
		return ErrResponse
	}
	if _, err = o.write(ctx, permit, "DELETE", "/containers/"+id+"?force=1&v=0", nil, 204); err != nil {
		return err
	}
	res, err := o.write(ctx, permit, "POST", "/containers/create?name="+url.QueryEscape(name), raw, 201)
	if err != nil {
		return err
	}
	var reply struct {
		ID string `json:"Id"`
	}
	if json.Unmarshal(res, &reply) != nil || !nativeContainerID.MatchString(reply.ID) {
		return ErrSubmissionUnknown
	}
	o.created = reply.ID
	for _, name := range slices.Sorted(maps.Keys(endpoints)) {
		if name == primary {
			continue
		}
		ep := obj(endpoints[name])
		data, err := json.Marshal(map[string]any{"Container": reply.ID, "EndpointConfig": ep})
		if err != nil {
			return ErrResponse
		}
		if _, err := o.write(ctx, permit, "POST", "/networks/"+text(ep["NetworkID"])+"/connect", data, 200); err != nil {
			return err
		}
	}
	_, err = o.write(ctx, permit, "POST", "/containers/"+reply.ID+"/start", nil, 204)
	return err
}

func (o *dockerRecovery) Verify(ctx context.Context, _ recovery.Object) (bool, error) {
	if !nativeContainerID.MatchString(o.created) {
		return false, ErrResponse
	}
	ref := map[string]any{"mode": "container", "container_id": o.created, "container_name": o.base["container_name"]}
	inspect, err := o.e.inspectDockerRecovery(ctx, ref, o.snap)
	if err != nil {
		return false, err
	}
	image, err := o.e.containerImage(ctx, inspect)
	if err != nil {
		return false, err
	}
	live, err := engineReviewSnapshot("docker", inspect, image, obj(o.snap["engine_identity"]))
	if err != nil {
		return false, err
	}
	return o.verifyLive(live, inspect)
}

func (o *dockerRecovery) verifyLive(live, inspect map[string]any) (bool, error) {
	for name, raw := range obj(obj(o.body["NetworkingConfig"])["EndpointsConfig"]) {
		ep := obj(obj(obj(live["network_config"])["endpoints"])[name])
		if ep["NetworkID"] != obj(raw)["NetworkID"] {
			return false, ErrResponse
		}
		if len(obj(obj(raw)["IPAMConfig"])) > 0 {
			if _, err := dockerStaticAddresses(ep); err != nil {
				return false, err
			}
		}
	}
	got, err := recovery.ProjectEngineContainer(live)
	if err != nil {
		return false, err
	}
	want, err := recovery.ProjectEngineContainer(o.snap)
	if err != nil || !reflect.DeepEqual(want, got) {
		return false, ErrResponse
	}
	state := obj(inspect["State"])
	if state["Running"] != true || state["Paused"] != false || state["Restarting"] != false || state["Dead"] != false {
		o.stable = ""
		return false, nil
	}
	check, _ := obj(obj(o.snap["recovery_evidence"])["healthcheck"])["Test"].([]any)
	if len(check) > 0 && text(check[0]) != "NONE" && text(obj(state["Health"])["Status"]) != "healthy" {
		o.stable = ""
		return false, nil
	}
	start := text(state["StartedAt"])
	restart, ok := inspect["RestartCount"].(json.Number)
	if !ok || start == "" {
		return false, ErrResponse
	}
	s := start + "/" + restart.String()
	ready := s == o.stable
	o.stable = s
	return ready, nil
}
