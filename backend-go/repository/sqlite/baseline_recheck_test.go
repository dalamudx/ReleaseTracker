package sqlite

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/taskmgmt"
	"github.com/gin-gonic/gin"
)

func TestAdminBaselineRecheck(t *testing.T) {
	q, _ := newTestQueue(t)
	token := fixtureApprover(t, q)
	q.now = func() time.Time { return time.Unix(10000, 0) }
	original := `{"baseline_status":"needs_attention","baseline_attempts":9,"baseline_next_attempt":99999,"mutation_started":true,"receipt":{"keep":9007199254740993}}`
	execQueue(t, q, `INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,state,payload,result,max_retries,attempts,due_at,created_at,updated_at) VALUES(1,'deploy','fixture','fixture','fixture','succeeded','{}',?,4,3,500,0,10)`, original)
	if e := q.RecheckBaseline(t.Context(), "invalid", 1); !errors.Is(e, identity.ErrInvalid) {
		t.Fatal(e)
	}
	execQueue(t, q, `UPDATE settings SET value='78' WHERE key='system.admin_user_id'`)
	if e := q.RecheckBaseline(t.Context(), token, 1); !errors.Is(e, identity.ErrForbidden) {
		t.Fatal(e)
	}
	execQueue(t, q, `UPDATE settings SET value='77' WHERE key='system.admin_user_id';CREATE TRIGGER reject_baseline BEFORE UPDATE ON tasks BEGIN SELECT RAISE(ABORT,'fixture-private-baseline');END`)
	r := gin.New()
	controller.RegisterTaskCommands(r, q)
	req := httptest.NewRequest("POST", "/api/tasks/1/baseline/recheck", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	r.ServeHTTP(response, req)
	if response.Code != 500 || strings.Contains(response.Body.String(), "fixture-private") {
		t.Fatal(response.Code, response.Body.String())
	}
	eqQuery(t, q, original, `SELECT result FROM tasks WHERE id=1`)
	eqQuery(t, q, "10", `SELECT CAST(updated_at AS INTEGER) FROM tasks WHERE id=1`)
	execQueue(t, q, `DROP TRIGGER reject_baseline`)
	for range 2 {
		if e := q.RecheckBaseline(t.Context(), token, 1); e != nil {
			t.Fatal(e)
		}
		var raw string
		if e := q.db.QueryRow(`SELECT result FROM tasks WHERE id=1`).Scan(&raw); e != nil {
			t.Fatal(e)
		}
		result, e := materialJSON(&raw)
		if e != nil || result["baseline_status"] != "pending" || result["baseline_attempts"] != json.Number("0") || result["baseline_next_attempt"] != json.Number("10000") || result["mutation_started"] != true || result["receipt"].(map[string]any)["keep"] != json.Number("9007199254740993") {
			t.Fatal(result, e)
		}
		eqQuery(t, q, "succeeded:3:4:500", `SELECT state||':'||attempts||':'||max_retries||':'||CAST(due_at AS INTEGER) FROM tasks WHERE id=1`)
		eqQuery(t, q, "1", `SELECT count(*) FROM tasks`)
	}
	if e := q.RecheckBaseline(t.Context(), token, 999); !errors.Is(e, taskmgmt.ErrMissing) {
		t.Fatal(e)
	}
	execQueue(t, q, `UPDATE tasks SET state='running' WHERE id=1`)
	if e := q.RecheckBaseline(t.Context(), token, 1); !errors.Is(e, taskmgmt.ErrBaselineRecheck) {
		t.Fatal(e)
	}
	execQueue(t, q, `DELETE FROM sessions`)
	if e := q.RecheckBaseline(t.Context(), token, 1); !errors.Is(e, identity.ErrRevoked) {
		t.Fatal(e)
	}
}
