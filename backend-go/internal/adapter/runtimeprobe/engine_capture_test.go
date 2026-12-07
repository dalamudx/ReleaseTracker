package runtimeprobe

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

func TestReleasedEngineCapture(t *testing.T) {
	file := os.Getenv("RT_ENGINE_CAPTURE")
	if file == "" {
		t.Skip("requires engine-capture oracle")
	}
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Kind, Name          string
		State               string
		Container, Snapshot map[string]any
		Create              map[string]any `json:"native_create"`
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if d.Decode(&cases) != nil || len(cases) != 23 {
		t.Fatal("invalid capture oracle")
	}
	for _, c := range cases {
		t.Run(c.Kind+"/"+c.Name, func(t *testing.T) {
			if c.Name == "isolated-native" {
				e, err := NewEngine(runtimeconn.Material{Kind: "podman", Config: map[string]any{"socket": "unix://" + os.Getenv("RT_CAPTURE_SOCKET")}})
				if err != nil {
					t.Fatal(err)
				}
				defer e.Close()
				c.Container, err = e.inspectContainer(t.Context(), map[string]any{"mode": "container", "container_id": c.Snapshot["container_id"]})
				if err != nil {
					t.Fatal(err)
				}
				image, err := e.containerImage(t.Context(), c.Container)
				if err != nil || image != c.Snapshot["image"] {
					t.Fatal("native image differs", err)
				}
				live, err := e.readContainerReview(t.Context(), map[string]any{"mode": "container", "container_id": c.Container["Id"], "container_name": "fixture"})
				if err != nil {
					t.Fatal(err)
				}
				ev, err := deployplan.ContainerAdmissionEvidence(runtimeconn.Material{Kind: c.Kind}, map[string]any{"mode": "container", "container_name": "fixture"}, live, "fixture:next", nil, nil, nil, []byte("fixture"))
				if err != nil || c.State == "" || ev.Configuration["runtime_configuration"] != c.State {
					t.Fatal("live admission state differs", err)
				}
				member := map[string]any{"container_id": c.Container["Id"], "name": "fixture", "marker_state": "managed", "markers": map[string]any{"releasetracker.io/managed-by": "installation", "releasetracker.io/target-id": "executor:4", "releasetracker.io/schema": "1"}}
				_, resolved, err := e.podmanRecoveryPreflight(t.Context(), map[string]any{"mode": "container", "container_name": "fixture"}, c.Snapshot, member)
				if err != nil || resolved != obj(c.Snapshot["recovery_evidence"])["image_id"] {
					t.Fatal("native recovery preflight failed", err)
				}
				var info struct {
					Host struct{ CgroupVersion string }
				}
				if err := e.getJSON(t.Context(), strings.TrimSuffix(e.target, "/version")+"/info", &info); err != nil {
					t.Fatal(err)
				}
				body, err := podmanRecoveryBody(c.Snapshot, resolved, info.Host.CgroupVersion)
				if err != nil {
					t.Fatal("invalid native create", err)
				}
				for k, v := range c.Create {
					// The released SDK emits a scalar here; Podman 5.4.2 requires argv.
					if k == "entrypoint" {
						if arg, ok := v.(string); ok {
							v = []any{arg}
						}
					}
					if !reflect.DeepEqual(v, body[k]) {
						t.Errorf("native create differs in %s", k)
					}
				}
				for k := range body {
					if _, ok := c.Create[k]; !ok {
						t.Errorf("unexpected native field %s", k)
					}
				}
				if output := os.Getenv("RT_NATIVE_CREATE"); output != "" && !t.Failed() {
					b, err := json.Marshal(body)
					if err != nil {
						t.Fatal(err)
					}
					if err = os.WriteFile(output, b, 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			before, _ := json.Marshal(c.Container)
			got, err := captureHostConfig(c.Container)
			after, _ := json.Marshal(c.Container)
			if !bytes.Equal(before, after) {
				t.Fatal("capture changed inspect input")
			}
			if (err != nil) != (c.Snapshot == nil) || err == nil && !reflect.DeepEqual(got, c.Snapshot["host_config"]) {
				t.Fatal("captured host configuration differs", err)
			}
			if c.Snapshot != nil {
				got, err := engineReviewSnapshot(c.Kind, c.Container, text(c.Snapshot["image"]), obj(c.Snapshot["engine_identity"]))
				if err != nil {
					t.Fatal(err)
				}
				ev, err := deployplan.ContainerAdmissionEvidence(runtimeconn.Material{Kind: c.Kind}, map[string]any{"mode": "container", "container_name": "fixture"}, got, "fixture:next", nil, nil, nil, []byte("fixture"))
				if err != nil || c.State == "" || ev.Configuration["runtime_configuration"] != c.State {
					t.Fatal("private admission state differs", err)
				}
				for _, key := range []string{"runtime_type", "image", "container_name", "container_id", "engine_identity", "create_config", "recovery_evidence", "network_config", "host_config", "pod_relation_payload"} {
					if !reflect.DeepEqual(got[key], c.Snapshot[key]) {
						t.Errorf("release differs in %s", key)
					}
				}
			}
		})
	}
}
