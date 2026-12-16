package sqlite

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/api/controller"
	"github.com/gin-gonic/gin"
)

func commandRows(t *testing.T, q *Queue, query string) [][]any {
	t.Helper()
	rows, e := q.db.QueryContext(t.Context(), query)
	if e != nil {
		t.Fatal(e)
	}
	defer rows.Close()
	cols, e := rows.Columns()
	if e != nil {
		t.Fatal(e)
	}
	out := [][]any{}
	for rows.Next() {
		row := make([]any, len(cols))
		args := make([]any, len(cols))
		for i := range row {
			args[i] = &row[i]
		}
		if e = rows.Scan(args...); e != nil {
			t.Fatal(e)
		}
		out = append(out, row)
	}
	if e = rows.Err(); e != nil {
		t.Fatal(e)
	}
	return out
}

func TestReleasedTaskCommands(t *testing.T) {
	root := os.Getenv("RT_TASK_COMMANDS_DB")
	if root == "" {
		t.Skip("requires released task commands oracle")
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
	q.now = func() time.Time { return time.Unix(10000, 0) }
	var cases []struct {
		URL, Mode, SQL string
		Payloads       map[string]fields
		Triggers       int
		Code           int
		Body           fields
		Tasks, Plans   [][]any
		Results        map[string]fields
	}
	raw, e := os.ReadFile(filepath.Join(root, "task-commands.json"))
	if e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal(raw, &cases); e != nil || len(cases) != 45 {
		t.Fatal(len(cases), e)
	}
	token, e := os.ReadFile(filepath.Join(root, "access"))
	if e != nil {
		t.Fatal(e)
	}
	r := gin.New()
	controller.RegisterTaskCommands(r, q)
	// All live task write routes must share Gin's parameter name.
	controller.RegisterHelmTakeover(r, q, nil)
	for _, c := range cases {
		if c.SQL != "" {
			execQueue(t, q, c.SQL)
		}
		if c.Mode == "revoked" {
			execQueue(t, q, `DELETE FROM sessions`)
		}
		req := httptest.NewRequest("POST", c.URL, nil)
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
		payloads := map[string]fields{}
		for _, row := range commandRows(t, q, `SELECT id,payload FROM tasks WHERE id>=10 ORDER BY id`) {
			var value fields
			if e = json.Unmarshal([]byte(row[1].(string)), &value); e != nil {
				t.Fatal(e)
			}
			payloads[fmt.Sprint(row[0])] = value
		}
		if !reflect.DeepEqual(payloads, c.Payloads) {
			t.Fatalf("%s: retry payload mismatch", c.Mode)
		}
		results := map[string]fields{}
		for _, row := range commandRows(t, q, `SELECT id,COALESCE(result,'{}') FROM tasks ORDER BY id`) {
			var value fields
			if e = json.Unmarshal([]byte(row[1].(string)), &value); e != nil {
				t.Fatal(e)
			}
			results[fmt.Sprint(row[0])] = value
		}
		if !reflect.DeepEqual(results, c.Results) {
			t.Fatalf("%s: baseline result mismatch", c.URL)
		}
		var triggers int
		if e = q.db.QueryRow(`SELECT count(*) FROM task_triggers`).Scan(&triggers); e != nil || triggers != c.Triggers {
			t.Fatal(c.Mode, triggers, c.Triggers, e)
		}
		for _, pair := range []struct {
			query string
			want  [][]any
		}{{`SELECT id,state,approval_pending,updated_at,attempts,max_retries FROM tasks ORDER BY id`, c.Tasks}, {`SELECT id,state FROM deployment_plans ORDER BY id`, c.Plans}} {
			got, e := json.Marshal(commandRows(t, q, pair.query))
			if e != nil {
				t.Fatal(e)
			}
			want, e := json.Marshal(pair.want)
			if e != nil {
				t.Fatal(e)
			}
			if string(got) != string(want) {
				t.Fatalf("%s: got %s want %s", c.URL, got, want)
			}
		}
	}
	t.Logf("%d released task command responses, states, payloads and trigger counts match", len(cases))
}

func TestAdminTaskCancellation(t *testing.T) {
	q, _ := newTestQueue(t)
	token := fixtureApprover(t, q)
	execQueue(t, q, `INSERT INTO deployment_environments(id,name,type,config,created_at,updated_at) VALUES(1,'fixture','docker','{}','2026-01-01','2026-01-01');INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,update_mode,target_ref,created_at,updated_at) VALUES(1,'fixture','docker',1,'fixture','immediate','{}','2026-01-01','2026-01-01');INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,state,payload,max_retries,attempts,approval_pending,due_at,created_at,updated_at) VALUES(1,'deploy','fixture','fixture','fixture','queued','{"executor_id":1}',0,0,1,0,0,0);INSERT INTO deployment_plans(id,task_id,executor_id,target_id,fingerprint,identity_key,evidence_hash,summary,state,reason,created_at,expires_at) VALUES(1,1,1,'fixture','fixture','fixture','fixture','{}','approved','unmanaged',0,20000)`)
	if ok, e := q.CancelTask(t.Context(), "invalid", 1); ok || e == nil {
		t.Fatal("invalid session", ok, e)
	}
	execQueue(t, q, `UPDATE settings SET value='78' WHERE key='system.admin_user_id'`)
	if ok, e := q.CancelTask(t.Context(), token, 1); ok || e == nil {
		t.Fatal("non-admin cancellation", ok, e)
	}
	execQueue(t, q, `UPDATE settings SET value='77' WHERE key='system.admin_user_id';CREATE TRIGGER reject_plan_cancel BEFORE UPDATE ON deployment_plans BEGIN SELECT RAISE(ABORT,'fixture-private');END`)
	if ok, e := q.CancelTask(t.Context(), token, 1); ok || e == nil {
		t.Fatal("failed plan update", ok, e)
	}
	rows := commandRows(t, q, `SELECT t.state,t.approval_pending,p.state FROM tasks t JOIN deployment_plans p ON p.task_id=t.id WHERE t.id=1`)
	if !reflect.DeepEqual(rows, [][]any{{"queued", int64(1), "approved"}}) {
		t.Fatal("partial cancellation", rows)
	}
	execQueue(t, q, `DROP TRIGGER reject_plan_cancel`)
	if ok, e := q.CancelTask(t.Context(), token, 1); !ok || e != nil {
		t.Fatal("cancellation", ok, e)
	}
	if ok, e := q.CancelTask(t.Context(), token, 1); ok || e != nil {
		t.Fatal("repeat cancellation", ok, e)
	}
	rows = commandRows(t, q, `SELECT t.state,t.approval_pending,p.state FROM tasks t JOIN deployment_plans p ON p.task_id=t.id WHERE t.id=1`)
	if !reflect.DeepEqual(rows, [][]any{{"cancelled", int64(0), "cancelled"}}) {
		t.Fatal(rows)
	}
}

func TestAdminCancellationRacesClaim(t *testing.T) {
	q, _ := newTestQueue(t)
	token := fixtureApprover(t, q)
	id := addWork(t, q, taskReq("fetch", "fixture", `{}`), time.Now())
	type outcome struct {
		won bool
		err error
	}
	results := make(chan outcome, 2)
	go func() { ok, e := q.CancelTask(t.Context(), token, id); results <- outcome{ok, e} }()
	go func() { claim, e := q.Claim(t.Context(), "fetch", time.Minute, 1); results <- outcome{claim != nil, e} }()
	first, second := <-results, <-results
	if first.err != nil || second.err != nil || first.won == second.won {
		t.Fatal("cancel and claim must have one winner", first, second)
	}
}
