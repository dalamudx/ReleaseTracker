package runtimeprobe

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

func fixtureContainerAdmission(t *testing.T, e *Engine, m runtimeconn.Material, ref map[string]any, tag string) (deployplan.Evidence, error) {
	t.Helper()
	v, err := e.containerAdmission(t.Context(), m, ref, []byte("fixture"), deployplan.BoundServices{"": {Selection: "replace_tag_on_current_image", Reference: "tag", Tag: tag}})
	return v.evidence, err
}
func TestDedicatedDockerAdmissionState(t *testing.T) {
	dir := os.Getenv("RT_DOCKER_ADMISSION_DIR")
	if dir == "" {
		t.Skip("requires dedicated DinD")
	}
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	m := runtimeconn.Material{Kind: "docker", Config: map[string]any{"socket": read("socket")}}
	e, err := NewEngine(m)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ref := map[string]any{"mode": "container", "container_name": "fixture"}
	ev, err := fixtureContainerAdmission(t, e, m, ref, "old")
	if err != nil || ev.Configuration["runtime_configuration"] != read("admission-state") {
		t.Fatal("live Docker admission state differs", err)
	}
	ref = map[string]any{"mode": "docker_compose", "project": "review"}
	snap, err := e.dockerComposeReview(t.Context(), ref)
	if err != nil {
		t.Fatal(err)
	}
	group, err := deployplan.ComposeAdmissionEvidence(m, ref, snap, map[string]string{"api": "fixture:new"}, nil, nil, []byte("fixture"))
	if err != nil || group.Configuration["runtime_configuration"] != read("compose-state") {
		t.Fatal("live Compose member order or protected configuration differs", err)
	}
}

func TestContainerReviewRejectsDrift(t *testing.T) {
	for _, tc := range []string{"stable", "replaced", "host-config", "daemon", "digest"} {
		t.Run(tc, func(t *testing.T) {
			reads, infos := 0, 0
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Error(r.Method)
				}
				switch r.URL.Path {
				case "/info":
					infos++
					id := "daemon-01"
					if infos == 2 && tc == "daemon" {
						id = "daemon-02"
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"ID": id})
				case "/containers/fixture/json":
					reads++
					id := strings.Repeat("a", 64)
					if reads == 2 && tc == "replaced" {
						id = strings.Repeat("b", 64)
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"Id": id, "Name": "/fixture", "Image": strings.Repeat("f", 64), "Config": map[string]any{"Image": "fixture:1"}, "HostConfig": map[string]any{"ReadonlyRootfs": reads == 2 && tc == "host-config"}})
				case "/images/sha256:" + strings.Repeat("f", 64) + "/json":
					digest := "sha256:" + strings.Repeat("c", 64)
					if reads == 2 && tc == "digest" {
						digest = "sha256:" + strings.Repeat("e", 64)
					}
					_ = json.NewEncoder(w).Encode(deployplan.SSHImageRecord{ID: "sha256:" + strings.Repeat("f", 64), RepoDigests: []string{"fixture@" + digest}})
				default:
					t.Error(r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer s.Close()
			e := Engine{target: s.URL + "/version", client: s.Client()}
			ev, err := fixtureContainerAdmission(t, &e, runtimeconn.Material{Kind: "docker"}, map[string]any{"mode": "container", "container_name": "fixture"}, "2")
			if (ev.Runtime != "") != (tc == "stable") || (err == nil) != (tc == "stable") || reads != 2 {
				t.Fatal("unexpected review result", err, reads)
			}
		})
	}
}
