package sqlite

import (
	"database/sql"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend/domain/tasklist"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTaskPageFiltersAndPrivateData(t *testing.T) {
	dir, _ := fixture(t)
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(dir, "releases.db")}).String())
	if err != nil {
		t.Fatal(err)
	}
	seed, err := os.ReadFile("../../testdata/taskpage/seed.sql")
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(string(seed))
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	p, err := OpenPreview(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	failed, fetch := "failed", "fetch"
	before := int64(11)
	rows, n, err := p.ListTasks(t.Context(), tasklist.Filter{Before: &before, Category: &failed, Kind: &fetch, Search: "  PREVIEW  ", Limit: 1, Offset: 1, IncludeTotal: true})
	if err != nil || n != 3 || len(rows) != 1 || rows[0].ID != 5 {
		t.Fatalf("page: %v total %d, items %d", err, n, len(rows))
	}
	b, err := json.Marshal(rows)
	if err != nil || strings.Contains(string(b), "private-fixture-marker") || len(rows[0].Target) != 3 {
		t.Fatal("invalid public row")
	}
	rows, _, err = p.ListTasks(t.Context(), tasklist.Filter{Search: "%", Limit: 10})
	if err != nil || len(rows) != 1 || rows[0].ID != 6 || string(rows[0].Result) != `{"observed":true}` {
		t.Fatal("literal search or result mapping failed")
	}
	rows, _, err = p.ListTasks(t.Context(), tasklist.Filter{Search: "no match", Limit: 10})
	if err != nil || rows == nil || len(rows) != 0 {
		t.Fatal("empty page must be []")
	}
}

func TestTaskVersionChanges(t *testing.T) {
	q, _ := newTestQueue(t)
	execQueue(t, q, `INSERT INTO deployment_environments(id,name,type,config,created_at,updated_at) VALUES(1,'fixture','docker','{}','now','now');
	INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,enabled,update_mode,target_ref,created_at,updated_at)
	VALUES(1,'fixture','docker',1,'fixture',1,'immediate','{}','now','now');
	INSERT INTO executor_run_history(id,executor_id,from_version,to_version,status,started_at,created_at,diagnostics) VALUES
	(41,1,NULL,NULL,'success','now','now','{"services":[{"service":"other","status":"skipped","from_version":"a:1","to_version":"a:1"},{"service":"api","from_version":"app:1","to_version":"app:2","message":"private-fixture"}]}'),
	(42,1,'1.0','2.0','success','now','now',NULL),
	(43,1,'app:latest','app:latest','success','now','now','{"same_tag_update":true}');
	INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,state,payload,max_retries,attempts,approval_pending,due_at,created_at,updated_at,result) VALUES
	(1,'deploy','1','a','group','succeeded','{"executor_id":1}',0,1,0,0,0,9,'{"run_id":41}'),
	(2,'deploy','1','b','chart','succeeded','{"executor_id":1}',0,1,0,0,0,10,'{"run_id":42}'),
	(3,'deploy','1','c','tag','succeeded','{"executor_id":1}',0,1,0,0,0,11,'{"run_id":43}'),
	(4,'recover','1','d','check','succeeded','{"executor_id":1}',0,1,0,0,0,12,'{"run_id":41,"readiness_recheck":true}'),
	(5,'deploy','2','e','other','failed','{"executor_id":2}',0,1,0,0,0,13,'{"run_id":42}'),
	(6,'deploy','1','f','approval','queued','{"executor_id":1}',0,0,1,0,0,14,'{"deployment_plan_id":7}');
	INSERT INTO deployment_plans(id,task_id,executor_id,target_id,fingerprint,identity_key,evidence_hash,summary,state,reason,created_at,expires_at) VALUES
	(7,6,1,'a','b','c','d','{"configuration_diff":{"lines":[{"path":"/compose/services/api/image","operation":"-","value":"\"app:2\""},{"path":"/compose/services/api/image","operation":"+","value":"\"app:3\""},{"path":"/image","operation":"-","redacted":true,"value":"\"private-fixture\""},{"path":"/image","operation":"+","value":"\"next\""}]}}','pending','configuration_drift',0,20),
	(8,3,1,'a','b','c','d','{"same_tag_updates":[{"tag":"latest","current_digest":"before","target_digest":"after"}]}','applied','configuration_drift',0,20);`)
	p := &Preview{db: q.db}
	items, _, err := p.ListTasks(t.Context(), tasklist.Filter{Limit: 10})
	if err != nil || len(items) != 6 {
		t.Fatalf("list: %d, %v", len(items), err)
	}
	want := map[int64]tasklist.VersionChange{
		1: {Service: "api", From: "app:1", To: "app:2"},
		2: {From: "1.0", To: "2.0"},
		3: {From: "app:latest", To: "app:latest", SameTag: true, CurrentDigest: "before", TargetDigest: "after"},
		6: {Service: "api", From: "app:2", To: "app:3"},
	}
	for _, item := range items {
		detail, err := p.TaskDetail(t.Context(), item.ID)
		if err != nil || detail == nil {
			t.Fatal(err)
		}
		for _, got := range [][]tasklist.VersionChange{item.VersionChanges, detail.VersionChanges} {
			if expected, ok := want[item.ID]; ok {
				if len(got) != 1 || got[0] != expected {
					t.Errorf("task %d: %+v", item.ID, got)
				}
			} else if len(got) != 0 {
				t.Errorf("unexpected changes for task %d: %+v", item.ID, got)
			}
		}
	}
	execQueue(t, q, `UPDATE deployment_plans SET state='approved' WHERE id=7; UPDATE tasks SET approval_pending=0 WHERE id=6;`)
	approved, err := p.TaskDetail(t.Context(), 6)
	if err != nil || approved == nil || len(approved.VersionChanges) != 1 || approved.VersionChanges[0] != want[6] {
		t.Fatalf("approved task lost its version change: %v", err)
	}
	execQueue(t, q, `UPDATE deployment_plans SET state='superseded' WHERE id=7`)
	stale, err := p.TaskDetail(t.Context(), 6)
	if err != nil || stale == nil || len(stale.VersionChanges) != 0 {
		t.Fatalf("superseded plan still visible: %v", err)
	}
}
