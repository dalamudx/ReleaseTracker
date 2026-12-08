package sqlite

import (
	"net/http/httptest"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	"github.com/gin-gonic/gin"
)

func TestLogoutRevokesOnlyPresentedSession(t *testing.T) {
	q, _ := newTestQueue(t)
	token := fixtureApprover(t, q)
	execQueue(t, q, `UPDATE sessions SET refresh_token_hash='paired' WHERE user_id=77; INSERT INTO sessions(user_id,token_hash,refresh_token_hash,expires_at,created_at) VALUES(77,'other','other-refresh','2099-01-01','2026-01-01')`)
	r := gin.New()
	controller.RegisterLogout(r, q)
	for _, tc := range []struct {
		auth, cookie string
		code         int
		remaining    string
	}{
		{"", "", 401, "2"}, {"", token, 403, "2"}, {"Bearer unknown", token, 200, "2"}, {"Bearer " + token, "", 200, "1"}, {"Bearer " + token, "", 200, "1"},
	} {
		req := httptest.NewRequest("POST", "/api/auth/logout", nil)
		if tc.auth != "" {
			req.Header.Set("Authorization", tc.auth)
		}
		if tc.cookie != "" {
			req.Header.Set("Cookie", "releasetracker-access="+tc.cookie)
		}
		res := httptest.NewRecorder()
		r.ServeHTTP(res, req)
		if res.Code != tc.code {
			t.Fatalf("status %d want %d", res.Code, tc.code)
		}
		eqQuery(t, q, tc.remaining, `SELECT count(*) FROM sessions`)
	}
	eqQuery(t, q, "other", `SELECT token_hash FROM sessions WHERE refresh_token_hash='other-refresh'`)
}
