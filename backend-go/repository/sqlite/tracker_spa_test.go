package sqlite

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend-go/api/route"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/source"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/worker"
	fetch "github.com/dalamudx/ReleaseTracker/backend-go/usecase/fetch"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	uc "github.com/dalamudx/ReleaseTracker/backend-go/usecase/trackermgmt"
	"github.com/gin-gonic/gin"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReleasedManagementSPA(t *testing.T) {
	q, root, _ := mutationFixture(t, "RT_REMOVAL_DB")
	spa := filepath.Join(root, "spa")
	if _, e := os.Stat(filepath.Join(spa, "index.html")); os.IsNotExist(e) {
		t.Fatal("missing shipped SPA; run RT_REMOVAL_UI=1 with the source-removal oracle")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 80*time.Second)
	defer cancel()
	now := time.Now().Add(3 * time.Minute)
	q.now = func() time.Time { return now }
	sha := "sha256:" + strings.Repeat("a", 64)
	wire := discoveryTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "registry.invalid" {
			return nil, errors.New("outside fixture")
		}
		h := http.Header{}
		body := ""
		switch {
		case req.URL.Path == "/v2/":
		case req.URL.Path == "/v2/nginx/tags/list":
			body = `{"tags":["1.0","2.0"]}`
		case req.URL.Path == "/v2/haproxy/tags/list":
			body = `{"tags":["1.0"]}`
		case req.Method == "HEAD" && req.URL.Path == "/v2/nginx/manifests/2.0":
			h.Set("Docker-Content-Digest", sha)
		case req.Method == "HEAD" && req.URL.Path == "/v2/haproxy/manifests/1.0":
			h.Set("Docker-Content-Digest", "sha256:"+strings.Repeat("b", 64))
		default:
			return nil, errors.New("unexpected fixture registry request")
		}
		return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	live := &Preview{db: q.db}
	r := route.New(controller.Health{}, identity.Access{Reader: sessionQueries{q.db}, Key: []byte(q.jwtSecret)}, live, live, live, live, slog.New(slog.NewTextHandler(io.Discard, nil))).(*gin.Engine)
	controller.RegisterTrackerWrites(r, uc.Admin{Store: q})
	// The shipped editor loads this adjacent API alongside the tracker config. Replay the released masked fixture.
	r.GET("/api/credentials", controller.ReadAccess(identity.Access{Reader: sessionQueries{q.db}, Key: []byte(q.jwtSecret)}, true), func(c *gin.Context) { c.File(filepath.Join(root, "picker.json")) })
	assets := http.FileServer(http.Dir(spa))
	checked := make(chan error, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == "GET" && !strings.HasPrefix(req.URL.Path, "/api/") {
			if filepath.Ext(req.URL.Path) == "" {
				http.ServeFile(w, req, filepath.Join(spa, "index.html"))
			} else {
				assets.ServeHTTP(w, req)
			}
			return
		}
		r.ServeHTTP(w, req)
		if req.Method == "POST" && req.URL.Path == "/api/trackers/removal/check" {
			c, e := q.Claim(ctx, "fetch", time.Minute, 1)
			if e == nil && c == nil {
				e = errors.New("missing fetch claim")
			}
			if e == nil {
				e = worker.FetchHandler(q, fetch.Execute(q, source.ReleaseReader(wire)))(ctx, *c)
			}
			checked <- e
		}
	}))
	defer srv.Close()
	mac := hmac.New(sha256.New, []byte("synthetic-ui-refresh"))
	mac.Write([]byte("ui"))
	repo, e := filepath.Abs("../../..")
	if e != nil {
		t.Fatal(e)
	}
	cmd := exec.CommandContext(ctx, "node", filepath.Join(repo, "backend-go/compat/management/browser.cjs"), srv.URL, root, "ui."+hex.EncodeToString(mac.Sum(nil)))
	cmd.Dir = repo
	if b, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("browser: %s: %v", b, e)
	}
	select {
	case e := <-checked:
		if e != nil {
			t.Fatal(e)
		}
	default:
		t.Fatal("missing fetch execution")
	}
	if e := q.transaction(ctx, func(tx *sql.Tx) error {
		bindings, e := executorBindings(ctx, tx, 1)
		if e != nil {
			return e
		}
		if len(bindings) != 1 || bindings[0].target == nil {
			return fmt.Errorf("missing executor target: %v", bindings)
		}
		v := bindings[0].target
		if v["deploy_alias"] != "2.0" || v["digest"] != sha {
			return fmt.Errorf("different bound target: %v", v)
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM executor_run_history`)
}
