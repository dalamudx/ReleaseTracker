package sqlite

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend/api/controller"
	"github.com/gin-gonic/gin"
)

func historyRunIDs(t *testing.T, q *Queue) []int64 {
	t.Helper()
	rows, e := q.db.QueryContext(t.Context(), `SELECT id FROM executor_run_history ORDER BY id`)
	if e != nil {
		t.Fatal(e)
	}
	defer rows.Close()
	ids := []int64{}
	for rows.Next() {
		var id int64
		if e = rows.Scan(&id); e != nil {
			t.Fatal(e)
		}
		ids = append(ids, id)
	}
	if e = rows.Err(); e != nil {
		t.Fatal(e)
	}
	return ids
}

func TestReleasedExecutorHistoryClear(t *testing.T) {
	root := os.Getenv("RT_EXECUTOR_HISTORY_DB")
	if root == "" {
		t.Skip("requires executor-history admin response oracle")
	}
	dir := t.TempDir()
	for _, name := range []string{"releases.db", "system-secrets.json"} {
		raw, e := os.ReadFile(filepath.Join(root, name))
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(dir, name), raw, 0600); e != nil {
			t.Fatal(e)
		}
	}
	q, e := OpenQueue(t.Context(), dir)
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	var cases []struct {
		URL, Mode string
		Code      int
		Body      fields
		Remaining []int64
	}
	raw, e := os.ReadFile(filepath.Join(root, "executor-history-clear.json"))
	if e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal(raw, &cases); e != nil || len(cases) != 7 {
		t.Fatal(e, len(cases))
	}
	token, e := os.ReadFile(filepath.Join(root, "access"))
	if e != nil {
		t.Fatal(e)
	}
	r := gin.New()
	controller.RegisterExecutorHistoryWrites(r, q)
	for _, c := range cases {
		if c.Mode == "revoked" {
			execQueue(t, q, `DELETE FROM sessions`)
		}
		req := httptest.NewRequest("DELETE", c.URL, nil)
		switch c.Mode {
		case "unauthenticated":
		case "no-csrf":
			req.Header.Set("Cookie", "releasetracker-access="+string(token))
		default:
			req.Header.Set("Authorization", "Bearer "+string(token))
		}
		res := httptest.NewRecorder()
		r.ServeHTTP(res, req)
		var got fields
		if e = json.Unmarshal(res.Body.Bytes(), &got); e != nil || res.Code != c.Code || !reflect.DeepEqual(got, c.Body) {
			t.Fatalf("%s %s: %d %s want %d %v: %v", c.Mode, c.URL, res.Code, res.Body.String(), c.Code, c.Body, e)
		}
		if ids := historyRunIDs(t, q); !reflect.DeepEqual(ids, c.Remaining) {
			t.Fatal("remaining history", ids, c.Remaining)
		}
	}
	t.Logf("%d released clear-history responses and retained row sets match", len(cases))
}

func TestClearExecutorHistoryReferences(t *testing.T) {
	q, _ := newTestQueue(t)
	token := fixtureApprover(t, q)
	execQueue(t, q, `INSERT INTO deployment_environments(id,name,type,config,created_at,updated_at) VALUES(1,'fixture','docker','{}','2026-01-01','2026-01-01')`)
	for id := 1; id <= 2; id++ {
		execQueue(t, q, `INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,update_mode,target_ref,created_at,updated_at) VALUES(?,?,'docker',1,'fixture','immediate','{}','2026-01-01','2026-01-01')`, id, id)
	}
	for index, status := range []string{"success", "failed", "success", "failed", "failed", "success", "success", "success", "queued", "running", "health_checking", "success", "skipped", "success"} {
		owner := 1
		if index == 13 {
			owner = 2
		}
		execQueue(t, q, `INSERT INTO executor_run_history(id,executor_id,started_at,status,created_at) VALUES(?,?,'2026-01-01',?,'2026-01-01')`, index+1, owner, status)
	}
	execQueue(t, q, `INSERT INTO executor_snapshots(id,executor_id,executor_run_id,locked,created_at,updated_at) VALUES(33,1,3,1,'2026-01-01','2026-01-01');INSERT INTO executor_snapshot_claims(snapshot_id,executor_id,executor_run_id,claimed_at) VALUES(33,1,8,'2026-01-01')`)
	execQueue(t, q, `INSERT INTO executor_notification_intents(run_id,final_result,payload,notify_health_result,available_at,created_at) VALUES(4,'failed','{}',0,0,0);INSERT INTO executor_notification_outbox(run_id,notifier_id,event,final_result,payload,available_at,created_at) VALUES(7,1,'deployment','success','{}',0,0)`)
	for id := 501; id <= 502; id++ {
		result := `{}`
		if id == 502 {
			result = `{"run_id":6}`
		}
		execQueue(t, q, `INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,state,payload,result,max_retries,attempts,approval_pending,due_at,created_at,updated_at) VALUES(?,'deploy','fixture',?,'fixture','succeeded','{"executor_id":1}',?,0,1,0,0,0,0)`, id, id, result)
	}
	execQueue(t, q, `INSERT INTO deployment_observations(task_id,run_id,executor_id,resource_scope,executor_config,verification,finalization,started_at,deadline,due_at,state) VALUES(501,5,1,'fixture','{}','{}','{}',0,0,0,'completed')`)
	before := historyRunIDs(t, q)
	if n, e := q.ClearExecutorHistory(t.Context(), "invalid", 1); e == nil || n != 0 {
		t.Fatal("unauthenticated cleanup", n, e)
	}
	execQueue(t, q, `UPDATE settings SET value='78' WHERE key='system.admin_user_id'`)
	if n, e := q.ClearExecutorHistory(t.Context(), token, 1); e == nil || n != 0 {
		t.Fatal("non-admin cleanup", n, e)
	}
	execQueue(t, q, `UPDATE settings SET value='77' WHERE key='system.admin_user_id';CREATE TRIGGER fail_history_delete BEFORE DELETE ON executor_run_history WHEN OLD.id=2 BEGIN SELECT RAISE(ABORT,'fixture-private');END`)
	r := gin.New()
	controller.RegisterExecutorHistoryWrites(r, q)
	req := httptest.NewRequest("DELETE", "/api/executors/1/history", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	res := httptest.NewRecorder()
	r.ServeHTTP(res, req)
	if res.Code != 500 || res.Body.String() != `{"detail":"Executor history cleanup failed"}` {
		t.Fatal(res.Code, res.Body.String())
	}
	if !reflect.DeepEqual(before, historyRunIDs(t, q)) {
		t.Fatal("failed cleanup changed rows")
	}
	execQueue(t, q, `DROP TRIGGER fail_history_delete`)
	if n, e := q.ClearExecutorHistory(t.Context(), token, 1); e != nil || n != 3 {
		t.Fatal("cleanup", n, e)
	}
	if got := historyRunIDs(t, q); !reflect.DeepEqual(got, []int64{3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 14}) {
		t.Fatal("protected history", got)
	}
	if n, e := q.ClearExecutorHistory(t.Context(), token, 1); e != nil || n != 0 {
		t.Fatal("repeated cleanup", n, e)
	}
	var locked bool
	if e := q.db.QueryRowContext(t.Context(), `SELECT locked FROM executor_snapshots WHERE id=33`).Scan(&locked); e != nil || !locked {
		t.Fatal("snapshot lock changed", e)
	}
	for _, table := range []string{"executor_notification_intents", "executor_notification_outbox", "executor_snapshot_claims", "deployment_observations"} {
		var n int
		if e := q.db.QueryRowContext(t.Context(), `SELECT count(*) FROM `+table).Scan(&n); e != nil || n != 1 {
			t.Fatal(table, n, e)
		}
	}
	if _, e := q.ClearExecutorHistory(t.Context(), token, 999); e == nil {
		t.Fatal("missing executor accepted")
	}
}
