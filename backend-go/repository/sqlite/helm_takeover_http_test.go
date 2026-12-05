package sqlite

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/helmrelease"
	"github.com/gin-gonic/gin"
	"net/http/httptest"
	"strings"
	"testing"
)

func checkHelmTakeoverHTTP(t *testing.T, q *Queue, token string, id int64, digest string) {
	t.Helper()
	r := gin.New()
	calls := 0
	controller.RegisterHelmTakeover(r, q, func(ctx context.Context, m runtimeconn.Material, ref fields) (deployplan.HelmTakeoverLive, error) {
		calls++
		return helmrelease.ReadTakeover(ctx, m, ref)
	})
	post := func(path, body, auth string, want int) deployplan.HelmTakeoverPreview {
		t.Helper()
		req := httptest.NewRequest("POST", fmt.Sprintf("/api/tasks/%d/helm-takeover/%s", id, path), strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+auth)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatal(path, w.Code, w.Body.String())
		}
		var out deployplan.HelmTakeoverPreview
		if want == 200 && json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatal("invalid preview")
		}
		return out
	}
	post("confirm", "{}", token, 400)
	post("preview", `{"record_uid":"untrusted"}`, token, 400)
	post("preview", "{}", "invalid", 401)
	if calls != 0 {
		t.Fatal("unauthorized remote read")
	}
	p := post("preview", "{}", token, 200)
	if p.Digest != digest || p.Action != deployplan.HelmReapplyAction || len(p.Fingerprint) != 64 {
		t.Fatal("invalid review")
	}
	post("confirm", fmt.Sprintf(`{"review_fingerprint":%q}`, strings.Repeat("0", 64)), token, 409)
	post("confirm", fmt.Sprintf(`{"review_fingerprint":%q}`, p.Fingerprint), token, 200)
}
