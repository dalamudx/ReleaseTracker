package testfixture

import (
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// RootlessRegistry serves only digest-addressed blobs from the test-owned OCI layout.
func RootlessRegistry(t *testing.T) (string, string) {
	t.Helper()
	pinnedDigest := regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
	dir := os.Getenv("RT_ENGINE_TARGET_DIR")
	if filepath.Dir(dir) != "/data/temp" || !strings.HasPrefix(filepath.Base(dir), "pi-task.") {
		t.Fatal("invalid test directory")
	}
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
	t.Cleanup(srv.Close)
	host := strings.TrimPrefix(srv.URL, "https://")
	certs := filepath.Join(dir, "user/home/.config/containers/certs.d", host)
	if err := os.MkdirAll(certs, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(certs, "ca.crt"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0644); err != nil {
		t.Fatal(err)
	}
	return host, digest
}
