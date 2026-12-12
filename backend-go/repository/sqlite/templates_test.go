package sqlite

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	rtpl "github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/templates"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/templates"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
)

func buildReleasetrackerForTemplateTests(t *testing.T) string {
	t.Helper()
	if p := os.Getenv("RT_RENDER_BIN"); p != "" {
		return p
	}
	bin := filepath.Join(t.TempDir(), "releasetracker")
	cmd := exec.Command("go", "build", "-o", bin, "../../cmd/releasetracker")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("build releasetracker: %v\n%s", err, out)
	}
	return bin
}

func fixtureNonAdminToken(t *testing.T, q *Queue) string {
	t.Helper()
	expiry := time.Now().UTC().Add(time.Hour)
	claims := jwt.MapClaims{"sub": "88", "type": "access", "exp": expiry.Unix()}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(q.jwtSecret))
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256([]byte(token))
	execQueue(t, q, `INSERT INTO users(id,username,email,password_hash,created_at) VALUES(88,'viewer','viewer@example.invalid','','2026-01-01T00:00:00')`)
	execQueue(t, q, `INSERT INTO sessions(user_id,token_hash,expires_at,created_at) VALUES(88,?,?,'2026-01-01')`, hex.EncodeToString(h[:]), expiry.Format(time.RFC3339))
	return token
}

func fixtureJSONCaller(t *testing.T, r http.Handler) func(string, string, string, any) *httptest.ResponseRecorder {
	t.Helper()
	return func(method, path, authorization string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var raw []byte
		if body != nil {
			var err error
			raw, err = json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
		}
		req := httptest.NewRequest(method, "http://fixture"+path, bytes.NewReader(raw))
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if authorization != "" {
			req.Header.Set("Authorization", authorization)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
}

func TestNotificationTemplatesCRUDValidationAndAuth(t *testing.T) {
	q, _ := newTestQueue(t)
	adminToken := "Bearer " + fixtureApprover(t, q)
	viewerToken := "Bearer " + fixtureNonAdminToken(t, q)

	renderer := rtpl.NewSubprocessRenderer(buildReleasetrackerForTemplateTests(t))
	access := identity.Access{Reader: sessionQueries{q.db}, KeyFunc: q.JWTKey}
	r := gin.New()
	controller.RegisterNotificationTemplates(r, q, access, renderer)

	call := fixtureJSONCaller(t, r)

	if rec := call("GET", "/api/notification-templates", "", nil); rec.Code != 401 {
		t.Fatalf("expected 401 anon, got %d", rec.Code)
	}
	if rec := call("GET", "/api/notification-templates", viewerToken, nil); rec.Code != 403 {
		t.Fatalf("expected 403 viewer, got %d", rec.Code)
	}

	createBody := fields{
		"name":         "Ops Alert",
		"title":        templates.DefaultTitle,
		"body":         "{{ labels.tag }}: {{ subject.name }}",
		"translations": fields{"zh": fields{"tag": "告警 & <1>"}, "en": fields{"tag": "Alert & <1>"}},
	}
	rec := call("POST", "/api/notification-templates", adminToken, createBody)
	if rec.Code != 201 {
		t.Fatalf("create failed: %d %s", rec.Code, rec.Body.String())
	}
	var created templates.Template
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.ID == nil || created.Revision != 1 {
		t.Fatalf("bad created response: %v %s", err, rec.Body.String())
	}

	if rec := call("POST", "/api/notification-templates", adminToken, createBody); rec.Code != 409 {
		t.Fatalf("expected 409 duplicate name, got %d %s", rec.Code, rec.Body.String())
	}

	rec = call("POST", "/api/notification-templates/preview", adminToken, fields{
		"name":         created.Name,
		"title":        created.Title,
		"body":         created.Body,
		"translations": created.Translations,
		"event":        "test",
		"language":     "zh",
		"channel":      "wecom",
		"scenario":     "normal",
	})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "告警") {
		t.Fatalf("preview failed: %d %s", rec.Code, rec.Body.String())
	}

	idStr := strconv.FormatInt(*created.ID, 10)
	rec = call("PUT", "/api/notification-templates/"+idStr, adminToken, fields{
		"name":         created.Name,
		"title":        created.Title,
		"body":         "{{ subject.name }} v2",
		"translations": created.Translations,
		"revision":     1,
	})
	if rec.Code != 200 {
		t.Fatalf("update failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call("PUT", "/api/notification-templates/"+idStr, adminToken, fields{
		"name":     created.Name,
		"title":    created.Title,
		"body":     "{{ subject.name }} stale",
		"revision": 1,
	}); rec.Code != 409 {
		t.Fatalf("expected 409 stale revision, got %d %s", rec.Code, rec.Body.String())
	}

	execQueue(t, q, `INSERT INTO notifiers(name,type,url,enabled,events,language,template_id,created_at,updated_at) VALUES('h','webhook','https://example.test/h',1,'["test"]','en',?,'2026-01-01T00:00:00','2026-01-01T00:00:00')`, *created.ID)
	if rec := call("DELETE", "/api/notification-templates/"+idStr, adminToken, nil); rec.Code != 409 || !strings.Contains(rec.Body.String(), "notification_template_in_use") {
		t.Fatalf("expected 409 in_use, got %d %s", rec.Code, rec.Body.String())
	}

	execQueue(t, q, `UPDATE notifiers SET template_id=NULL WHERE template_id=?`, *created.ID)
	if rec := call("DELETE", "/api/notification-templates/"+idStr, adminToken, nil); rec.Code != 200 {
		t.Fatalf("expected 200 delete after unbind, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := call("DELETE", "/api/notification-templates/"+idStr, adminToken, nil); rec.Code != 409 {
		t.Fatalf("expected 409 deleting missing template, got %d %s", rec.Code, rec.Body.String())
	}
}

type notificationHTTPCase struct {
	Name   string `json:"name"`
	Method string `json:"method"`
	Path   string `json:"path"`
	Auth   string `json:"auth"`
	Req    any    `json:"req"`
	Code   int    `json:"code"`
	Body   any    `json:"body"`
}

func (c notificationHTTPCase) replay(t *testing.T, r http.Handler, admin, viewer string) any {
	t.Helper()
	var auth string
	switch c.Auth {
	case "admin":
		auth = "Bearer " + admin
	case "viewer":
		auth = "Bearer " + viewer
	}
	call := fixtureJSONCaller(t, r)
	rec := call(c.Method, c.Path, auth, c.Req)
	if rec.Code != c.Code {
		t.Fatalf("HTTP %d want %d; got=%s want=%v", rec.Code, c.Code, rec.Body.String(), c.Body)
	}
	var got any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if c.Code >= 400 {
		gotErr, _ := got.(map[string]any)
		if _, ok := gotErr["detail"]; !ok {
			t.Fatalf("missing detail in error response: %s", rec.Body.String())
		}
	}
	return got
}

func TestReleasedNotificationTemplatesOracle(t *testing.T) {
	dir := os.Getenv("RT_TEMPLATES_DB")
	if dir == "" {
		t.Skip("requires released notification-templates oracle")
	}
	q, err := OpenQueue(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()

	var meta struct {
		AdminToken  string                 `json:"admin_token"`
		ViewerToken string                 `json:"viewer_token"`
		PreboundID  int64                  `json:"prebound_id"`
		Cases       []notificationHTTPCase `json:"cases"`
	}
	raw, err := os.ReadFile(filepath.Join(dir, "templates_meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		t.Fatal(err)
	}

	renderer := rtpl.NewSubprocessRenderer(buildReleasetrackerForTemplateTests(t))
	access := identity.Access{Reader: sessionQueries{q.db}, KeyFunc: q.JWTKey}
	r := gin.New()
	controller.RegisterNotificationTemplates(r, q, access, renderer)

	for _, c := range meta.Cases {
		t.Run(c.Name, func(t *testing.T) {
			got := c.replay(t, r, meta.AdminToken, meta.ViewerToken)
			if c.Code >= 400 {
				if c.Code == 409 {
					gotErr := got.(map[string]any)
					wantMap, _ := c.Body.(map[string]any)
					if gotErr["detail"] != wantMap["detail"] {
						t.Fatalf("409 detail mismatch: got=%v want=%v", gotErr["detail"], wantMap["detail"])
					}
				}
				return
			}
			normalize := func(v any) any {
				m, ok := v.(map[string]any)
				if !ok {
					return v
				}
				cp := map[string]any{}
				for k, val := range m {
					if k == "updated_at" {
						continue
					}
					cp[k] = val
				}
				return cp
			}
			if (c.Method == "POST" && c.Path == "/api/notification-templates") || c.Method == "PUT" {
				if !reflect.DeepEqual(normalize(got), normalize(c.Body)) {
					t.Fatalf("CRUD mismatch:\ngot:  %#v\nwant: %#v", normalize(got), normalize(c.Body))
				}
				return
			}
			if !reflect.DeepEqual(got, c.Body) {
				gotJSON, _ := json.MarshalIndent(got, "", "  ")
				wantJSON, _ := json.MarshalIndent(c.Body, "", "  ")
				t.Fatalf("response mismatch:\ngot:\n%s\nwant:\n%s", gotJSON, wantJSON)
			}
		})
	}
}
