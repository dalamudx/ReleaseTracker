package deployplan

import (
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/domain/legacyjson"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestContainerAdmissionScope(t *testing.T) {
	m := deployenv.Material{Kind: "podman", Config: Object{}}
	ref := Object{"mode": "container", "container_name": "unit"}
	snapshot := Object{"container_name": "unit", "container_id": "fixture-id", "deployment_environment_type": "podman", "image": "nginx:1", "create_config": Object{"image": "nginx:1", "environment": []any{"TEST=private-value"}}}
	review := func() (Evidence, error) {
		return ContainerAdmissionEvidence(m, ref, snapshot, "nginx:2", nil, nil, nil, []byte("test"))
	}
	ev, err := review()
	if err != nil {
		t.Fatal(err)
	}
	wire, err := json.Marshal(ev)
	if err != nil || strings.Contains(string(wire), "private-value") {
		t.Fatal("private configuration escaped")
	}
	for _, tc := range []struct {
		field string
		value any
	}{{"deployment_environment_type", "docker"}, {"container_name", "peer"}, {"mode", "docker_compose"}, {"pod_id", "pod"}, {"snapshots", []any{}}, {"create_config", nil}} {
		old, present := snapshot[tc.field]
		snapshot[tc.field] = tc.value
		if _, err := review(); err != ErrEvidence {
			t.Fatal(tc.field, "accepted", err)
		}
		if present {
			snapshot[tc.field] = old
		} else {
			delete(snapshot, tc.field)
		}
	}
}
func TestReleasedContainerAdmission(t *testing.T) {
	path := os.Getenv("RT_CONTAINER_ADMISSION")
	if path == "" {
		t.Skip("requires released admission oracle")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	d := json.NewDecoder(f)
	d.UseNumber()
	var cases []struct {
		Name, Kind, Target, Fingerprint string
		Config, Ref, Snapshot, Payload  Object
		Digest                          *string
		Markers, Proofs                 []Object
		Evidence                        Evidence
	}
	if err := d.Decode(&cases); err != nil || len(cases) != 10 {
		t.Fatal("incomplete oracle", err)
	}
	for _, v := range cases {
		t.Run(v.Name, func(t *testing.T) {
			if !legacyjson.UpgradeSnapshot(v.Snapshot) {
				t.Fatal("ambiguous archived environment type")
			}
			ev, err := ContainerAdmissionEvidence(deployenv.Material{Kind: v.Kind, Config: v.Config}, v.Ref, v.Snapshot, v.Target, v.Digest, v.Markers, v.Proofs, []byte("fixture"))
			if err != nil {
				t.Fatal(err)
			}
			got, _ := json.Marshal(ev)
			want, _ := json.Marshal(v.Evidence)
			var actualJSON, wantJSON any
			if json.Unmarshal(got, &actualJSON) != nil || json.Unmarshal(want, &wantJSON) != nil || !reflect.DeepEqual(actualJSON, wantJSON) {
				t.Fatalf("projection differs: got %s want %s", got, want)
			}
			review, err := ReviewTask(4, v.Payload, ev)
			if err != nil || review.Fingerprint != v.Fingerprint {
				t.Fatal("approval fingerprint differs", err)
			}
		})
	}
}
