package sqlite

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/dalamudx/ReleaseTracker/backend/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/sshruntime"
	"github.com/gin-gonic/gin"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestLiveReleasedSSHDiscoveryHTTP(t *testing.T) {
	dir := os.Getenv("RT_WORKLOAD_DB")
	if dir == "" || os.Getenv("RT_SSH_QUEUE_PEER") == "" {
		t.Skip("requires isolated SSH fixture")
	}
	parent, e := OpenQueue(t.Context(), dir)
	if e != nil {
		t.Fatal(e)
	}
	defer parent.Close()
	q, e := OpenQueue(t.Context(), cloneFetchSnapshot(t, parent, dir))
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	token := fixtureApprover(t, q)
	var id, owner int64
	if e = q.db.QueryRow(`SELECT deployment_environment_id,id FROM executors WHERE name='rt-owned-0'`).Scan(&id, &owner); e != nil {
		t.Fatal(e)
	}
	router := gin.New()
	calls := 0
	controller.RegisterSSHDiscovery(router, q, func(ctx context.Context, m deployenv.Material, j *deployenv.Material) (deployenv.ProjectDiscovery, error) {
		calls++
		return sshruntime.DiscoverProjects(ctx, m, j)
	})
	req := func(body, auth string, status, n int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("POST", "/api/executors/ssh/compose/discover", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+auth)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != status || calls != n {
			t.Fatalf("status=%d calls=%d; expected %d/%d", w.Code, calls, status, n)
		}
		return w
	}
	body := fmt.Sprintf(`{"deployment_environment_id":%d}`, id)
	req(body, "invalid", 401, 0)
	req(`{"deployment_environment_id":1,"host":"127.0.0.1"}`, token, 422, 0)
	req(`{"deployment_environment_id":99999999}`, token, 404, 0)
	check := func(n int) {
		w := req(body, token, 200, n)
		var v deployenv.ProjectDiscovery
		if e := json.Unmarshal(w.Body.Bytes(), &v); e != nil || len(v.Items) != 1 || !v.Items[0].Verified || v.Items[0].Owner == nil || v.Items[0].Owner.ID != owner || v.Items[0].Project != "rt-owned-0" || !v.ReadOnly || len(v.Tools) != 4 || strings.Contains(w.Body.String(), "isolated-daemon") || strings.Contains(w.Body.String(), "target-only") {
			t.Fatal("wrong or private discovery response")
		}
	}
	check(1)
	execQueue(t, q, `DELETE FROM ssh_compose_ownership WHERE executor_id=?`, owner)
	check(2)
	execQueue(t, q, `UPDATE deployment_environments SET enabled=0 WHERE id=?`, id)
	req(body, token, 400, 2)
	execQueue(t, q, `DELETE FROM sessions`)
	req(body, token, 401, 2)
}
