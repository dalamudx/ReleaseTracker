package runtimeprobe

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

func TestDedicatedPodmanComposeRelations(t *testing.T) {
	dir := os.Getenv("RT_NATIVE_COMPOSE_DIR")
	if dir == "" {
		t.Skip("requires native pod fixture")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	var expected struct {
		Members []struct {
			Name, ID string
			Relation map[string]any
		}
	}
	if err = json.Unmarshal(raw, &expected); err != nil || len(expected.Members) != 3 {
		t.Fatal("incomplete released group", err)
	}
	e, err := NewEngine(runtimeconn.Material{Kind: "podman", Config: map[string]any{"socket": "unix://" + filepath.Join(dir, "native.sock")}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	frozen, err := os.ReadFile(filepath.Join(dir, "replay", "pod.json"))
	if err != nil {
		t.Fatal(err)
	}
	replay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/libpod/pods/"+text(expected.Members[1].Relation["pod_id"])+"/json" {
			t.Error(r.Method, r.URL.Path)
		}
		w.Write(frozen)
	}))
	defer replay.Close()
	copyEngine := Engine{target: replay.URL + "/libpod/version", client: replay.Client()}
	for _, m := range expected.Members {
		c, err := e.inspectContainer(t.Context(), map[string]any{"mode": "container", "container_id": m.ID})
		if err != nil {
			t.Fatal(err)
		}
		labels := engineComposeLabels(c, true)
		sameBytes, err := copyEngine.composePodRelation(t.Context(), c, labels)
		if err != nil || !reflect.DeepEqual(sameBytes, m.Relation) {
			t.Fatal("frozen native response differs from 1.1.19", m.Name, err)
		}
		r, err := e.composePodRelation(t.Context(), c, labels)
		for _, relation := range []map[string]any{r, m.Relation} {
			if ns, ok := relation["pod_shared_namespaces"].([]any); ok {
				sort.Slice(ns, func(i, j int) bool { return text(ns[i]) < text(ns[j]) })
			}
		}
		if err != nil || !reflect.DeepEqual(r, m.Relation) {
			t.Fatalf("member %s relation differs: %v (%v), want %v", m.Name, r, err, m.Relation)
		}
	}
}

func TestComposePodRejectsStaleParent(t *testing.T) {
	pod, id := strings.Repeat("a", 64), strings.Repeat("b", 64)
	for _, tc := range []string{"ok", "recreated", "removed", "denied"} {
		t.Run(tc, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != "/libpod/pods/"+pod+"/json" {
					t.Error(r.Method, r.URL.Path)
				}
				if tc == "denied" {
					http.Error(w, "denied", 403)
					return
				}
				p := map[string]any{"Id": pod, "Name": "parent", "Containers": []any{map[string]any{"Id": id, "Name": "api"}}}
				if tc == "recreated" {
					p["Id"] = strings.Repeat("c", 64)
				}
				if tc == "removed" {
					p["Containers"] = []any{}
				}
				json.NewEncoder(w).Encode(p)
			}))
			defer s.Close()
			e := Engine{client: s.Client(), target: s.URL + "/libpod/version"}
			r, err := e.composePodRelation(t.Context(), map[string]any{"Id": id, "Name": "api", "Pod": pod}, nil)
			if (err == nil) != (tc == "ok") || (r != nil) != (tc == "ok") {
				t.Fatal(r, err)
			}
		})
	}
}
