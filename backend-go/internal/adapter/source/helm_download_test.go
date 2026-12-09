package source

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/discovery"
)

func TestDownloadHelmChartVerifiesDigest(t *testing.T) {
	archive := []byte("fake-tgz-chart-payload")
	sum := sha256.Sum256(archive)
	digest := hex.EncodeToString(sum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.yaml":
			w.Write([]byte("apiVersion: v1\nentries:\n  demo:\n    - version: 1.2.3\n      digest: " + digest + "\n      urls:\n        - charts/demo-1.2.3.tgz\n"))
		case "/charts/demo-1.2.3.tgz":
			w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	s := discovery.Source{Kind: "helm", Repo: srv.URL, Chart: "demo"}
	got, err := DownloadHelmChart(t.Context(), s, "1.2.3", "sha256:"+digest, srv.Client().Transport)
	if err != nil || string(got) != string(archive) {
		t.Fatalf("DownloadHelmChart valid: err=%v len=%d", err, len(got))
	}
	if _, err := DownloadHelmChart(t.Context(), s, "1.2.3", "sha256:"+strings.Repeat("0", 64), srv.Client().Transport); err == nil {
		t.Fatal("expected digest mismatch to be rejected")
	}
}
