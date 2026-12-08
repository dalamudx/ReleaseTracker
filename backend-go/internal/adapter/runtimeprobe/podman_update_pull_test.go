package runtimeprobe

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestPodmanPullRejectsUnverifiedImage(t *testing.T) {
	repo := "registry.test/fixture"
	digest, id := "sha256:"+strings.Repeat("a", 64), strings.Repeat("b", 64)
	pin := repo + "@" + digest
	for _, tc := range []string{"match", "tag", "denied", "error report", "ambiguous report", "changed ID", "wrong repository"} {
		t.Run(tc, func(t *testing.T) {
			posts, gets := 0, 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "POST /libpod/images/pull":
					posts++
					if r.URL.Query().Get("reference") != pin {
						t.Error("did not request approved manifest")
					}
					report := map[string]any{"images": []string{id}}
					if tc == "error report" {
						report["error"] = "registry error"
					}
					if tc == "ambiguous report" {
						report["images"] = []string{id, id}
					}
					json.NewEncoder(w).Encode(report)
				case "GET /libpod/images/" + pin + "/json":
					gets++
					recordID, alias := id, pin
					if tc == "changed ID" {
						recordID = strings.Repeat("c", 64)
					}
					if tc == "wrong repository" {
						alias = "other.test/fixture@" + digest
					}
					json.NewEncoder(w).Encode(map[string]any{"Id": recordID, "RepoDigests": []string{alias}})
				default:
					t.Error(r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			e := Engine{client: srv.Client(), target: srv.URL + "/libpod/version"}
			target := pin
			if tc == "tag" {
				target = repo + ":latest"
			}
			got, err := e.pullPodmanUpdateImage(t.Context(), target, func(context.Context) error {
				if tc == "denied" {
					return errors.New("no permit")
				}
				return nil
			})
			wantPosts, wantGets := 1, 1
			switch tc {
			case "tag", "denied":
				wantPosts, wantGets = 0, 0
			case "error report", "ambiguous report":
				wantGets = 0
			}
			if (err == nil) != (tc == "match") || err != nil && got != "" || err == nil && got != "sha256:"+id || posts != wantPosts || gets != wantGets {
				t.Fatalf("got %q, %v; requests %d/%d", got, err, posts, gets)
			}
		})
	}
}
func TestRootlessPodmanPullApprovedManifest(t *testing.T) {
	e := dedicatedEngine(t)
	dir := os.Getenv("RT_ENGINE_TARGET_DIR")
	layout := filepath.Join(dir, "user", "image")
	index, err := os.ReadFile(filepath.Join(layout, "index.json"))
	if err != nil {
		t.Fatal(err)
	}
	var idx struct{ Manifests []struct{ Digest string } }
	if json.Unmarshal(index, &idx) != nil || len(idx.Manifests) != 1 || !pinnedDigest.MatchString(idx.Manifests[0].Digest) {
		t.Fatal("bad fixture manifest")
	}
	digest := idx.Manifests[0].Digest
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/" {
			w.WriteHeader(200)
			return
		}
		name := filepath.Base(r.URL.Path)
		if !pinnedDigest.MatchString(name) {
			t.Errorf("unexpected unpinned request %q", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		switch filepath.Dir(r.URL.Path) {
		case "/v2/fixture/manifests":
			w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
		case "/v2/fixture/blobs":
			w.Header().Set("Content-Type", "application/octet-stream")
		default:
			http.NotFound(w, r)
			return
		}
		http.ServeFile(w, r, filepath.Join(layout, "blobs", "sha256", strings.TrimPrefix(name, "sha256:")))
	}))
	defer srv.Close()
	host := strings.TrimPrefix(srv.URL, "https://")
	certs := filepath.Join(dir, "user/home/.config/containers/certs.d", host)
	if err := os.MkdirAll(certs, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(certs, "ca.crt"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0644); err != nil {
		t.Fatal(err)
	}
	pin := host + "/fixture@" + digest
	denied := errors.New("permit denied")
	if _, err := e.pullPodmanUpdateImage(t.Context(), pin, func(context.Context) error { return denied }); !errors.Is(err, denied) {
		t.Fatal("missing permit gate", err)
	}
	permit := func(context.Context) error { return nil }
	if id, err := e.pullPodmanUpdateImage(t.Context(), host+"/fixture@sha256:"+strings.Repeat("0", 64), permit); err == nil || id != "" {
		t.Fatal("accepted missing manifest")
	}
	id, err := e.pullPodmanUpdateImage(t.Context(), pin, permit)
	want := "sha256:" + strings.TrimPrefix(os.Getenv("RT_APPROVED_PODMAN_ID"), "sha256:")
	if err != nil || id != want {
		t.Fatalf("native pull: got %q, want %q: %v", id, want, err)
	}
	ref := map[string]any{"mode": "container", "container_id": os.Getenv("RT_ENGINE_CONTAINER")}
	live, err := e.inspectContainer(t.Context(), ref)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := engineReviewSnapshot("podman", live, os.Getenv("RT_ENGINE_IMAGE"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := e.podmanUpdateCreate(t.Context(), snap, pin, id); err == nil || b != nil {
		t.Fatal("accepted a new image environment variable")
	}
	// The same image is eligible if the reviewed spec already supplies that key.
	ref["container_id"] = os.Getenv("RT_RETAINED_CONTAINER")
	live, err = e.inspectContainer(t.Context(), ref)
	if err != nil {
		t.Fatal(err)
	}
	snap, err = engineReviewSnapshot("podman", live, os.Getenv("RT_ENGINE_IMAGE"), nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := e.podmanUpdateCreate(t.Context(), snap, pin, id)
	if err != nil || b["image"] != id || obj(b["env"])["FIXTURE"] != "retained" {
		t.Fatal("approved configuration did not preserve environment", err)
	}
	markers := map[string]any{"releasetracker.io/managed-by": "fixture", "releasetracker.io/schema": "1", "releasetracker.io/target-id": "unit"}
	owner := map[string]string{"releasetracker.io/managed-by": "fixture", "releasetracker.io/schema": "1", "releasetracker.io/target-id": "unit", "releasetracker.io/deployment-id": "1"}
	member := map[string]any{"container_id": ref["container_id"], "name": "retained", "marker_state": "approved_unmanaged", "markers": markers}
	var saved string
	cid, err := e.replacePodmanUpdate(t.Context(), snap, member, pin, pin, id, owner, permit, func(_ context.Context, cid string) error {
		saved = cid
		if os.Getenv("RT_DROP_PODMAN_RECEIPT") == "1" {
			return denied
		}
		return nil
	})
	if os.Getenv("RT_DROP_PODMAN_RECEIPT") == "1" {
		if !errors.Is(err, denied) || cid != "" || !nativeContainerID.MatchString(saved) {
			t.Fatal("receipt did not stop staging", err)
		}
		return
	}
	if err != nil || cid != saved || !nativeContainerID.MatchString(cid) {
		t.Fatal("native staged receipt", err)
	}
	staged, err := e.inspectContainer(t.Context(), map[string]any{"mode": "container", "container_id": cid})
	if err != nil {
		t.Fatal(err)
	}
	seen := false
	vars, _ := obj(staged["Config"])["Env"].([]any)
	for _, v := range vars {
		if v == "FIXTURE=approved" {
			t.Fatal("image default overrode reviewed value")
		}
		if v == "FIXTURE=retained" {
			seen = true
		}
	}
	if !seen || obj(staged["State"])["Running"] != true || strings.TrimPrefix(text(staged["Image"]), "sha256:") != strings.TrimPrefix(id, "sha256:") || !reflect.DeepEqual(obj(staged["Config"])["Entrypoint"], obj(live["Config"])["Entrypoint"]) {
		t.Fatal("candidate image, state or entrypoint differs")
	}
}
