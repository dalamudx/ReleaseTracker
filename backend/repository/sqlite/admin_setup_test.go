package sqlite

import (
	"errors"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/policy"
	"github.com/gin-gonic/gin"
)

func TestAdminSetupAtomicSession(t *testing.T) {
	q, _ := newTestQueue(t)
	ctx := t.Context()
	if err := q.EnsureAdminUser(ctx); err != nil {
		t.Fatal(err)
	}
	if err := q.DeleteSetting(ctx, adminSetupPendingKey); !errors.Is(err, policy.ErrReservedSetting) {
		t.Fatal("setup marker must be reserved")
	}
	clock := time.Now()
	now := func() time.Time { return clock }
	setup, code := identity.NewSetupCode(now)
	if _, err := q.Login(ctx, "admin", code, nil, nil); err != identity.ErrReset {
		t.Fatalf("setup code must not log in: %v", err)
	}
	const password = "first-login-password"
	for _, tc := range []struct {
		code, password string
		want           error
	}{
		{"wrong", password, identity.ErrSetupCode},
		{code, strings.ToLower(code), identity.ErrSetupPassword},
		{" " + strings.ReplaceAll(code, "-", "") + " ", strings.ToLower(code), identity.ErrSetupPassword},
		{"wrong-code", "wrong-code", identity.ErrSetupCode},
		{code, "admin", identity.ErrPasswordTooShort},
		{code, strings.Repeat("界", 7), identity.ErrPasswordTooShort},
		{code, strings.Repeat("界", 25), identity.ErrPasswordTooLong},
	} {
		if _, err := q.CompleteAdminSetup(ctx, setup, tc.code, tc.password, nil, nil); err != tc.want {
			t.Fatalf("got %v, want %v", err, tc.want)
		}
	}
	clock = clock.Add(30 * time.Minute)
	if err := setup.Validate(code, password); err != identity.ErrSetupExpired {
		t.Fatalf("expired code: %v", err)
	}
	setup, fresh := identity.NewSetupCode(now)
	if err := setup.Validate(code, password); err != identity.ErrSetupCode {
		t.Fatalf("old code: %v", err)
	}
	fresh = strings.ReplaceAll(strings.ToLower(fresh), "-", "")
	execQueue(t, q, `CREATE TRIGGER fail_session BEFORE INSERT ON sessions BEGIN SELECT RAISE(ABORT,'failed session'); END`)
	if _, err := q.CompleteAdminSetup(ctx, setup, fresh, password, nil, nil); err == nil {
		t.Fatal("session failure must roll back setup")
	}
	execQueue(t, q, `DROP TRIGGER fail_session`)
	results := make(chan error, 2)
	for range 2 {
		go func() {
			login, err := q.CompleteAdminSetup(ctx, setup, fresh, password, nil, nil)
			if err == nil && (login.User.Username != "admin" || login.Token.Access == "") {
				err = errors.New("missing signed-in administrator")
			}
			results <- err
		}()
	}
	a, b := <-results, <-results
	if !(a == nil && b == identity.ErrSetupComplete || b == nil && a == identity.ErrSetupComplete) {
		t.Fatalf("expected one successful setup: %v, %v", a, b)
	}
	var count int
	if err := q.db.QueryRow(`SELECT count(*) FROM sessions`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("session count: %d, %v", count, err)
	}
	execQueue(t, q, `UPDATE users SET username='renamed'`)
	if err := q.EnsureAdminUser(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Login(ctx, "renamed", password, nil, nil); err != nil {
		t.Fatal(err)
	}
	execQueue(t, q, `DELETE FROM sessions; DELETE FROM users`)
	if err := q.EnsureAdminUser(ctx); err == nil {
		t.Fatal("missing stable administrator must not reopen setup")
	}
}

func TestAdminSetupGateAndCLI(t *testing.T) {
	q, dir := newTestQueue(t)
	ctx := t.Context()
	if err := q.EnsureAdminUser(ctx); err != nil {
		t.Fatal(err)
	}
	clock := time.Now()
	now := func() time.Time { return clock }
	setup, code := identity.NewSetupCode(now)
	r := gin.New()
	controller.ConfigureHTTPSecurity(r, q, controller.NewLoginRateLimiter(2, 10, time.Minute, now))
	var resumes atomic.Int32
	controller.RegisterAdminSetup(r, q, setup, func() { resumes.Add(1) })
	r.GET("/api/auth/oidc/providers", func(c *gin.Context) { c.Status(200) })
	request := func(method, path string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(`{"setup_code":"wrong","password":"long-enough"}`))
		req.Header.Set("X-ReleaseTracker-Browser", "1")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want || strings.Contains(w.Body.String(), code) {
			t.Fatalf("%s: status %d, want %d", path, w.Code, want)
		}
		return w
	}
	assertStatus := func(want string) {
		t.Helper()
		w := request("GET", "/api/auth/setup/status", 200)
		if w.Header().Get("Cache-Control") != "no-store" || w.Body.String() != want {
			t.Fatal("unexpected setup status or cache policy")
		}
	}
	assertStatus(`{"expired":false,"required":true}`)
	request("GET", "/api/auth/oidc/providers", 403)
	for _, status := range []int{400, 400, 429} {
		request("POST", "/api/auth/setup", status)
	}
	clock = clock.Add(30 * time.Minute)
	assertStatus(`{"expired":true,"required":true}`)
	request("POST", "/api/auth/setup", 410)
	if _, err := ResetAdminPassword(ctx, dir, "recovered-password"); err != nil {
		t.Fatal(err)
	}
	assertStatus(`{"expired":false,"required":false}`)
	request("GET", "/api/auth/oidc/providers", 200)
	request("POST", "/api/auth/setup", 409)
	if resumes.Load() != 1 {
		t.Fatal("CLI setup must release the gate once")
	}
}
