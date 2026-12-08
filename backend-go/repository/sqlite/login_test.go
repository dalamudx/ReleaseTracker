package sqlite

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
)

func TestReleasedLocalAuth(t *testing.T) {
	dir := os.Getenv("RT_LOCAL_AUTH_DB")
	if dir == "" {
		t.Skip("requires released local-auth oracle")
	}
	q, err := OpenQueue(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	read := func(name string, v any) {
		t.Helper()
		b, e := os.ReadFile(filepath.Join(dir, name))
		if e != nil {
			t.Fatal(e)
		}
		if e = json.Unmarshal(b, v); e != nil {
			t.Fatal(e)
		}
	}
	var creds struct {
		Admin  string `json:"admin_secret"`
		Paused string `json:"paused_secret"`
		Viewer string `json:"viewer_secret"`
		New    string `json:"new_secret"`
	}
	read("local_creds.json", &creds)
	var cases []struct {
		Action  string  `json:"action"`
		Mode    string  `json:"mode"`
		Code    int     `json:"code"`
		Body    fields  `json:"body"`
		WWWAuth string  `json:"www_auth"`
		Cache   string  `json:"cache"`
		Cookies [][]any `json:"cookies"`
	}
	read("local_auth.json", &cases)
	if len(cases) != 20 {
		t.Fatalf("expected 20 local auth cases, got %d", len(cases))
	}

	access := identity.Access{Reader: sessionQueries{q.db}, Key: []byte(q.jwtSecret)}
	r := gin.New()
	controller.RegisterLogin(r, q, access)
	controller.RegisterBrowserSessions(r, q, access)

	var adminAccess, viewerAccess string
	var finalPair identity.TokenPair
	jar := map[string]string{}
	payloadFor := func(action, mode string) any {
		switch action {
		case "login", "token", "browser-login":
			switch mode {
			case "wrong":
				return fields{"username": "admin", "password": "wrong"}
			case "missing":
				return fields{"username": "ghost", "password": creds.Admin}
			case "inactive":
				return fields{"username": "paused", "password": creds.Paused}
			case "viewer":
				return fields{"username": "viewer", "password": creds.Viewer}
			case "new-after-change":
				return fields{"username": "admin", "password": creds.New}
			default:
				return fields{"username": "admin", "password": creds.Admin}
			}
		case "register":
			return fields{"username": "u", "email": "u@example.test", "password": "p"}
		case "change-password":
			old := creds.Admin
			if mode == "bad-old" {
				old = "wrong"
			}
			return fields{"old_password": old, "new_password": creds.New}
		default:
			t.Fatalf("unexpected action %s", action)
			return nil
		}
	}

	for i, c := range cases {
		path := "/api/auth/" + c.Action
		if c.Action == "browser-login" {
			path = "/api/auth/browser/login"
		}
		p := payloadFor(c.Action, c.Mode).(fields)
		var req *http.Request
		if c.Action == "token" {
			form := url.Values{}
			form.Set("username", p["username"].(string))
			form.Set("password", p["password"].(string))
			req = httptest.NewRequest("POST", "https://fixture"+path, strings.NewReader(form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		} else {
			body, _ := json.Marshal(p)
			req = httptest.NewRequest("POST", "https://fixture"+path, bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
		}
		switch c.Action {
		case "browser-login":
			if c.Mode != "no-header" {
				req.Header.Set("X-ReleaseTracker-Browser", "1")
			}
			if c.Mode == "bad-origin" {
				req.Header.Set("Origin", "https://foreign.invalid")
			} else if c.Mode == "ok" {
				req.Header.Set("Origin", "https://fixture")
			}
		case "register":
			if c.Mode == "viewer" {
				req.Header.Set("Authorization", "Bearer "+viewerAccess)
			} else if c.Mode == "admin" {
				req.Header.Set("Authorization", "Bearer "+adminAccess)
			}
		case "change-password":
			switch c.Mode {
			case "no-csrf":
				for k, v := range jar {
					req.AddCookie(&http.Cookie{Name: k, Value: v})
				}
			case "bad-bearer":
				req.Header.Set("Authorization", "Bearer unknown")
			case "bad-old", "ok":
				for k, v := range jar {
					req.AddCookie(&http.Cookie{Name: k, Value: v})
				}
				req.Header.Set("X-CSRF-Token", jar["__Host-releasetracker-csrf"])
			}
		}

		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		res := rec.Result()
		res.Body.Close()

		if rec.Code != c.Code {
			t.Fatalf("case %d (%s/%s): HTTP %d want %d body=%s", i, c.Action, c.Mode, rec.Code, c.Code, rec.Body.String())
		}
		if res.Header.Get("WWW-Authenticate") != c.WWWAuth {
			t.Fatalf("case %d (%s/%s): WWW-Authenticate %q want %q", i, c.Action, c.Mode, res.Header.Get("WWW-Authenticate"), c.WWWAuth)
		}
		if c.Action == "browser-login" && res.Header.Get("Cache-Control") != c.Cache {
			t.Fatalf("case %d (%s/%s): Cache-Control %q want %q", i, c.Action, c.Mode, res.Header.Get("Cache-Control"), c.Cache)
		}

		var got fields
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("case %d (%s/%s): invalid json: %v", i, c.Action, c.Mode, err)
		}
		norm := got
		if rec.Code == 200 && c.Action == "login" {
			var parsed identity.LoginResult
			if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
				t.Fatal(err)
			}
			if parsed.Token.Access == "" || parsed.Token.Refresh == "" {
				t.Fatalf("case %d: empty token pair", i)
			}
			if c.Mode == "admin" {
				adminAccess = parsed.Token.Access
			} else if c.Mode == "viewer" {
				viewerAccess = parsed.Token.Access
			} else if c.Mode == "new-after-change" {
				finalPair = parsed.Token
			}
			norm = fields{"user": got["user"], "token_type": parsed.Token.Type, "expires_in": float64(parsed.Token.ExpiresIn)}
		} else if rec.Code == 200 && c.Action == "token" {
			var parsed identity.TokenPair
			if err := json.Unmarshal(rec.Body.Bytes(), &parsed); err != nil {
				t.Fatal(err)
			}
			if parsed.Access == "" || parsed.Refresh == "" {
				t.Fatalf("case %d: empty token pair", i)
			}
			norm = fields{"token_type": parsed.Type, "expires_in": float64(parsed.ExpiresIn)}
		}
		if !reflect.DeepEqual(norm, c.Body) {
			t.Fatalf("case %d (%s/%s): body mismatch\ngot:  %#v\nwant: %#v", i, c.Action, c.Mode, norm, c.Body)
		}

		attrs := [][]any{}
		fresh := map[string]string{}
		for _, cookie := range res.Cookies() {
			age := cookie.MaxAge
			if age < 0 {
				age = 0
			}
			if cookie.SameSite != http.SameSiteLaxMode {
				t.Fatalf("case %d: cookie missing lax mode", i)
			}
			attrs = append(attrs, []any{cookie.Name, float64(age), cookie.Secure, cookie.HttpOnly, "lax", cookie.Path, cookie.Domain})
			if age > 0 {
				fresh[cookie.Name] = cookie.Value
			}
		}
		if !reflect.DeepEqual(attrs, c.Cookies) {
			t.Fatalf("case %d (%s/%s): cookie attrs mismatch\ngot:  %#v\nwant: %#v", i, c.Action, c.Mode, attrs, c.Cookies)
		}
		if c.Action == "browser-login" && rec.Code == 200 {
			jar = fresh
		}
	}

	raw, err := json.Marshal(finalPair)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "local_out.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestLocalAuthResetAndPasswordBoundaries(t *testing.T) {
	q, _ := newTestQueue(t)
	ctx := t.Context()
	fixtureApprover(t, q)
	hash, err := bcrypt.GenerateFromPassword([]byte("initial-secret"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.db.ExecContext(ctx, `UPDATE users SET password_hash=? WHERE username='fixture-admin'`, string(hash)); err != nil {
		t.Fatal(err)
	}
	res, err := q.Login(ctx, "fixture-admin", "initial-secret", nil, nil)
	if err != nil {
		t.Fatalf("initial login failed: %v", err)
	}
	// Oversized new password (>72 bytes) fails closed without modifying stored hash.
	if err := q.ChangePassword(ctx, res.Token.Access, "initial-secret", strings.Repeat("x", 80)); err != identity.ErrPasswordTooLong {
		t.Fatalf("expected ErrPasswordTooLong, got %v", err)
	}
	if _, err := q.Login(ctx, "fixture-admin", "initial-secret", nil, nil); err != nil {
		t.Fatalf("original password must remain valid: %v", err)
	}
	// Reset-required marker blocks both login and change-password without writing a new session.
	var before int
	if err := q.db.QueryRowContext(ctx, `SELECT count(*) FROM sessions`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if _, err := q.db.ExecContext(ctx, `INSERT INTO settings(key,value,updated_at) VALUES('system.admin_password_reset_required','true','2026-01-01T00:00:00')`); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Login(ctx, "fixture-admin", "initial-secret", nil, nil); err != identity.ErrReset {
		t.Fatalf("expected ErrReset on login, got %v", err)
	}
	if err := q.ChangePassword(ctx, res.Token.Access, "initial-secret", "updated-secret"); err != identity.ErrReset {
		t.Fatalf("expected ErrReset on change-password, got %v", err)
	}
	var after int
	if err := q.db.QueryRowContext(ctx, `SELECT count(*) FROM sessions`).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Fatalf("reset-blocked login must not create sessions: before=%d after=%d", before, after)
	}
}
