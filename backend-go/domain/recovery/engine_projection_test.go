package recovery

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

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
	if err := d.Decode(&cases); err != nil || len(cases) != 13 {
		t.Fatal("invalid released projection cases", err)
	}
	for i, c := range cases {
		var compare Comparison
		if c.Snapshot["mode"] == "docker_compose" {
			compare, err = CompareDockerCompose(c.Live, c.Snapshot)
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
			if strings.HasPrefix(line.Path, "/networks/endpoints/net/aliases/") {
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
	live := Object{"container_id": "live", "runtime_type": "docker", "create_config": config}
	saved := Object{"container_id": "saved", "runtime_type": "docker", "create_config": Object{"image": "nginx:1", "environment": []any{"A=fixture-saved"}}}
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
	for _, invalid := range []Object{nil, {"runtime_type": "podman", "container_id": "live"}, {"runtime_type": "docker", "container_id": "live", "mode": "docker_compose"}} {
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
