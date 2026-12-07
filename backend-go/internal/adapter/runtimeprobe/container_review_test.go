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
	s, err := e.readContainerReview(t.Context(), ref)
	if err != nil {
		t.Fatal(err)
	}
	ev, err := deployplan.ContainerAdmissionEvidence(m, ref, s, "fixture:old", nil, nil, nil, []byte("fixture"))
	if err != nil || ev.Configuration["runtime_configuration"] != read("admission-state") {
		t.Fatal("live Docker admission state differs", err)
	}
}

func TestContainerReviewRejectsDrift(t *testing.T) {
	for _, tc := range []string{"stable", "replaced", "host-config", "daemon"} {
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
				default:
					t.Error(r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer s.Close()
			e := Engine{target: s.URL + "/version", client: s.Client()}
			snap, err := e.readContainerReview(t.Context(), map[string]any{"mode": "container", "container_name": "fixture"})
			if (snap != nil) != (tc == "stable") || (err == nil) != (tc == "stable") || reads != 2 {
				t.Fatal("unexpected review result", err, reads)
			}
		})
	}
}
