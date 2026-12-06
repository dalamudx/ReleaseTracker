package runtimeprobe

import (
	"encoding/pem"
	domain "github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestEngineStrictTLS(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/version" {
			t.Error("unexpected engine request")
			return
		}
		w.Write([]byte(`{"Version":"fixture","ApiVersion":"1.41"}`))
	}))
	defer s.Close()
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})
	m := domain.Material{Kind: "docker", Config: map[string]any{"socket": "tcp://" + s.Listener.Addr().String(), "tls_verify": true}, Secrets: map[string]any{"ca_cert": string(ca)}}
	c, e := NewEngine(m)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	if v, e := c.Version(t.Context()); e != nil || v != "fixture" {
		t.Fatal(v, e)
	}
	cert := s.Certificate()
	if e := cert.VerifyHostname("engine-with-other-name.invalid"); e == nil {
		t.Fatal("unexpected fixture SAN")
	}
	m.Secrets = map[string]any{}
	other, e := NewEngine(m)
	if e != nil {
		t.Fatal(e)
	}
	defer other.Close()
	if _, e = other.Version(t.Context()); e != ErrRequest {
		t.Fatal("untrusted chain", e)
	}
	m.Secrets = map[string]any{"client_key": "unpaired"}
	if _, e = NewEngine(m); e != ErrAuth {
		t.Fatal(e)
	}
}
func TestEngineRejectsPlaintextIP(t *testing.T) {
	for _, kind := range []string{"docker", "podman"} {
		for _, host := range []string{"127.0.0.1", "[::1]", "[fe80::1%25eth0]"} {
			for _, cfg := range []map[string]any{{"socket": "tcp://" + host + ":2375"}, {"socket": "tcp://" + host + ":2375", "tls_verify": false}} {
				if c, e := NewEngine(domain.Material{Kind: kind, Config: cfg}); e != ErrAuth || c != nil {
					t.Fatalf("%s %s: accepted an unverified IP endpoint", kind, host)
				}
			}
		}
	}
}
func TestEngineNativeRouteRequired(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v4.0.0/libpod/version" {
			t.Error("compatibility fallback", r.URL.Path)
		}
		http.NotFound(w, r)
	}))
	defer s.Close()
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})
	c, e := NewEngine(domain.Material{Kind: "podman", Config: map[string]any{"socket": "tcp://" + s.Listener.Addr().String(), "tls_verify": true}, Secrets: map[string]any{"ca_cert": string(ca)}})
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	if _, e = c.Version(t.Context()); e != ErrMissing {
		t.Fatal(e)
	}
}
func TestIsolatedPodman(t *testing.T) {
	path := os.Getenv("RT_ISOLATED_PODMAN")
	if path == "" {
		t.Skip("requires a task-owned isolated Podman service")
	}
	for _, kind := range []string{"docker", "podman"} {
		c, e := NewEngine(domain.Material{Kind: kind, Config: map[string]any{"socket": "unix://" + path}})
		if e != nil {
			t.Fatal(e)
		}
		v, e := c.Version(t.Context())
		if kind == "docker" {
			first, err := c.DockerDaemonID(t.Context())
			second, again := c.DockerDaemonID(t.Context())
			if err != nil || again != nil || first != second || !strings.HasPrefix(first, "podman-compat-v1:") {
				t.Fatal("isolated compatibility endpoint identity is not stable", err, again)
			}
		} else if _, err := c.DockerDaemonID(t.Context()); err != ErrResponse {
			t.Fatal("native Podman used a Docker identity")
		}
		c.Close()
		if e != nil || strings.TrimSpace(v) == "" {
			t.Fatal(kind, e)
		}
	}
}
