package sqlite

import (
	"bytes"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	"github.com/gin-gonic/gin"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
)

func TestRefreshReleasedPair(t *testing.T) {
	dir := os.Getenv("RT_REFRESH_DB")
	if dir == "" {
		t.Skip("requires released session pair")
	}
	q, err := OpenQueue(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	raw, err := os.ReadFile(filepath.Join(dir, "issued.json"))
	if err != nil {
		t.Fatal(err)
	}
	var old identity.TokenPair
	if err = json.Unmarshal(raw, &old); err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	controller.RegisterRefresh(r, q)
	post := func(path string, body map[string]string, code int) []byte {
		t.Helper()
		data, e := json.Marshal(body)
		if e != nil {
			t.Fatal(e)
		}
		req := httptest.NewRequest("POST", path, bytes.NewReader(data))
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		r.ServeHTTP(res, req)
		if res.Code != code {
			t.Fatalf("refresh HTTP status %d, want %d", res.Code, code)
		}
		return res.Body.Bytes()
	}
	path := "/api/auth/refresh"
	body := map[string]string{"refresh_token": old.Refresh}
	post(path+"?refresh_token=invalid", body, 400)
	post(path, map[string]string{"refresh_token": old.Access}, 401)
	post(path, map[string]string{"refresh_token": old.Refresh, "extra": "no"}, 422)
	raw = post(path, body, 200)
	post(path, body, 401)
	if err = os.WriteFile(filepath.Join(dir, "rotated.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
}
func TestRefreshRejectsInvalidSessionEvidence(t *testing.T) {
	q, _ := newTestQueue(t)
	ctx := t.Context()
	fixtureApprover(t, q)
	key := []byte(q.jwtSecret)
	for _, tc := range []string{"expired", "different-key", "different-user", "inactive", "reset"} {
		t.Run(tc, func(t *testing.T) {
			now := time.Now()
			sub := "77"
			signing := key
			switch tc {
			case "expired":
				now = now.Add(-8 * 24 * time.Hour)
			case "different-key":
				signing = []byte("disposable-unrelated-key")
			case "different-user":
				sub = "78"
			case "inactive":
				execQueue(t, q, `UPDATE users SET status='disabled' WHERE id=77`)
				defer execQueue(t, q, `UPDATE users SET status='active' WHERE id=77`)
			case "reset":
				execQueue(t, q, `INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES('system.admin_password_reset_required','true','now')`)
				defer execQueue(t, q, `DELETE FROM settings WHERE key='system.admin_password_reset_required'`)
			}
			pair, err := identity.NewPair(signing, sub, now)
			if err != nil {
				t.Fatal(err)
			}
			hash := identity.TokenHash(pair.Refresh)
			execQueue(t, q, `UPDATE sessions SET refresh_token_hash=?`, hash)
			want := identity.ErrRefresh
			if tc == "reset" {
				want = identity.ErrReset
			}
			if issued, err := q.Refresh(ctx, pair.Refresh); !errors.Is(err, want) || issued != (identity.TokenPair{}) {
				t.Fatal("unexpected refresh result", err)
			}
			eqQuery(t, q, hash, `SELECT refresh_token_hash FROM sessions`)
		})
	}
}
func TestConcurrentJWTKeyRotationAndRefresh(t *testing.T) {
	q, _ := newTestQueue(t)
	fixtureApprover(t, q)
	ctx := t.Context()
	var wg sync.WaitGroup
	wg.Go(func() {
		for range 20 {
			if _, err := q.RotateJWTSecret(ctx, nil, true); err != nil {
				t.Error(err)
				return
			}
		}
	})
	for range 50 {
		if _, err := q.Refresh(ctx, "invalid"); err == nil {
			t.Fatal("accepted invalid refresh token")
		}
	}
	wg.Wait()
}
func TestConcurrentRefreshRotatesOnePersistedSession(t *testing.T) {
	q, dir := newTestQueue(t)
	old := fixtureApprover(t, q)
	ctx := t.Context()
	key := []byte(q.jwtSecret)
	a := identity.Access{Reader: sessionQueries{q.db}, Key: key}
	issued, err := identity.NewPair(key, "77", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	execQueue(t, q, `UPDATE sessions SET refresh_token_hash=?, expires_at='1999-01-01T00:00:00' WHERE token_hash=?`, identity.TokenHash(issued.Refresh), identity.TokenHash(old))
	other, err := OpenQueue(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	execQueue(t, q, `CREATE TRIGGER reject_rotation BEFORE UPDATE ON sessions BEGIN SELECT RAISE(ABORT,'fixture');END`)
	if pair, err := q.Refresh(ctx, issued.Refresh); err == nil || pair != (identity.TokenPair{}) {
		t.Fatal("returned uncommitted pair")
	}
	execQueue(t, q, `DROP TRIGGER reject_rotation`)
	gate := make(chan struct{})
	var wg sync.WaitGroup
	var pairs [2]identity.TokenPair
	var errs [2]error
	for i, store := range []*Queue{q, other} {
		wg.Add(1)
		go func() { defer wg.Done(); <-gate; pairs[i], errs[i] = store.Refresh(ctx, issued.Refresh) }()
	}
	close(gate)
	wg.Wait()
	successes := 0
	for i, err := range errs {
		if err == nil {
			successes++
			u, err := a.Read(ctx, pairs[i].Access, false)
			if err != nil || u.ID != 77 {
				t.Fatal("rotated access rejected", err)
			}
			if err = q.Logout(ctx, pairs[i].Access); err != nil {
				t.Fatal(err)
			}
			if _, err = q.Refresh(ctx, pairs[i].Refresh); !errors.Is(err, identity.ErrRefresh) {
				t.Fatal("revoked refresh accepted", err)
			}
		} else if !errors.Is(err, identity.ErrRefresh) || pairs[i] != (identity.TokenPair{}) {
			t.Fatal("unexpected losing refresh", err)
		}
	}
	if successes != 1 {
		t.Fatal("successful rotations", successes)
	}
	if _, err = a.Read(ctx, old, false); !errors.Is(err, identity.ErrRevoked) {
		t.Fatal("old access retained", err)
	}
}
