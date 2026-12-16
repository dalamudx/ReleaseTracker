package recovery

import (
	"bytes"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend/domain/legacyjson"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestPodmanBridgeReview(t *testing.T) {
	ep := Object{"NetworkID": "net-id", "IPAddress": "10.0.1.2", "MacAddress": "02:00:00:00:00:02"}
	network := Object{"network_mode": "bridge", "endpoints": Object{"web": ep}}
	snap := Object{"deployment_environment_type": "podman", "container_id": "current", "create_config": Object{}, "network_config": network}
	review := func() Diff {
		c, err := CompareEngineContainer(snap, snap)
		if err != nil {
			t.Fatal(err)
		}
		d, err := c.Review([]byte("fixture"), nil, nil, nil, 1)
		if err != nil || d.Fingerprint == nil || len(d.Lines) != 0 {
			t.Fatal(d, err)
		}
		return d
	}
	legacy := review()
	ep["IPAddress"] = "10.0.1.3"
	if !legacy.PinsObserved || *legacy.Fingerprint == *review().Fingerprint {
		t.Fatal("unproven address not covered by warning and confirmation")
	}
	network["dynamic_bridge"] = true
	dynamic := review()
	ep["IPAddress"] = "10.0.1.4"
	if dynamic.PinsObserved || *dynamic.Fingerprint != *review().Fingerprint {
		t.Fatal("dynamic address became a binding")
	}
	network["bridge_policies"] = Object{"web": "mac"}
	fixed := review()
	ep["MacAddress"] = "02:00:00:00:00:03"
	if fixed.PinsObserved || *fixed.Fingerprint == *review().Fingerprint {
		t.Fatal("static MAC not covered by confirmation")
	}
}

func TestPodmanBridgeComposeReview(t *testing.T) {
	ep := Object{"NetworkID": "network", "IPAddress": "10.0.1.2", "MacAddress": "02:00:00:00:00:02"}
	network := Object{"network_mode": "bridge", "endpoints": Object{"web": ep}, "bridge_policies": Object{"web": "dynamic"}}
	member := Object{"deployment_environment_type": "podman", "container_id": "current", "container_name": "web", "create_config": Object{}, "network_config": network,
		"pod_id": "pod", "pod_relation_payload": Object{"pod_create_infra": true, "pod_shared_namespaces": []any{"ipc"}}}
	group := Object{"deployment_environment_type": "podman", "mode": "docker_compose", "project": "group", "snapshots": []any{member}}
	review := func() Diff {
		t.Helper()
		c, err := CompareEngineCompose("podman", group, group)
		if err != nil {
			t.Fatal(err)
		}
		d, err := c.Review([]byte("fixture"), nil, nil, nil, 1)
		if err != nil || d.Fingerprint == nil {
			t.Fatal(err)
		}
		return d
	}
	before := review()
	ep["IPAddress"] = "10.0.1.3"
	if before.PinsObserved || *before.Fingerprint != *review().Fingerprint {
		t.Fatal("member's dynamic address projected as a static pod address")
	}
	delete(network, "bridge_policies")
	if !review().PinsObserved {
		t.Fatal("missing group warning for observed addresses")
	}
}

func TestReleasedEngineContainerProjection(t *testing.T) {
	path := os.Getenv("RT_ENGINE_PROJECTION")
	if path == "" {
		t.Skip("requires released engine projection oracle")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Snapshot, Expected, Live, Executor, Connection Object
		Review                                         Diff
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if err := d.Decode(&cases); err != nil || len(cases) != 17 {
		t.Fatal("invalid released projection cases", err)
	}
	for i, c := range cases {
		if !legacyjson.UpgradeSnapshot(c.Executor) || !legacyjson.UpgradeSnapshot(c.Live) || !legacyjson.UpgradeSnapshot(c.Snapshot) {
			t.Fatal("ambiguous archived environment type")
		}
		var compare Comparison
		if c.Snapshot["mode"] == "docker_compose" {
			compare, err = CompareEngineCompose(c.Executor["deployment_environment_type"].(string), c.Live, c.Snapshot)
		} else {
			before, _ := json.Marshal(c.Snapshot)
			got, e := ProjectEngineContainer(c.Snapshot)
			after, _ := json.Marshal(c.Snapshot)
			if e != nil || !reflect.DeepEqual(got, c.Expected) || string(before) != string(after) {
				t.Fatal("engine projection mismatch or mutated input", i, e)
			}
			compare, err = CompareEngineContainer(c.Live, c.Snapshot)
		}
		if err != nil {
			t.Fatal(i, err)
		}
		review, err := compare.Review([]byte("fixture"), c.Executor, c.Connection, c.Snapshot, 9)
		// The preview masks network alias values; their paths and the private review fingerprint still match.
		for j, line := range c.Review.Lines {
			if strings.HasPrefix(line.Path, "/networks/endpoints/net/aliases/") || strings.HasSuffix(line.Path, "/hostname") {
				c.Review.Lines[j].Value = "***REDACTED***"
				c.Review.Lines[j].Redacted = true
			}
		}
		if err != nil || !reflect.DeepEqual(review, c.Review) || review.Fingerprint == nil {
			t.Fatalf("released native recovery review mismatch %d (fingerprint=%t, lines=%t): %v", i, reflect.DeepEqual(review.Fingerprint, c.Review.Fingerprint), reflect.DeepEqual(review.Lines, c.Review.Lines), err)
		}
	}
}

func TestEngineReviewBindsLiveIdentityAndHiddenChanges(t *testing.T) {
	config := Object{"image": "nginx:2", "environment": []any{"A=fixture-private"}}
	live := Object{"container_id": "live", "deployment_environment_type": "docker", "create_config": config}
	saved := Object{"container_id": "saved", "deployment_environment_type": "docker", "create_config": Object{"image": "nginx:1", "environment": []any{"A=fixture-saved"}}}
	sign := func() string {
		t.Helper()
		c, err := CompareEngineContainer(live, saved)
		if err != nil {
			t.Fatal(err)
		}
		d, err := c.Review([]byte("fixture"), Object{}, Object{}, saved, 1)
		b, _ := json.Marshal(d)
		if err != nil || d.Fingerprint == nil || d.Scope != "container_configuration" || bytes.Contains(b, []byte("fixture-")) || !bytes.Contains(b, []byte("***REDACTED***")) {
			t.Fatal("unsafe native review", err)
		}
		return *d.Fingerprint
	}
	before := sign()
	live["container_id"] = "recreated"
	recreated := sign()
	config["environment"] = []any{"A=fixture-changed"}
	if before == recreated || recreated == sign() {
		t.Fatal("stale native fingerprint")
	}
	for _, invalid := range []Object{nil, {"deployment_environment_type": "podman", "container_id": "live"}, {"deployment_environment_type": "docker", "container_id": "live", "mode": "docker_compose"}} {
		if _, err := CompareEngineContainer(invalid, saved); err == nil {
			t.Fatal("missing or unrelated live evidence accepted")
		}
	}
}
func TestEngineProjectionRejectsMalformedEndpoint(t *testing.T) {
	for _, data := range []any{"bad", Object{"Aliases": "bad"}, Object{"Links": []any{1}}, Object{"IPAMConfig": true}} {
		if _, err := ProjectEngineContainer(Object{"create_config": Object{}, "network_config": Object{"endpoints": Object{"net": data}}}); err == nil {
			t.Fatal("malformed endpoint was accepted")
		}
	}
}

func TestPodmanGroupReviewRequiresCurrentMembersAndMarkers(t *testing.T) {
	labels := Object{"io.podman.compose.project": "group", "com.docker.compose.service": "api", "io.podman.compose.container-number": "2"}
	markers := Object{"releasetracker.io/managed-by": "instance", "releasetracker.io/target-id": "target", "releasetracker.io/schema": "1"}
	group := Object{"project": "group", "deployment_environment_type": "podman", "mode": "docker_compose", "snapshots": []any{Object{"deployment_environment_type": "podman", "container_name": "api-2", "container_id": "current", "create_config": Object{"labels": labels}}}}
	member := Object{"container_id": "current", "name": "api-2", "project": "group", "service": "api", "replica": "2", "marker_state": "approved_unmanaged", "markers": markers}
	matches := func() bool {
		c, err := CompareEngineCompose("podman", group, group)
		if err != nil {
			t.Fatal(err)
		}
		return c.MatchesPodmanGroup([]Object{member})
	}
	if !matches() {
		t.Fatal("rejected recorded unmanaged member")
	}
	for key, value := range (Object{"container_id": "old", "replica": "3", "name": "peer", "service": "worker", "marker_state": "unexpected"}) {
		old := member[key]
		member[key] = value
		if matches() {
			t.Fatal("accepted changed member", key)
		}
		member[key] = old
	}
	labels["releasetracker.io/schema"] = "1"
	if matches() {
		t.Fatal("accepted partially marked member")
	}
	member["marker_state"] = "managed"
	if matches() {
		t.Fatal("accepted incomplete owner")
	}
	for k, v := range markers {
		labels[k] = v
	}
	if !matches() {
		t.Fatal("rejected managed member")
	}
}
