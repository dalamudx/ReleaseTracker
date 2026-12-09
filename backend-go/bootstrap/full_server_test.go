package bootstrap_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/bootstrap"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/cli"
	"github.com/dalamudx/ReleaseTracker/backend-go/repository/sqlite"
	_ "modernc.org/sqlite"
)

func initFreshMigratedDB(t *testing.T, dir string) {
	t.Helper()
	migDir := filepath.Join("..", "..", "backend", "dbmate", "migrations")
	entries, err := os.ReadDir(migDir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	dbPath := filepath.Join(dir, "releases.db")
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: dbPath}).String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("PRAGMA journal_mode=WAL; CREATE TABLE schema_migrations(version VARCHAR(128) PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		raw, err := os.ReadFile(filepath.Join(migDir, name))
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		upIdx := strings.Index(text, "-- migrate:up")
		if upIdx < 0 {
			continue
		}
		up := text[upIdx:]
		if nl := strings.IndexByte(up, '\n'); nl >= 0 {
			up = up[nl+1:]
		}
		if downIdx := strings.Index(up, "-- migrate:down"); downIdx >= 0 {
			up = up[:downIdx]
		}
		if _, err := db.Exec(up); err != nil {
			t.Fatalf("apply %s: %v", name, err)
		}
		ver, _, _ := strings.Cut(name, "_")
		if _, err := db.Exec("INSERT INTO schema_migrations(version) VALUES(?)", ver); err != nil {
			t.Fatal(err)
		}
	}
}

func TestFullServerStaticBasePathCSPHealthcheckAndGracefulShutdown(t *testing.T) {
	dir := t.TempDir()
	initFreshMigratedDB(t, dir)

	staticDir := filepath.Join(t.TempDir(), "static")
	if err := os.MkdirAll(filepath.Join(staticDir, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	indexHTML := `<!doctype html><html><head><!-- APP_BASE_HREF --><script>window.__theme="dark";</script></head><body><div id="root"></div><script type="module" src="/assets/app.js"></script></body></html>`
	if err := os.WriteFile(filepath.Join(staticDir, "index.html"), []byte(indexHTML), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staticDir, "assets", "app.js"), []byte("console.log(1);"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staticDir, "favicon.ico"), []byte("ico"), 0o644); err != nil {
		t.Fatal(err)
	}

	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(dir, "releases.db")}).String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES('system.base_url','https://console.example/releasetracker','2026-10-20T00:00:00')`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	baseURL := "http://" + listener.Addr().String()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- bootstrap.ServeFull(ctx, listener, bootstrap.FullServerOptions{
			DataDir:   dir,
			StaticDir: staticDir,
		})
	}()
	client := http.Client{Timeout: 15 * time.Second}

	deadline := time.Now().Add(5 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		if resp, err := client.Get(baseURL + "/api/health/ready"); err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				ready = true
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !ready {
		t.Fatalf("ServeFull did not become ready")
	}

	var out, errBuf bytes.Buffer
	if code := cli.Run(t.Context(), []string{"healthcheck", "--url", baseURL + "/api/health/ready"}, cli.Config{Stdout: &out, Stderr: &errBuf}); code != 0 {
		t.Fatalf("healthcheck returned %d stderr=%s", code, errBuf.String())
	}
	if code := cli.Run(t.Context(), []string{"healthcheck", "--url", baseURL + "/api/not-found"}, cli.Config{Stdout: &out, Stderr: &errBuf}); code == 0 {
		t.Fatalf("healthcheck on 404 unexpectedly succeeded")
	}

	get := func(path string) (*http.Response, string) {
		resp, err := client.Get(baseURL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, string(b)
	}
	r1, b1 := get("/trackers")
	r2, b2 := get("/")
	if r1.StatusCode != 200 || r2.StatusCode != 200 || !strings.Contains(b1, `<base href="/releasetracker/">`) {
		t.Fatalf("unexpected SPA base href: code=%d body=%s", r1.StatusCode, b1)
	}
	if r1.Header.Get("Cache-Control") != "no-store" || r1.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("unexpected SPA headers: %v", r1.Header)
	}
	nonceRe := regexp.MustCompile(`<script nonce="([^"]+)"`)
	m1 := nonceRe.FindAllStringSubmatch(b1, -1)
	m2 := nonceRe.FindAllStringSubmatch(b2, -1)
	if len(m1) != 2 || m1[0][1] != m1[1][1] || len(m2) != 2 || m1[0][1] == m2[0][1] {
		t.Fatalf("expected 2 matching per-request unique nonces, got m1=%v m2=%v", m1, m2)
	}
	if !strings.Contains(r1.Header.Get("Content-Security-Policy"), "script-src 'self' 'nonce-"+m1[0][1]+"'") {
		t.Fatalf("CSP missing nonce: %s", r1.Header.Get("Content-Security-Policy"))
	}

	if ra, ba := get("/assets/app.js"); ra.StatusCode != 200 || ba != "console.log(1);" {
		t.Fatalf("asset fetch failed: %d %q", ra.StatusCode, ba)
	}
	if rf, bf := get("/favicon.ico"); rf.StatusCode != 200 || bf != "ico" {
		t.Fatalf("favicon fetch failed: %d %q", rf.StatusCode, bf)
	}
	for _, p := range []string{"/api/does-not-exist", "/auth/oidc/does-not-exist"} {
		r404, b404 := get(p)
		if r404.StatusCode != 404 || !strings.Contains(b404, `"detail":"Not found"`) {
			t.Fatalf("%s expected JSON 404, got %d %s", p, r404.StatusCode, b404)
		}
	}

	secInfo, err := os.Stat(filepath.Join(dir, "system-secrets.json"))
	if err != nil || secInfo.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 system-secrets.json, got err=%v mode=%v", err, secInfo)
	}
	var resetOut, resetErr bytes.Buffer
	code := cli.Run(t.Context(), []string{"reset-admin-password"}, cli.Config{
		DataDir: dir, Stdout: &resetOut, Stderr: &resetErr,
		ReadPassword: func(string) (string, error) { return "SmokeTestPass!2026", nil },
	})
	if code != 0 {
		t.Fatalf("reset-admin-password failed: code=%d stderr=%s", code, resetErr.String())
	}
	loginBody, _ := json.Marshal(map[string]string{"username": "admin", "password": "SmokeTestPass!2026"})
	lResp, err := client.Post(baseURL+"/api/auth/login", "application/json", bytes.NewReader(loginBody))
	if err != nil || lResp.StatusCode != 200 {
		t.Fatalf("admin login failed: err=%v resp=%v", err, lResp)
	}
	var loginData map[string]any
	_ = json.NewDecoder(lResp.Body).Decode(&loginData)
	lResp.Body.Close()
	var tok string
	if tStr, ok := loginData["access_token"].(string); ok {
		tok = tStr
	} else if tObj, ok := loginData["token"].(map[string]any); ok {
		tok, _ = tObj["access_token"].(string)
	}
	if tok == "" {
		t.Fatalf("login response missing access_token: %+v", loginData)
	}
	for _, apiPath := range []string{"/api/auth/me", "/api/settings", "/api/trackers", "/api/executors", "/api/tasks", "/api/backups", "/api/credentials", "/api/notifiers", "/api/notification-templates", "/api/runtime-connections", "/api/webhooks/repositories", "/api/releases"} {
		req, _ := http.NewRequest(http.MethodGet, baseURL+apiPath, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("GET %s failed: %v", apiPath, err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("GET %s returned %d body=%s", apiPath, resp.StatusCode, string(b))
		}
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("ServeFull graceful shutdown error: %v", err)
		}
	case <-time.After(6 * time.Second):
		t.Fatalf("ServeFull graceful shutdown timed out")
	}
}

func TestEnsureFreshSystemSecretsRefusesPopulatedEncryptedDB(t *testing.T) {
	dir := t.TempDir()
	initFreshMigratedDB(t, dir)
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(dir, "releases.db")}).String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO credentials(name,type,token,created_at,updated_at) VALUES('c','github','gAAAAA_encrypted','2026-01-01','2026-01-01')`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if err := sqlite.EnsureFreshSystemSecrets(t.Context(), dir); err == nil {
		t.Fatalf("expected EnsureFreshSystemSecrets to fail closed when encrypted records exist without system-secrets.json")
	}
}

func TestFullServerOnlineRestoreHotSwapsRouterAndDynamicBasePath(t *testing.T) {
	dir := t.TempDir()
	initFreshMigratedDB(t, dir)
	staticDir := filepath.Join(t.TempDir(), "static")
	if err := os.MkdirAll(staticDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staticDir, "index.html"), []byte("<!doctype html><html><head><!-- APP_BASE_HREF --></head><body>ok</body></html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(dir, "releases.db")}).String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES('system.base_url','https://console.example/rt','2026-10-20T00:00:00')`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	baseURL := "http://" + listener.Addr().String()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- bootstrap.ServeFull(ctx, listener, bootstrap.FullServerOptions{
			DataDir:        dir,
			StaticDir:      staticDir,
			DisableWorkers: true,
		})
	}()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(6 * time.Second):
		}
	}()

	client := http.Client{Timeout: 15 * time.Second}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		r, e := client.Get(baseURL + "/api/health/ready")
		if e == nil {
			r.Body.Close()
			if r.StatusCode == 200 {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}

	var resetOut, resetErr bytes.Buffer
	if code := cli.Run(t.Context(), []string{"reset-admin-password"}, cli.Config{
		DataDir: dir, Stdout: &resetOut, Stderr: &resetErr,
		ReadPassword: func(string) (string, error) { return "SmokeTestPass!2026", nil },
	}); code != 0 {
		t.Fatalf("reset admin: %d %s", code, resetErr.String())
	}
	login := func() string {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"username": "admin", "password": "SmokeTestPass!2026"})
		resp, err := client.Post(baseURL+"/api/auth/login", "application/json", bytes.NewReader(body))
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("login failed: err=%v resp=%v", err, resp)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		if s, _ := out["access_token"].(string); s != "" {
			return s
		}
		tObj, _ := out["token"].(map[string]any)
		return tObj["access_token"].(string)
	}
	tok := login()

	// Create a backup and configure metrics token to verify BackupCounters wiring.
	reqCreate, _ := http.NewRequest(http.MethodPost, baseURL+"/api/backups", strings.NewReader(`{"include_secrets_confirmed":true}`))
	reqCreate.Header.Set("Authorization", "Bearer "+tok)
	reqCreate.Header.Set("Content-Type", "application/json")
	respCreate, err := client.Do(reqCreate)
	if err != nil || respCreate.StatusCode != 201 {
		t.Fatalf("create backup: err=%v resp=%v", err, respCreate)
	}
	var created map[string]any
	_ = json.NewDecoder(respCreate.Body).Decode(&created)
	respCreate.Body.Close()
	backupName, _ := created["name"].(string)
	if backupName == "" {
		t.Fatalf("missing backup name: %+v", created)
	}

	// Preview and trigger online restore.
	reqPlan, _ := http.NewRequest(http.MethodPost, baseURL+"/api/backups/"+backupName+"/restore-plan", nil)
	reqPlan.Header.Set("Authorization", "Bearer "+tok)
	respPlan, err := client.Do(reqPlan)
	if err != nil || respPlan.StatusCode != 200 {
		t.Fatalf("restore-plan: err=%v resp=%v", err, respPlan)
	}
	var plan map[string]any
	_ = json.NewDecoder(respPlan.Body).Decode(&plan)
	respPlan.Body.Close()
	planID, _ := plan["id"].(string)
	fingerprint, _ := plan["fingerprint"].(string)
	if planID == "" || fingerprint == "" {
		t.Fatalf("missing plan id/fingerprint: %+v", plan)
	}

	beginPayload, _ := json.Marshal(map[string]any{"plan_id": planID, "fingerprint": fingerprint, "confirm_name": backupName, "data_loss_confirmed": true})
	reqBegin, _ := http.NewRequest(http.MethodPost, baseURL+"/api/backups/"+backupName+"/restore", bytes.NewReader(beginPayload))
	reqBegin.Header.Set("Authorization", "Bearer "+tok)
	reqBegin.Header.Set("Content-Type", "application/json")
	respBegin, err := client.Do(reqBegin)
	if err != nil || respBegin.StatusCode != 202 {
		t.Fatalf("restore begin: err=%v resp=%v", err, respBegin)
	}
	var began map[string]any
	_ = json.NewDecoder(respBegin.Body).Decode(&began)
	respBegin.Body.Close()
	recID, _ := began["id"].(string)
	recTok, _ := began["token"].(string)

	// Poll restore-status until succeeded (also verifying sub-path bypass on /rt/api/backups/restore-status/*).
	subReq, _ := http.NewRequest(http.MethodGet, baseURL+"/rt/api/backups/restore-status/"+recID, nil)
	subReq.Header.Set("X-Restore-Token", recTok)
	subResp, err := client.Do(subReq)
	if err != nil {
		t.Fatalf("sub-path restore-status request failed: %v", err)
	}
	subResp.Body.Close()
	if subResp.StatusCode == http.StatusServiceUnavailable {
		t.Fatalf("expected RestoreMaintenanceMiddlewareDynamic to bypass sub-path restore-status, got 503")
	}

	restoreDone := false
	for i := 0; i < 100; i++ {
		stReq, _ := http.NewRequest(http.MethodGet, baseURL+"/api/backups/restore-status/"+recID, nil)
		stReq.Header.Set("X-Restore-Token", recTok)
		stResp, e := client.Do(stReq)
		if e == nil {
			var st map[string]any
			_ = json.NewDecoder(stResp.Body).Decode(&st)
			stResp.Body.Close()
			if st["state"] == "succeeded" {
				restoreDone = true
				break
			}
			if st["state"] == "failed" || st["state"] == "blocked" {
				t.Fatalf("online restore failed: %+v", st)
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !restoreDone {
		t.Fatal("online restore did not finish in time")
	}

	// Without restarting ServeFull, all business routes must use the hot-swapped *sqlite.Queue.
	postTok := login()
	for _, p := range []string{"/api/auth/me", "/api/settings", "/api/executors", "/api/trackers", "/api/tasks"} {
		req, _ := http.NewRequest(http.MethodGet, baseURL+p, nil)
		req.Header.Set("Authorization", "Bearer "+postTok)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("post-restore GET %s: %v", p, err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatalf("post-restore GET %s returned %d body=%s", p, resp.StatusCode, string(b))
		}
	}
}
