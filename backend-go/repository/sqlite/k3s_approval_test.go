package sqlite

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	rt "github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/runtimeprobe"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/source"
	"github.com/gin-gonic/gin"
)

func approveLiveKubeTask(t *testing.T, q *Queue, token string, task, plan int64, fingerprint string) {
	t.Helper()
	approveLiveTask(t, q, token, task, plan, fingerprint, func(ctx context.Context, executor, task int64) (deployplan.Evidence, error) {
		return q.ReviewKubeDeploymentTask(ctx, executor, task, rt.ReadKubeAdmission(source.ManifestMembership(q.DiscoverySource, nil)))
	})
}

func approveLiveTask(t *testing.T, q *Queue, token string, task, plan int64, fingerprint string, capture func(context.Context, int64, int64) (deployplan.Evidence, error)) {
	t.Helper()
	reads := 0
	read := func(ctx context.Context, executor, task int64) (deployplan.Evidence, error) {
		reads++
		return capture(ctx, executor, task)
	}
	router := gin.New()
	controller.RegisterDeploymentPlans(router, q, read)
	controller.RegisterDeploymentApproval(router, q, read)
	request := func(method, path, body string, status int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		if res.Code != status {
			t.Fatalf("live deployment approval HTTP: %d, want %d: %s", res.Code, status, res.Body.String())
		}
		return res.Body.Bytes()
	}
	var refreshed deployplan.Plan
	raw := request("GET", fmt.Sprintf("/api/tasks/%d/deployment-plan?refresh=true", task), "", 200)
	if e := json.Unmarshal(raw, &refreshed); e != nil || refreshed.ID != plan || refreshed.Fingerprint != fingerprint {
		t.Fatal("live deployment plan refresh changed", e)
	}
	path := fmt.Sprintf("/api/tasks/%d/approve", task)
	request("POST", path, fmt.Sprintf(`{"plan_id":%d,"fingerprint":"old","plan_reviewed":true}`, plan), 409)
	eqQuery(t, q, "queued:1:0", `SELECT state||':'||approval_pending||':'||attempts FROM tasks WHERE id=?`, task)
	body := fmt.Sprintf(`{"plan_id":%d,"fingerprint":%q,"plan_reviewed":true}`, plan, fingerprint)
	request("POST", path, body, 202)
	request("POST", path, body, 202)
	if reads != 2 {
		t.Fatal("unexpected live deployment evidence reads", reads)
	}
	eqQuery(t, q, "0", `SELECT attempts FROM tasks WHERE id=?`, task)
}
