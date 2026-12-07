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
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

func TestDedicatedPodmanComposeRelations(t *testing.T) {
	dir := os.Getenv("RT_NATIVE_COMPOSE_DIR")
	if dir == "" {
		t.Skip("requires native pod fixture")
	}
	f, err := os.Open(filepath.Join(dir, "expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	d := json.NewDecoder(f)
	d.UseNumber()
	var expected struct {
		State         map[string]any
		CanonicalHash string `json:"canonical_hash"`
		Members       []struct {
			Name, ID string
			Relation map[string]any
		}
	}
	if err = d.Decode(&expected); err != nil || len(expected.Members) != 3 {
		t.Fatal("incomplete released group", err)
	}
	e, err := NewEngine(runtimeconn.Material{Kind: "podman", Config: map[string]any{"socket": "unix://" + filepath.Join(dir, "native.sock")}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	rows := obj(expected.State["artifacts"])["members"].([]any)
	if len(rows) != len(expected.Members) || expected.CanonicalHash == "" {
		t.Fatal("incomplete reference state")
	}
	snap, err := e.composeReview(t.Context(), map[string]any{"mode": "docker_compose", "project": "review"})
	if err != nil {
		t.Fatal(err)
	}
	members := snap["snapshots"].([]any)
	if len(members) != len(rows) {
		t.Fatal("unexpected group size")
	}
	for i, m := range expected.Members {
		row := obj(members[i])
		if row["container_id"] != m.ID || row["container_name"] != m.Name {
			t.Fatal("unexpected group member", i)
		}
		r := obj(row["pod_relation_payload"])
		if !reflect.DeepEqual(r, m.Relation) {
			t.Fatalf("member %s relation differs: %v, want %v", m.Name, r, m.Relation)
		}
		for field, artifact := range map[string]string{"recovery_evidence": "recovery", "host_config": "preserved_host_config"} {
			if !reflect.DeepEqual(row[field], obj(rows[i])[artifact]) {
				t.Fatal("artifact differs", m.Name, field)
			}
		}
		config, err := recovery.ProjectEngineContainer(row)
		if err != nil {
			t.Fatal(err)
		}
		obj(config["create_config"])["image"] = row["image"]
		want := obj(obj(expected.State["configuration"])["containers"])[m.Name]
		if !reflect.DeepEqual(config, want) {
			t.Fatal("member configuration differs", m.Name)
		}
	}
	ev, err := deployplan.ComposeAdmissionEvidence(runtimeconn.Material{Kind: "podman"}, map[string]any{"mode": "docker_compose", "project": "review"}, snap, map[string]string{"api": "fixture:new"}, nil, nil, []byte("fixture"))
	if err != nil || ev.Configuration["runtime_configuration"] != expected.CanonicalHash {
		t.Fatal("full native Compose state differs", err)
	}
}

func TestComposePodNamespaceEvidence(t *testing.T) {
	e := Engine{target: "/libpod/version"}
	state := func(names ...any) string {
		t.Helper()
		c := map[string]any{}
		if names != nil {
			c["SharedNamespaces"] = names
		}
		r, err := e.composePodRelation(t.Context(), c, nil)
		if err != nil {
			t.Fatal(err)
		}
		hash, err := deployplan.ProtectedState([]byte("fixture"), r)
		if err != nil {
			t.Fatal(err)
		}
		return hash
	}
	base := state("uts", "ipc", "net")
	if base != state("ipc", "net", "uts") {
		t.Fatal("order changed deployment evidence")
	}
	if base == state("ipc", "net") || base == state("ipc", "net", "pid") || base == state("ipc", "net", "uts", "pid") || state() == state([]any{}...) {
		t.Fatal("distinct namespace evidence collapsed")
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
