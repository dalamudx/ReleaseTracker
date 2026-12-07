package runtimeprobe

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDockerRecoveryBodyDoesNotForwardUnreviewedHostFields(t *testing.T) {
	id := "sha256:" + strings.Repeat("a", 64)
	for _, bad := range []string{"", "unsupported", "auto-remove", "different-bind", "network"} {
		cfg := map[string]any{"image": "fixture", "name": "fixture"}
		snap := map[string]any{"create_config": cfg, "host_config": map[string]any{"Privileged": true, "Binds": []any{"/host:/data"}}}
		switch bad {
		case "unsupported":
			cfg["unknown"] = true
		case "auto-remove":
			cfg["auto_remove"] = true
		case "different-bind":
			cfg["volumes"] = map[string]any{"fixture-volume": map[string]any{"bind": "relative", "mode": "ro"}}
		case "network":
			snap["network_config"] = map[string]any{"endpoints": map[string]any{"extra": map[string]any{}}}
		}
		body, err := dockerRecoveryBody(snap, id)
		if bad != "" {
			if err == nil || body != nil {
				t.Fatal(bad)
			}
			continue
		}
		if err != nil || len(obj(body["HostConfig"])) != 0 || body["Image"] != id {
			t.Fatal("unreviewed host field or wrong image", err)
		}
	}
}

func TestDockerRecoveryNetworkScope(t *testing.T) {
	id := strings.Repeat("a", 64)
	for _, drift := range []string{"", "missing-id", "duplicate-network-id", "static-ip", "links", "driver-options", "bad-alias"} {
		ep := map[string]any{"NetworkID": id, "Aliases": []any{"api", id, id[:12]}}
		endpoints := map[string]any{"app": ep}
		switch drift {
		case "missing-id":
			delete(ep, "NetworkID")
		case "duplicate-network-id":
			endpoints["other"] = ep
		case "static-ip":
			ep["IPAMConfig"] = map[string]any{"IPv4Address": "192.0.2.4"}
		case "links":
			ep["Links"] = []any{"peer"}
		case "driver-options":
			ep["DriverOpts"] = map[string]any{"key": "value"}
		case "bad-alias":
			ep["Aliases"] = "api"
		}
		snap := map[string]any{"container_id": id, "create_config": map[string]any{"image": "fixture", "name": "fixture", "network_mode": "app"}, "network_config": map[string]any{"network_mode": "app", "endpoints": endpoints}}
		body, err := dockerRecoveryBody(snap, "sha256:"+id)
		if drift != "" {
			if err == nil || body != nil {
				t.Fatalf("accepted %s", drift)
			}
			continue
		}
		options := obj(obj(obj(body["NetworkingConfig"])["EndpointsConfig"])["app"])
		aliases, _ := options["Aliases"].([]string)
		if err != nil || options["NetworkID"] != id || len(aliases) != 1 || aliases[0] != "api" {
			t.Fatal("lost network identity or alias", err)
		}
	}
}

func dedicatedDockerMaterial(t *testing.T, dir string) runtimeconn.Material {
	t.Helper()
	socket, err := os.ReadFile(filepath.Join(dir, "socket"))
	if err != nil {
		t.Fatal(err)
	}
	material := runtimeconn.Material{Kind: "docker", Config: map[string]any{"socket": string(socket)}}
	if certs := os.Getenv("RT_DOCKER_TEST_CERTS"); certs != "" {
		material.Config = map[string]any{"socket": "tcp://127.0.0.1:2376", "tls_verify": true}
		material.Secrets = map[string]any{}
		for key, file := range map[string]string{"ca_cert": "ca.pem", "client_cert": "cert.pem", "client_key": "key.pem"} {
			b, err := os.ReadFile(filepath.Join(certs, file))
			if err != nil {
				t.Fatal(err)
			}
			material.Secrets[key] = string(b)
		}
	}
	return material
}
func TestDockerLiveRecoveryCreate(t *testing.T) {
	dir := os.Getenv("RT_DOCKER_CREATE_DB")
	if dir == "" {
		t.Skip("requires dedicated DinD")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "saved.json"))
	if err != nil {
		t.Fatal(err)
	}
	var snap map[string]any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err = d.Decode(&snap); err != nil {
		t.Fatal(err)
	}
	material := dedicatedDockerMaterial(t, dir)
	e, err := NewEngine(material)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ref := map[string]any{"mode": "container", "container_name": "fixture"}
	current, err := e.inspectDockerRecovery(t.Context(), ref, snap)
	if err != nil {
		t.Fatal(err)
	}
	body, err := e.dockerRecoveryCreate(t.Context(), ref, snap, text(current["Id"]))
	if os.Getenv("RT_ADDRESS_OCCUPIED") == "1" {
		if !errors.Is(err, ErrResponse) || body != nil {
			t.Fatalf("accepted occupied IP: %v", err)
		}
		op, err := PrepareDockerRecovery(t.Context(), material, ref, snap)
		if !errors.Is(err, ErrResponse) || op != nil {
			t.Fatal("prepared destructive recovery despite occupied IP", err)
		}
		return
	}
	if os.Getenv("RT_REPLACED_NETWORK") == "1" {
		if !errors.Is(err, ErrMissing) || body != nil {
			t.Fatalf("expected missing saved network, got %v", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("RT_REPLACE_FIXTURE") == "1" {
		prepare := func() recovery.Prepared {
			t.Helper()
			op, err := PrepareDockerRecovery(t.Context(), material, map[string]any{"mode": "container", "container_name": "fixture"}, snap)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { op.Close() })
			return op
		}
		denied := errors.New("denied")
		op := prepare()
		if err := op.Submit(t.Context(), func(context.Context) error { return denied }); !errors.Is(err, denied) {
			t.Fatal("write without permit", err)
		}
		op = prepare()
		calls := 0
		allow := func(context.Context) error { calls++; return nil }
		if err := op.Submit(t.Context(), allow); err != nil || calls != 4 {
			t.Fatal("replace", calls, err)
		}
		if op.Submit(t.Context(), allow) == nil || calls != 4 {
			t.Fatal("replayed write")
		}
		for _, stable := range []bool{false, true} {
			ok, err := op.Verify(t.Context(), nil)
			if err != nil || ok != stable {
				t.Fatal("verify", ok, err)
			}
		}
		return
	}
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "create.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
}
