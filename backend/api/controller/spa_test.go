package controller

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestStaticFrontendIndexAndAssets(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{"index.html": "<script></script>", "assets/app.js": "app"} {
		if err := os.WriteFile(filepath.Join(root, path), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(filepath.Join(root, "index.html"), filepath.Join(root, "alias.html")); err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	RegisterStaticFrontend(r, root, nil)
	for _, tc := range []struct {
		path, content string
		status        int
	}{
		{"/assets/app.js", "app", 200},
		{"/assets/missing.js", "", 404},
		{"/index.html", "<script nonce=", 200},
		{"/alias.html", "<script nonce=", 200},
		{"/trackers", "<script nonce=", 200},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.content) {
			t.Errorf("%s: %d %q", tc.path, w.Code, w.Body.String())
		}
	}
}
