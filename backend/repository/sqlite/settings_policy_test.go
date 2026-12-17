package sqlite

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
)

func TestTrustedRangesSettingReadFailureIsNotAnEmptySetting(t *testing.T) {
	q, _ := newTestQueue(t)
	if err := q.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Outbound.Setting(t.Context(), "system.webhook_fake_ip_cidrs"); err == nil {
		t.Fatal("closed database treated as empty setting")
	}
}
func TestInboundSecurityTrustedProxyCORSAndRateLimitIsolation(t *testing.T) {
	q, _ := newTestQueue(t)
	adminToken := fixtureApprover(t, q)
	pwHash, err := bcrypt.GenerateFromPassword([]byte("admin-pw"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	execQueue(t, q, `UPDATE users SET password_hash=? WHERE id=77`, string(pwHash))

	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	limiter := controller.NewLoginRateLimiter(3, 10, 60*time.Second, func() time.Time { return now })
	access := identity.Access{Reader: sessionQueries{q.db}, KeyFunc: q.JWTKey}
	r := gin.New()
	controller.ConfigureHTTPSecurity(r, q, limiter)
	controller.RegisterSettings(r, q, access)
	controller.RegisterLogin(r, q, access)
	controller.RegisterBrowserSessions(r, q, access)

	call := func(method, path, remoteAddr string, headers map[string]string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		req := httptest.NewRequest(method, "http://fixture"+path, bytes.NewReader(raw))
		req.RemoteAddr = remoteAddr
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	// 1. Configure fake-IP outbound CIDR (198.18.0.0/15) — must NOT grant inbound proxy trust!
	rec := call("POST", "/api/settings", "127.0.0.1:5000", map[string]string{"Authorization": "Bearer " + adminToken}, fields{
		"key": "system.webhook_fake_ip_cidrs", "value": "198.18.0.0/15",
	})
	if rec.Code != 200 {
		t.Fatalf("save fake-ip setting failed: %d %s", rec.Code, rec.Body.String())
	}

	// 2. Direct peer 198.18.0.5 (inside outbound fake-IP, NOT in forwarded_allow_ips=127.0.0.1)
	// spoofs X-Forwarded-Proto: https and X-Forwarded-For: 203.0.113.10.
	// Must NOT receive __Host- Secure cookies and must NOT bypass rate limit via spoofed XFF.
	rec = call("POST", "/api/auth/browser/login", "198.18.0.5:5000", map[string]string{
		"X-ReleaseTracker-Browser": "1",
		"X-Forwarded-Proto":        "https",
		"X-Forwarded-For":          "203.0.113.10",
	}, fields{"username": "fixture-admin", "password": "admin-pw"})
	if rec.Code != 200 {
		t.Fatalf("browser login failed: %d %s", rec.Code, rec.Body.String())
	}
	for _, ck := range rec.Result().Cookies() {
		if ck.MaxAge > 0 && (strings.HasPrefix(ck.Name, "__Host-") || ck.Secure) {
			t.Fatalf("untrusted proxy spoofed HTTPS cookie: %+v", ck)
		}
	}
	// Baseline security headers present on response
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Fatalf("missing baseline security headers")
	}

	// 3. Trusted proxy (127.0.0.1) sending X-Forwarded-Proto: https IS honored -> __Host- Secure cookies
	rec = call("POST", "/api/auth/browser/login", "127.0.0.1:5000", map[string]string{
		"X-ReleaseTracker-Browser": "1",
		"X-Forwarded-Proto":        "https",
		"X-Forwarded-For":          "203.0.113.20",
	}, fields{"username": "fixture-admin", "password": "admin-pw"})
	if rec.Code != 200 {
		t.Fatalf("trusted proxy browser login failed: %d %s", rec.Code, rec.Body.String())
	}
	hostCookies := 0
	for _, ck := range rec.Result().Cookies() {
		if ck.MaxAge > 0 && strings.HasPrefix(ck.Name, "__Host-") && ck.Secure {
			hostCookies++
		}
	}
	if hostCookies != 3 {
		t.Fatalf("trusted proxy https must issue 3 __Host- cookies, got %d", hostCookies)
	}

	// 4. Rate limiter: 3 failed logins from untrusted peer (even rotating spoofed XFF) -> 4th returns 429
	for i := 0; i < 3; i++ {
		rec = call("POST", "/api/auth/login", "198.51.100.7:1234", map[string]string{
			"X-Forwarded-For": "203.0.113." + string(rune('1'+i)),
		}, fields{"username": "fixture-admin", "password": "wrong"})
		if rec.Code != 401 {
			t.Fatalf("attempt %d expected 401, got %d", i, rec.Code)
		}
	}
	rec = call("POST", "/api/auth/login", "198.51.100.7:1234", map[string]string{
		"X-Forwarded-For": "203.0.113.99",
	}, fields{"username": "fixture-admin", "password": "admin-pw"})
	if rec.Code != 429 || rec.Header().Get("Retry-After") == "" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("4th attempt must be rate-limited 429, got %d headers=%v", rec.Code, rec.Header())
	}

	// Successful login from another peer returns budget (does not accumulate toward 429)
	for i := 0; i < 5; i++ {
		rec = call("POST", "/api/auth/login", "198.51.100.8:1234", nil, fields{"username": "fixture-admin", "password": "admin-pw"})
		if rec.Code != 200 {
			t.Fatalf("valid login %d should not trigger rate limit, got %d", i, rec.Code)
		}
	}
	// Advance clock past window -> previously blocked peer recovers
	now = now.Add(61 * time.Second)
	rec = call("POST", "/api/auth/login", "198.51.100.7:1234", nil, fields{"username": "fixture-admin", "password": "admin-pw"})
	if rec.Code != 200 {
		t.Fatalf("peer should recover after window, got %d", rec.Code)
	}
}

func TestReleasedSettingsAndInboundPolicy(t *testing.T) {
	dir := os.Getenv("RT_SETTINGS_DB")
	if dir == "" {
		t.Skip("requires released settings-policy oracle")
	}
	q, err := OpenQueue(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	var meta struct {
		AdminToken string `json:"admin_token"`
		Cases      []struct {
			Name    string `json:"name"`
			Method  string `json:"method"`
			Path    string `json:"path"`
			Code    int    `json:"code"`
			Body    any    `json:"body"`
			ACAO    string `json:"acao"`
			NoSniff string `json:"nosniff"`
			XFO     string `json:"xfo"`
		} `json:"cases"`
	}
	raw, err := os.ReadFile(filepath.Join(dir, "settings_meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		t.Fatal(err)
	}

	access := identity.Access{Reader: sessionQueries{q.db}, KeyFunc: q.JWTKey}
	r := gin.New()
	controller.ConfigureHTTPSecurity(r, q, nil)
	controller.RegisterSettings(r, q, access)

	payloadFor := map[string]any{
		"reserved-post-403":       fields{"key": "system.admin_user_id", "value": "99"},
		"removed-backup-400":      fields{"key": "system.backup_daily_retention", "value": "7"},
		"cors-wildcard-400":       fields{"key": "system.cors_origins", "value": "https://*.example"},
		"proxy-mixed-star-400":    fields{"key": "system.forwarded_allow_ips", "value": "*\n127.0.0.1"},
		"fake-ip-loopback-400":    fields{"key": "system.webhook_fake_ip_cidrs", "value": "127.0.0.0/8"},
		"fake-ip-meta-400":        fields{"key": "system.webhook_fake_ip_cidrs", "value": "100.100.100.200/32"},
		"fake-ip-non-cidr-400":    fields{"key": "system.webhook_fake_ip_cidrs", "value": "198.18.0.1"},
		"fake-ip-ok":              fields{"key": "system.webhook_fake_ip_cidrs", "value": "198.18.0.0/15\n198.18.0.0/15"},
		"health-interval-299-400": fields{"key": "system.runtime_health_interval_seconds", "value": "299"},
		"health-interval-300-ok":  fields{"key": "system.runtime_health_interval_seconds", "value": "300"},
		"timezone-bad-400":        fields{"key": "system.timezone", "value": "Mars/Olympus"},
		"timezone-ok":             fields{"key": "system.timezone", "value": "Asia/Shanghai"},
		"loglevel-ok":             fields{"key": "system.log_level", "value": "debug"},
		"base-url-http-400":       fields{"key": "system.base_url", "value": "http://console.example"},
		"base-url-ok":             fields{"key": "system.base_url", "value": "https://Console.Example:443/"},
		"cors-save-ok":            fields{"key": "system.cors_origins", "value": "https://ui.example/"},
	}

	for _, c := range meta.Cases {
		var body []byte
		if p, ok := payloadFor[c.Name]; ok {
			body, _ = json.Marshal(p)
		}
		req := httptest.NewRequest(c.Method, "http://fixture"+c.Path, bytes.NewReader(body))
		req.RemoteAddr = "198.51.100.9:44444"
		if len(body) > 0 {
			req.Header.Set("Content-Type", "application/json")
		}
		switch c.Name {
		case "cors-preflight-allowed":
			req.Header.Set("Origin", "https://ui.example")
			req.Header.Set("Access-Control-Request-Method", "GET")
		case "cors-preflight-denied":
			req.Header.Set("Origin", "https://evil.example")
			req.Header.Set("Access-Control-Request-Method", "GET")
		default:
			req.Header.Set("Authorization", "Bearer "+meta.AdminToken)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != c.Code {
			t.Fatalf("case %s (%s %s): HTTP %d want %d body=%s", c.Name, c.Method, c.Path, rec.Code, c.Code, rec.Body.String())
		}
		if rec.Header().Get("Access-Control-Allow-Origin") != c.ACAO {
			t.Fatalf("case %s: ACAO %q want %q", c.Name, rec.Header().Get("Access-Control-Allow-Origin"), c.ACAO)
		}
		if rec.Header().Get("X-Content-Type-Options") != c.NoSniff || rec.Header().Get("X-Frame-Options") != c.XFO {
			t.Fatalf("case %s: security headers mismatch", c.Name)
		}
		if c.Method == "OPTIONS" {
			continue
		}
		var got any
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("case %s bad json: %v", c.Name, err)
		}
		if c.Name == "list-defaults" {
			m := map[string]any{}
			for _, item := range got.([]any) {
				row := item.(map[string]any)
				m[row["key"].(string)] = row["value"]
			}
			got = m
		} else if c.Method == "POST" && c.Path == "/api/settings" && c.Code == 200 {
			row := got.(map[string]any)
			got = map[string]any{"key": row["key"], "value": row["value"]}
		}
		if !reflect.DeepEqual(got, c.Body) {
			t.Fatalf("case %s body mismatch got=%#v want=%#v", c.Name, got, c.Body)
		}
	}
}
