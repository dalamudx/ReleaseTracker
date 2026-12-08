package runtimeprobe

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

func TestOwnedPortainerPodmanIdentity(t *testing.T) {
	dir := os.Getenv("RT_PORTAINER_PODMAN_DIR")
	if dir == "" {
		t.Skip("requires disposable CE on Podman")
	}
	if filepath.Dir(dir) != "/data/temp" || !strings.HasPrefix(filepath.Base(dir), "pi-task.") || os.Getenv("RT_RUN_REAL_PORTAINER_TESTS") != "1" {
		t.Fatal("invalid fixture scope")
	}
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(b))
	}
	base := read("replay/base")
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" {
		t.Fatal("expected loopback test endpoint")
	}
	var route struct{ Id int64 }
	if json.Unmarshal([]byte(read("replay/route.json")), &route) != nil || route.Id <= 0 {
		t.Fatal("invalid fixture endpoint")
	}
	want := read("identity")
	if !strings.HasPrefix(want, "podman-compat-v1:") {
		t.Fatal("expected verified Podman route")
	}
	p, err := NewPortainer(runtimeconn.Material{Kind: "portainer", Config: map[string]any{"base_url": base, "endpoint_id": route.Id}, Secrets: map[string]any{"api_key": read("key")}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	for range 3 {
		got, err := p.StackEngineIdentity(t.Context(), route.Id)
		if err != nil || got != want {
			t.Fatal("unstable or incompatible engine identity", err)
		}
	}
}
