package runtimeprobe

import (
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

// Forward authenticated reads to the isolated Podman Unix service.
func TestDedicatedPodmanMTLSInspect(t *testing.T) {
	if os.Getenv("RT_ENGINE_KIND") != "podman" {
		t.Skip("requires isolated native Podman")
	}
	native := dedicatedEngine(t)
	id := os.Getenv("RT_ENGINE_CONTAINER")
	if !nativeContainerID.MatchString(id) {
		t.Fatal("missing fixture ID")
	}
	path := "/v4.0.0/libpod/containers/" + id + "/json"
	var forwarded atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.RequestURI() != path || len(r.TLS.VerifiedChains) == 0 {
			t.Error("unexpected native request")
			w.WriteHeader(403)
			return
		}
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, "http://localhost"+path, nil)
		if err != nil {
			t.Error(err)
			w.WriteHeader(500)
			return
		}
		resp, err := native.client.Do(req)
		if err != nil {
			t.Error(err)
			w.WriteHeader(502)
			return
		}
		defer resp.Body.Close()
		forwarded.Add(1)
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	defer srv.Close()
	addr := srv.Listener.Addr().(*net.TCPAddr)
	host, ca, _ := issueEngineTestCert(t, x509.ExtKeyUsageServerAuth, addr.IP)
	_, cert, key := issueEngineTestCert(t, x509.ExtKeyUsageClientAuth)
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM([]byte(cert))
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{host}, ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert}
	srv.StartTLS()
	for _, mode := range []string{"no-client", "untrusted-server", "valid"} {
		secrets := map[string]any{"ca_cert": ca}
		if mode != "no-client" {
			secrets["client_cert"], secrets["client_key"] = cert, key
		}
		if mode == "untrusted-server" {
			secrets["ca_cert"] = cert
		}
		e, err := NewEngine(runtimeconn.Material{Kind: "podman", Config: map[string]any{"socket": "tcp://" + addr.String(), "tls_verify": true}, Secrets: secrets})
		if err != nil {
			t.Fatal(err)
		}
		row, err := e.inspectContainer(t.Context(), map[string]any{"mode": "container", "container_id": id})
		e.Close()
		if mode != "valid" {
			if err == nil || forwarded.Load() != 0 {
				t.Fatal("untrusted client or server accepted", mode)
			}
			continue
		}
		if err != nil || row["Id"] != id || strings.TrimPrefix(text(row["Image"]), "sha256:") != strings.TrimPrefix(os.Getenv("RT_ARTIFACT_IMAGE_ID"), "sha256:") || obj(row["State"])["Running"] != true || forwarded.Load() != 1 {
			t.Fatal("native inspection mismatch", err)
		}
	}
}
