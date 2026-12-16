package deployplan

import (
	"bytes"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/domain/legacyjson"
	"os"
	"reflect"
	"testing"
)

func TestReleasedComposeConfigurations(t *testing.T) {
	path := os.Getenv("RT_COMPOSE_ADMISSION")
	if path == "" {
		t.Skip("requires released native Compose oracle")
	}
	f, e := os.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	d := json.NewDecoder(f)
	d.UseNumber()
	var cases []struct {
		Name, Kind, Fingerprint                  string
		Snapshot, Config, Ref, Payload, Evidence Object
		Targets                                  map[string]string
		Markers, Proofs                          []Object
	}
	if e = d.Decode(&cases); e != nil || len(cases) != 19 {
		t.Fatal("incomplete oracle", e)
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			if !legacyjson.UpgradeSnapshot(c.Snapshot) {
				t.Fatal("ambiguous archived environment type")
			}
			ev, e := ComposeAdmissionEvidence(deployenv.Material{Kind: c.Kind, Config: c.Config}, c.Ref, c.Snapshot, c.Targets, c.Markers, c.Proofs, []byte("fixture"))
			if e != nil {
				t.Fatal(e)
			}
			raw, e := json.Marshal(ev)
			if e != nil {
				t.Fatal(e)
			}
			var got Object
			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.UseNumber()
			if e = decoder.Decode(&got); e != nil {
				t.Fatal(e)
			}
			for key, want := range c.Evidence {
				if !reflect.DeepEqual(got[key], want) {
					t.Fatal("released evidence differs:", key)
				}
			}
			review, e := ReviewTask(4, c.Payload, ev)
			if e != nil || review.Fingerprint != c.Fingerprint {
				t.Fatal("approval fingerprint differs", e)
			}
		})
	}
}
func TestComposeConfigurationsRejectAmbiguousMembers(t *testing.T) {
	member := func(id string) Object {
		return Object{"deployment_environment_type": "podman", "compose_project": "demo", "compose_service": "api", "container_name": "demo-api-" + id, "container_id": id, "image": "alpine:1", "create_config": Object{}}
	}
	for _, tc := range []struct {
		key   string
		value any
	}{{"container_id", "a"}, {"container_name", "demo-api-a"}, {"compose_project", "peer"}, {"deployment_environment_type", "docker"}, {"image", "alpine:2"}, {"create_config", nil}, {"pod_id", "needs-pod-projection"}} {
		a, b := member("a"), member("b")
		b[tc.key] = tc.value
		s := Object{"mode": "docker_compose", "project": "demo", "deployment_environment_type": "podman", "snapshots": []any{a, b}}
		if _, e := ComposeAdmissionEvidence(deployenv.Material{Kind: "podman"}, Object{"mode": "docker_compose", "project": "demo"}, s, map[string]string{"api": "alpine:2"}, nil, nil, []byte("fixture")); e == nil {
			t.Fatal("accepted", tc.key)
		}
	}
}
