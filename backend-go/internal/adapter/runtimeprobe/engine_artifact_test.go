package runtimeprobe

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

func TestEngineArtifactReads(t *testing.T) {
	id := "sha256:" + strings.Repeat("a", 64)
	digest := "sha256:" + strings.Repeat("b", 64)
	tag := "registry.test/library/unit:2"
	repo := "registry.test/library/unit"
	selected := deployplan.Object{"target": []any{"2", digest}}
	channel := deployplan.Object{"type": "release"}
	for _, tc := range []struct {
		name          string
		member, alias int
		id            string
		calls         int
		same          bool
		err           error
	}{{"matches", 200, 200, id, 2, true, nil}, {"alias moved", 200, 200, digest, 2, false, nil}, {"alias gone", 200, 404, "", 2, false, nil}, {"missing member", 404, 200, id, 1, false, nil}, {"denied", 403, 200, id, 1, false, ErrAuth}} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != "GET" {
					t.Error("write during review")
				}
				status := tc.member
				record := deployplan.SSHImageRecord{ID: id, RepoDigests: []string{repo + "@" + digest}, RepoTags: []string{tag}}
				switch r.URL.Path {
				case "/images/" + id + "/json":
				case "/images/" + tag + "/json":
					status = tc.alias
					record.ID = tc.id
				default:
					t.Error("unexpected inspect path")
				}
				w.WriteHeader(status)
				_ = json.NewEncoder(w).Encode(record)
			}))
			defer srv.Close()
			e := Engine{target: srv.URL + "/version", client: srv.Client()}
			result, err := e.ReadEngineArtifact(t.Context(), selected, channel, "api", tag, tag, []string{id, id})
			if err != tc.err || calls != tc.calls || err == nil && result["same_artifact"] != tc.same {
				t.Fatal(err, calls, result)
			}
		})
	}
}

func dedicatedEngine(t *testing.T) *Engine {
	t.Helper()
	dir := os.Getenv("RT_ENGINE_TARGET_DIR")
	if dir == "" {
		t.Skip("requires task-owned engine")
	}
	if filepath.Dir(dir) != "/data/temp" || !strings.HasPrefix(filepath.Base(dir), "pi-task.") {
		t.Fatal("invalid fixture directory")
	}
	kind := os.Getenv("RT_ENGINE_KIND")
	socket := filepath.Join(dir, "native.sock")
	if kind == "docker" {
		socket = filepath.Join(dir, "socket/docker.sock")
	} else if kind != "podman" {
		t.Fatal("invalid fixture runtime")
	}
	m := runtimeconn.Material{Kind: kind, Config: map[string]any{"socket": "unix://" + socket}}
	e, err := NewEngine(m)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	return e
}

func TestDedicatedEngineArtifact(t *testing.T) {
	e := dedicatedEngine(t)
	id := "sha256:" + strings.TrimPrefix(os.Getenv("RT_ARTIFACT_IMAGE_ID"), "sha256:")
	if !pinnedDigest.MatchString(id) {
		t.Fatal("invalid fixture ID")
	}
	ref := os.Getenv("RT_ARTIFACT_TAG")
	selected := deployplan.Object{"target": []any{"1.0", "sha256:" + strings.Repeat("c", 64)}}
	result, err := e.ReadEngineArtifact(t.Context(), selected, deployplan.Object{"type": "release"}, "", ref, ref, []string{id})
	if err != nil || result["same_artifact"] != false || !reflect.DeepEqual(result["image_ids"], []any{id}) || !reflect.DeepEqual(result["aliases"], []any{"1.0"}) {
		t.Fatal("engine artifact evidence differs", err, result)
	}
}
