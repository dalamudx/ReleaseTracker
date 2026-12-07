package sqlite

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/runtimeprobe"
	"github.com/gin-gonic/gin"
)

func verifyStackTargetHTTP(t *testing.T, q *Queue, token string, want []fields) {
	t.Helper()
	r := gin.New()
	controller.RegisterRuntimeTargets(r, q, runtimeprobe.DiscoverTargets)
	req := httptest.NewRequest("GET", "/api/executors/runtime-connections/1/targets", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	var v struct {
		Items []fields
		Total int
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil || v.Total != len(want) || !reflect.DeepEqual(v.Items, want) {
		t.Fatal("real Stack target HTTP result differs", w.Code)
	}
}

func TestRuntimeTargetHTTP(t *testing.T) {
	q, _ := newTestQueue(t)
	token := fixtureApprover(t, q)
	execQueue(t, q, `INSERT INTO runtime_connections(id,name,type,enabled,config,created_at,updated_at) VALUES(10,'test','portainer',1,'{}','now','now')`)
	calls := 0
	mode := ""
	r := gin.New()
	controller.RegisterRuntimeTargets(r, q, func(ctx context.Context, m runtimeconn.Material, ns *string) ([]fields, error) {
		calls++
		switch mode {
		case "rotate":
			execQueue(t, q, `UPDATE runtime_connections SET config='{"endpoint_id":2}' WHERE id=10`)
		case "revoke":
			execQueue(t, q, `DELETE FROM sessions`)
		case "fail":
			return nil, errors.New("private-upstream-error")
		}
		return []fields{{"name": "private-target"}}, nil
	})
	for _, tc := range []struct {
		path, mode  string
		want, reads int
	}{{"10/targets", "", 200, 1}, {"missing/targets", "", 422, 0}, {"9/targets", "", 404, 0}, {"10/targets?namespace=", "", 422, 0}, {"10/targets?namespace=test", "", 400, 0}, {"10/targets", "fail", 400, 1}, {"10/targets", "rotate", 409, 1}, {"10/targets", "revoke", 401, 1}, {"10/targets", "", 401, 0}} {
		mode = tc.mode
		before := calls
		req := httptest.NewRequest("GET", "/api/executors/runtime-connections/"+tc.path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != tc.want || calls-before != tc.reads || strings.Contains(w.Body.String(), "private-target") != (tc.want == 200) || strings.Contains(w.Body.String(), "private-upstream-error") {
			t.Fatalf("%s %s: status %d, runtime calls %d", tc.path, mode, w.Code, calls-before)
		}
	}
	eqQuery(t, q, "0", `SELECT COUNT(*) FROM tasks`)
}
