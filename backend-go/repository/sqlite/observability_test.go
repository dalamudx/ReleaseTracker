package sqlite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/observability"
	"github.com/gin-gonic/gin"
)

type slowMetricsStore struct {
	*Queue
	delay time.Duration
}

func (s slowMetricsStore) CollectMetricsSnapshot(ctx context.Context, _ time.Time) (observability.Snapshot, error) {
	select {
	case <-time.After(s.delay):
		return observability.Snapshot{}, nil
	case <-ctx.Done():
		return observability.Snapshot{}, ctx.Err()
	}
}

func TestMetricsTokenHealthRotationTimeoutAndPrivateFieldIsolation(t *testing.T) {
	q, _ := newTestQueue(t)
	adminToken := fixtureApprover(t, q)
	viewerToken := fixtureNonAdminToken(t, q)
	fixedNow := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)

	access := identity.Access{Reader: sessionQueries{q.db}, KeyFunc: q.JWTKey}
	r := gin.New()
	health := controller.Health{Check: q.Ping}
	r.GET("/api/health/live", health.Live)
	r.GET("/api/health/ready", health.Ready)
	controller.RegisterSettings(r, q, access)
	controller.RegisterObservability(r, q, access, controller.ObservabilityOptions{
		Now:           func() time.Time { return fixedNow },
		ScrapeTimeout: 5 * time.Second,
	})

	call := func(method, path, authHeader string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		req := httptest.NewRequest(method, "http://fixture"+path, bytes.NewReader(raw))
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if authHeader != "" {
			req.Header.Set("Authorization", authHeader)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	// 1. Health endpoints are unauthenticated and return 200 ok.
	if rec := call("GET", "/api/health/live", "", nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), "\"ok\"") {
		t.Fatalf("live failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call("GET", "/api/health/ready", "", nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), "\"ok\"") {
		t.Fatalf("ready failed: %d %s", rec.Code, rec.Body.String())
	}
	// Ready failure never reveals underlying error detail to unauthenticated callers.
	rFail := gin.New()
	rFail.GET("/api/health/ready", controller.Health{Check: func(context.Context) error { return errors.New("sqlite-secret-internal-path") }}.Ready)
	recFail := httptest.NewRecorder()
	rFail.ServeHTTP(recFail, httptest.NewRequest("GET", "http://fixture/api/health/ready", nil))
	if recFail.Code != 503 || strings.Contains(recFail.Body.String(), "sqlite-secret") || !strings.Contains(recFail.Body.String(), "\"unavailable\"") {
		t.Fatalf("ready error leaked or wrong status: %d %s", recFail.Code, recFail.Body.String())
	}

	// 2. Metrics disabled by default -> /metrics 404, GET metrics-token -> configured:false + no-store.
	if rec := call("GET", "/metrics", "", nil); rec.Code != 404 {
		t.Fatalf("expected /metrics 404 when disabled, got %d", rec.Code)
	}
	if rec := call("GET", "/api/settings/metrics-token", "", nil); rec.Code != 401 {
		t.Fatalf("expected 401 anon, got %d", rec.Code)
	}
	if rec := call("GET", "/api/settings/metrics-token", "Bearer "+viewerToken, nil); rec.Code != 403 {
		t.Fatalf("expected 403 viewer, got %d", rec.Code)
	}
	rec := call("GET", "/api/settings/metrics-token", "Bearer "+adminToken, nil)
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" || strings.TrimSpace(rec.Body.String()) != "{\"configured\":false}" {
		t.Fatalf("unexpected default metrics-token: %d %q %s", rec.Code, rec.Header().Get("Cache-Control"), rec.Body.String())
	}

	// 3. Invalid token rejection NEVER echoes the submitted secret.
	badSecret := "bad secret with spaces 1234567890"
	rec = call("PUT", "/api/settings/metrics-token", "Bearer "+adminToken, fields{"token": badSecret})
	if rec.Code != 400 || strings.Contains(rec.Body.String(), badSecret) {
		t.Fatalf("invalid token must return 400 without echoing secret: %d %s", rec.Code, rec.Body.String())
	}
	rec = call("PUT", "/api/settings/metrics-token", "Bearer "+adminToken, fields{"token": 12345})
	if rec.Code != 400 {
		t.Fatalf("non-string token expected 400, got %d", rec.Code)
	}

	// 4. Configure token -> returns only {configured:true}; GET returns token; /api/settings hides it.
	scrapeSecret := "prod-metrics-bearer-secret-9876543210"
	rec = call("PUT", "/api/settings/metrics-token", "Bearer "+adminToken, fields{"token": scrapeSecret})
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != "{\"configured\":true}" {
		t.Fatalf("PUT metrics-token failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = call("GET", "/api/settings/metrics-token", "Bearer "+adminToken, nil)
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" || !strings.Contains(rec.Body.String(), scrapeSecret) {
		t.Fatalf("GET metrics-token failed: %d %s", rec.Code, rec.Body.String())
	}
	rec = call("GET", "/api/settings", "Bearer "+adminToken, nil)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "metrics_token") || strings.Contains(rec.Body.String(), scrapeSecret) {
		t.Fatalf("/api/settings leaked metrics token: %d %s", rec.Code, rec.Body.String())
	}

	// 5. Encryption key rotation keeps metrics token readable and valid for /metrics.
	if _, err := q.RotateEncryptionKey(t.Context(), nil, true); err != nil {
		t.Fatalf("encryption key rotation failed: %v", err)
	}
	rec = call("GET", "/api/settings/metrics-token", "Bearer "+adminToken, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), scrapeSecret) {
		t.Fatalf("metrics token unreadable after key rotation: %d %s", rec.Code, rec.Body.String())
	}

	// 6. Seed task with private error code & secret target label/message; verify /metrics never leaks them.
	execQueue(t, q, "INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,state,payload,max_retries,attempts,approval_pending,due_at,created_at,updated_at,error_code,message) VALUES(10,'fetch','rk-secret-1','dk-secret-1','private-repo-secret-name','failed','{\"tracker_id\":1,\"secret_token\":\"super-secret-xyz\"}',0,1,0,0,?,?, 'custom_private_err_secret','failed token=super-secret-xyz')",
		float64(fixedNow.Add(-120*time.Second).Unix()), float64(fixedNow.Add(-60*time.Second).Unix()))
	execQueue(t, q, "INSERT INTO task_attempts(task_id,attempt,owner,started_at,finished_at,state,error_code,message) VALUES(10,1,'worker-priv',?,?, 'failed','custom_private_err_secret','boom https://secret.internal/x')",
		float64(fixedNow.Add(-90*time.Second).Unix()), float64(fixedNow.Add(-80*time.Second).Unix()))

	// /metrics rejects missing/wrong bearer with 401 + WWW-Authenticate: Bearer.
	if rec := call("GET", "/metrics", "", nil); rec.Code != 401 || rec.Header().Get("WWW-Authenticate") != "Bearer" {
		t.Fatalf("expected 401+WWW-Authenticate, got %d %q", rec.Code, rec.Header().Get("WWW-Authenticate"))
	}
	if rec := call("GET", "/metrics", "Bearer wrong-token-1234567890", nil); rec.Code != 401 || rec.Header().Get("WWW-Authenticate") != "Bearer" {
		t.Fatalf("expected 401 for wrong token, got %d", rec.Code)
	}
	rec = call("GET", "/metrics", "Bearer "+scrapeSecret, nil)
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "text/plain; version=0.0.4; charset=utf-8" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected /metrics response: code=%d ct=%q cc=%q", rec.Code, rec.Header().Get("Content-Type"), rec.Header().Get("Cache-Control"))
	}
	body := rec.Body.String()
	for _, forbidden := range []string{"custom_private_err_secret", "super-secret-xyz", "private-repo-secret-name", "https://secret.internal", scrapeSecret, "worker-priv"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("/metrics leaked private data %q:\n%s", forbidden, body)
		}
	}
	if !strings.Contains(body, "releasetracker_task_errors_24h{kind=\"fetch\",code=\"other\"} 1") {
		t.Fatalf("unknown error code must bucket under other:\n%s", body)
	}

	// 7. Scrape timeout returns 503.
	rSlow := gin.New()
	controller.RegisterObservability(rSlow, slowMetricsStore{Queue: q, delay: 200 * time.Millisecond}, access, controller.ObservabilityOptions{
		ScrapeTimeout: 30 * time.Millisecond,
	})
	reqSlow := httptest.NewRequest("GET", "http://fixture/metrics", nil)
	reqSlow.Header.Set("Authorization", "Bearer "+scrapeSecret)
	recSlow := httptest.NewRecorder()
	rSlow.ServeHTTP(recSlow, reqSlow)
	if recSlow.Code != 503 || !strings.Contains(recSlow.Body.String(), "timed out") {
		t.Fatalf("expected 503 timeout, got %d %s", recSlow.Code, recSlow.Body.String())
	}

	// 8. Legacy verifier-only record (no ciphertext) -> configured:true with no token field, /metrics still authenticates.
	legacyDigest, _ := observability.EncodeToken(scrapeSecret)
	execQueue(t, q, "UPDATE settings SET value=? WHERE key='system.metrics_token_digest'", legacyDigest)
	rec = call("GET", "/api/settings/metrics-token", "Bearer "+adminToken, nil)
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != "{\"configured\":true}" {
		t.Fatalf("verifier-only record should omit token field: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call("GET", "/metrics", "Bearer "+scrapeSecret, nil); rec.Code != 200 {
		t.Fatalf("verifier-only record must still authenticate /metrics: %d", rec.Code)
	}

	// 9. Revoking sets empty string row (not deleted) and immediately returns 404 on /metrics.
	rec = call("PUT", "/api/settings/metrics-token", "Bearer "+adminToken, fields{"token": ""})
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != "{\"configured\":false}" {
		t.Fatalf("revoke failed: %d %s", rec.Code, rec.Body.String())
	}
	if rec := call("GET", "/metrics", "Bearer "+scrapeSecret, nil); rec.Code != 404 {
		t.Fatalf("revoked token must return 404 on /metrics, got %d", rec.Code)
	}
	var keptVal string
	if err := q.db.QueryRow("SELECT value FROM settings WHERE key='system.metrics_token_digest'").Scan(&keptVal); err != nil || keptVal != "" {
		t.Fatalf("revoked token must keep empty settings row, got val=%q err=%v", keptVal, err)
	}
}

func TestTasksPaginationClearAndFrontendNotificationSemantics(t *testing.T) {
	q, _ := newTestQueue(t)
	adminToken := fixtureApprover(t, q)
	access := identity.Access{Reader: sessionQueries{q.db}, KeyFunc: q.JWTKey}

	r := gin.New()
	r.GET("/api/tasks", controller.ReadAccess(access, true), controller.TaskList(q))
	r.GET("/api/tasks/:id", controller.ReadAccess(access, true), controller.TaskDetail(q))
	controller.RegisterTaskClear(r, q, access)

	call := func(method, path string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		req := httptest.NewRequest(method, "http://fixture"+path, bytes.NewReader(raw))
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Authorization", "Bearer "+adminToken)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	rows := []struct {
		id              int64
		kind            string
		state           string
		approvalPending int
		updatedAt       float64
	}{
		{101, "fetch", "succeeded", 0, 1000.0},
		{102, "deploy", "succeeded", 0, 1010.0},
		{103, "deploy", "failed", 0, 1020.0},
		{104, "recover", "cancelled", 0, 1030.0},
		{105, "deploy", "queued", 1, 1040.0},
		{106, "deploy", "needs_attention", 0, 1050.0},
		{107, "deploy", "running", 0, 1060.0},
		{108, "fetch", "retry_wait", 0, 1070.0},
	}
	for _, x := range rows {
		execQueue(t, q, "INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,state,payload,max_retries,attempts,approval_pending,due_at,created_at,updated_at,owner,lease_until) VALUES(?,?,'rk-private','dk-private','target',?,'{\"tracker_id\":1,\"executor_id\":7,\"private_token\":\"leak-check\"}',0,1,?,0,?,?, 'lease-owner-secret',999999)",
			x.id, x.kind, x.state, x.approvalPending, x.updatedAt, x.updatedAt)
	}

	rec := call("GET", "/api/tasks?include_total=true&limit=3", nil)
	if rec.Code != 200 || rec.Header().Get("X-Total-Count") != "8" {
		t.Fatalf("unexpected task page: code=%d total=%q body=%s", rec.Code, rec.Header().Get("X-Total-Count"), rec.Body.String())
	}
	for _, priv := range []string{"private_token", "leak-check", "rk-private", "dk-private", "lease-owner-secret", "\"owner\"", "\"lease_until\""} {
		if strings.Contains(rec.Body.String(), priv) {
			t.Fatalf("GET /api/tasks leaked private field %q: %s", priv, rec.Body.String())
		}
	}
	var page1 []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &page1); err != nil || len(page1) != 3 {
		t.Fatalf("expected 3-item array, got err=%v len=%d", err, len(page1))
	}

	rec2 := call("GET", "/api/tasks?limit=3&before=106", nil)
	var page2 []map[string]any
	if err := json.Unmarshal(rec2.Body.Bytes(), &page2); err != nil || len(page2) != 3 || page2[0]["id"].(float64) != 105 || page2[0]["state"] != "awaiting_approval" {
		t.Fatalf("unexpected cursor page2: %v %s", err, rec2.Body.String())
	}

	recClear := call("POST", "/api/tasks/clear", fields{
		"read_tasks": []fields{
			{"id": 102, "updated_at": 1010.0},
			{"id": 103, "updated_at": 1019.0},
			{"id": 105, "updated_at": 9999.0},
		},
	})
	if recClear.Code != 200 || strings.TrimSpace(recClear.Body.String()) != "{\"cleared\":1}" {
		t.Fatalf("partial clear mismatch: %d %s", recClear.Code, recClear.Body.String())
	}
	recDetail := call("GET", "/api/tasks/102", nil)
	if recDetail.Code != 200 || !strings.Contains(recDetail.Body.String(), "\"cleared_at\"") {
		t.Fatalf("cleared task audit detail missing: %d %s", recDetail.Code, recDetail.Body.String())
	}

	recAll := call("POST", "/api/tasks/clear", nil)
	if recAll.Code != 200 || strings.TrimSpace(recAll.Body.String()) != "{\"cleared\":3}" {
		t.Fatalf("full clear mismatch: %d %s", recAll.Code, recAll.Body.String())
	}
	recRem := call("GET", "/api/tasks?include_total=true", nil)
	if recRem.Header().Get("X-Total-Count") != "4" {
		t.Fatalf("expected 4 remaining tasks, got %q %s", recRem.Header().Get("X-Total-Count"), recRem.Body.String())
	}
}

func TestReleasedObservabilityOracle(t *testing.T) {
	dir := os.Getenv("RT_OBSERVABILITY_DB")
	if dir == "" {
		t.Skip("requires released observability oracle")
	}
	q, err := OpenQueue(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()

	var meta struct {
		AdminToken  string  `json:"admin_token"`
		ViewerToken string  `json:"viewer_token"`
		ScrapeToken string  `json:"scrape_token"`
		OracleNow   float64 `json:"oracle_now"`
		Cases       []struct {
			Name    string            `json:"name"`
			Method  string            `json:"method"`
			Path    string            `json:"path"`
			Auth    string            `json:"auth"`
			Req     any               `json:"req"`
			Code    int               `json:"code"`
			Headers map[string]string `json:"headers"`
			Body    any               `json:"body"`
			Text    string            `json:"text"`
		} `json:"cases"`
	}
	raw, err := os.ReadFile(filepath.Join(dir, "observability_meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		t.Fatal(err)
	}

	oracleTime := time.UnixMicro(int64(meta.OracleNow * 1e6)).UTC()
	q.now = func() time.Time { return oracleTime }

	access := identity.Access{Reader: sessionQueries{q.db}, KeyFunc: q.JWTKey}
	r := gin.New()
	health := controller.Health{Check: q.Ping}
	r.GET("/api/health/live", health.Live)
	r.GET("/api/health/ready", health.Ready)
	controller.RegisterSettings(r, q, access)
	controller.RegisterObservability(r, q, access, controller.ObservabilityOptions{
		Now: func() time.Time { return oracleTime },
	})
	r.GET("/api/tasks", controller.ReadAccess(access, true), controller.TaskList(q))
	controller.RegisterTaskClear(r, q, access)

	parseProm := func(s string) (decl []string, samples map[string]float64, order []string) {
		samples = map[string]float64{}
		for _, line := range strings.Split(strings.TrimSpace(s), "\n") {
			if strings.HasPrefix(line, "# ") {
				decl = append(decl, line)
				continue
			}
			idx := strings.LastIndex(line, " ")
			if idx < 0 {
				continue
			}
			key := line[:idx]
			val, err := strconv.ParseFloat(line[idx+1:], 64)
			if err != nil {
				t.Fatalf("bad metric float on %q: %v", line, err)
			}
			samples[key] = val
			order = append(order, key)
		}
		return decl, samples, order
	}

	for _, c := range meta.Cases {
		t.Run(c.Name, func(t *testing.T) {
			var body []byte
			if c.Req != nil {
				body, _ = json.Marshal(c.Req)
			}
			req := httptest.NewRequest(c.Method, "http://fixture"+c.Path, bytes.NewReader(body))
			if c.Req != nil {
				req.Header.Set("Content-Type", "application/json")
			}
			switch c.Auth {
			case "admin":
				req.Header.Set("Authorization", "Bearer "+meta.AdminToken)
			case "viewer":
				req.Header.Set("Authorization", "Bearer "+meta.ViewerToken)
			case "metrics":
				req.Header.Set("Authorization", "Bearer "+meta.ScrapeToken)
			case "bad-metrics":
				req.Header.Set("Authorization", "Bearer wrong-metrics-token-99999999")
			}
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != c.Code {
				t.Fatalf("HTTP %d want %d; got=%s want=%v", rec.Code, c.Code, rec.Body.String(), c.Body)
			}
			for hk, hv := range c.Headers {
				if got := rec.Header().Get(hk); got != hv {
					t.Fatalf("header %s = %q, want %q", hk, got, hv)
				}
			}
			if c.Name == "metrics-ok-200" {
				gotText := rec.Body.String()
				for _, priv := range []string{"secret-payload-leak", "private_err_bucket_test", "oracle-priv-owner", meta.ScrapeToken} {
					if strings.Contains(gotText, priv) {
						t.Fatalf("metrics leaked private value %q", priv)
					}
				}
				gotDecl, gotSamples, gotOrder := parseProm(gotText)
				wantDecl, wantSamples, wantOrder := parseProm(c.Text)
				if !reflect.DeepEqual(gotDecl, wantDecl) {
					t.Fatalf("HELP/TYPE mismatch:\ngot:  %#v\nwant: %#v", gotDecl, wantDecl)
				}
				if !reflect.DeepEqual(gotOrder, wantOrder) {
					t.Fatalf("metric sample key/order mismatch:\ngot:  %#v\nwant: %#v", gotOrder, wantOrder)
				}
				for k, wantV := range wantSamples {
					gotV := gotSamples[k]
					if strings.Contains(k, "oldest_pending_seconds") {
						if math.Abs(gotV-wantV) > 5.0 {
							t.Fatalf("age gauge %s: got=%v want=%v (>5s diff)", k, gotV, wantV)
						}
					} else if math.Abs(gotV-wantV) > 1e-6 {
						t.Fatalf("gauge %s: got=%v want=%v", k, gotV, wantV)
					}
				}
				return
			}
			if c.Code >= 400 {
				var gotErr map[string]any
				if err := json.Unmarshal(rec.Body.Bytes(), &gotErr); err != nil {
					t.Fatalf("error body not json: %v", err)
				}
				if _, ok := gotErr["detail"]; !ok {
					t.Fatalf("missing detail: %s", rec.Body.String())
				}
				return
			}
			var got any
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("bad json: %v", err)
			}
			if !reflect.DeepEqual(got, c.Body) {
				gotJSON, _ := json.MarshalIndent(got, "", "  ")
				wantJSON, _ := json.MarshalIndent(c.Body, "", "  ")
				t.Fatalf("body mismatch:\ngot:\n%s\nwant:\n%s", gotJSON, wantJSON)
			}
		})
	}
}
