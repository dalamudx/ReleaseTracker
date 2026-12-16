package sqlite

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
)

func stageSnapshot(t *testing.T, q *Queue, query string) []fields {
	t.Helper()
	rows, e := q.db.QueryContext(t.Context(), query)
	if e != nil {
		t.Fatal(e)
	}
	defer rows.Close()
	columns, e := rows.Columns()
	if e != nil {
		t.Fatal(e)
	}
	out := []fields{}
	for rows.Next() {
		values := make([]any, len(columns))
		dest := make([]any, len(columns))
		for i := range values {
			dest[i] = &values[i]
		}
		if e = rows.Scan(dest...); e != nil {
			t.Fatal(e)
		}
		row := fields{}
		for i, k := range columns {
			v := values[i]
			if (k == "summary" || k == "payload" || k == "result") && v != nil {
				raw, ok := v.(string)
				if !ok {
					t.Fatalf("unexpected JSON storage %T", v)
				}
				if e = json.Unmarshal([]byte(raw), &v); e != nil {
					t.Fatal(e)
				}
			}
			row[k] = v
		}
		out = append(out, row)
	}
	if e = rows.Err(); e != nil {
		t.Fatal(e)
	}
	return out
}
func assertStageJSON(t *testing.T, label string, got, want any) {
	t.Helper()
	a, e := json.Marshal(got)
	if e != nil {
		t.Fatal(e)
	}
	b, e := json.Marshal(want)
	if e != nil {
		t.Fatal(e)
	}
	var x, y any
	if e = json.Unmarshal(a, &x); e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal(b, &y); e != nil {
		t.Fatal(e)
	}
	if !reflect.DeepEqual(x, y) {
		t.Fatalf("%s\ngot  %s\nwant %s", label, a, b)
	}
}

func TestReleasedDeploymentStage(t *testing.T) {
	root := os.Getenv("RT_STAGE_DB")
	if root == "" {
		t.Skip("requires released admission staging oracle")
	}
	raw, e := os.ReadFile(filepath.Join(root, "cases.json"))
	if e != nil {
		t.Fatal(e)
	}
	var cases []string
	if e = json.Unmarshal(raw, &cases); e != nil || len(cases) < 35 {
		t.Fatal(e, len(cases))
	}
	for _, label := range cases {
		t.Run(label, func(t *testing.T) {
			dir := filepath.Join(root, label)
			f, e := os.Open(filepath.Join(dir, "check.json"))
			if e != nil {
				t.Fatal(e)
			}
			defer f.Close()
			var v struct {
				Task struct {
					ID      int64
					Owner   string
					Payload json.RawMessage
				}
				Evidence deployplan.Evidence
				Plan     json.RawMessage
				Error    string
				Snapshot map[string]struct {
					Query string
					Rows  []fields
				}
			}
			d := json.NewDecoder(f)
			d.UseNumber()
			if e = d.Decode(&v); e != nil {
				t.Fatal(e)
			}
			q, e := OpenQueue(t.Context(), dir)
			if e != nil {
				t.Fatal(e)
			}
			defer q.Close()
			q.now = func() time.Time { return time.Unix(102, 0) }
			plan, e := q.StageDeployment(t.Context(), Claim{ID: v.Task.ID, Owner: v.Task.Owner, Payload: v.Task.Payload}, v.Evidence)
			reason := ""
			if e != nil {
				reason = e.Error()
			}
			if reason != v.Error {
				t.Fatalf("got %s want %s", reason, v.Error)
			}
			assertStageJSON(t, "plan", plan, v.Plan)
			for key, s := range v.Snapshot {
				assertStageJSON(t, key, stageSnapshot(t, q, s.Query), s.Rows)
			}
		})
	}
}

func stageFixture(t *testing.T) (*Queue, Claim, deployplan.Evidence) {
	t.Helper()
	q, _ := newTestQueue(t)
	q.now = func() time.Time { return time.Unix(102, 0) }
	execQueue(t, q, `INSERT INTO deployment_environments(id,name,type,config,created_at,updated_at) VALUES(1,'fixture','docker','{}','now','now'); INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,enabled,update_mode,target_ref,created_at,updated_at) VALUES(1,'fixture','docker',1,'fixture',1,'manual','{}','now','now')`)
	p := json.RawMessage(`{"executor_id":1,"config_identity":"fixture","manual":true,"selection_revision":7,"targets":[{"source_id":1,"channel":"stable","target":["1.1.0","sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"]}]}`)
	execQueue(t, q, `INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,state,payload,max_retries,attempts,due_at,created_at,updated_at,owner,lease_until) VALUES(100,'deploy','fixture','fixture','fixture','running',?,0,0,0,0,0,'owner',500)`, string(p))
	return q, Claim{ID: 100, Owner: "owner", Payload: p}, deployplan.Evidence{Runtime: "engine", Target: "container", Configuration: fields{"current_image": "nginx:1.0.0"}, Recovery: "container_config"}
}

func TestDeploymentStageAtomicRefresh(t *testing.T) {
	for _, failure := range []bool{false, true} {
		t.Run(map[bool]string{false: "refresh", true: "intent-failure"}[failure], func(t *testing.T) {
			q, c, ev := stageFixture(t)
			if failure {
				execQueue(t, q, `CREATE TRIGGER fail_intent BEFORE INSERT ON deployment_admission_events BEGIN SELECT RAISE(ABORT,'fixture'); END`)
			}
			p, e := q.StageDeployment(t.Context(), c, ev)
			if failure {
				if e == nil || p != nil {
					t.Fatal(p, e)
				}
				eqQuery(t, q, "running:owner:0", `SELECT state||':'||owner||':'||approval_pending FROM tasks WHERE id=100`)
				eqQuery(t, q, "0", `SELECT count(*) FROM deployment_plans`)
				return
			}
			if e != nil || p.State != "pending" || p.Reason != "unmanaged" {
				t.Fatal(p, e)
			}
			eqQuery(t, q, "queued:1:0", `SELECT state||':'||approval_pending||':'||attempts FROM tasks WHERE id=100`)
			if _, e = q.StageDeployment(t.Context(), c, ev); e == nil || e.Error() != "task_lease_lost" {
				t.Fatal(e)
			}
			var next *deployplan.Plan
			e = q.transaction(t.Context(), func(tx *sql.Tx) error {
				var err error
				next, err = q.stageDeployment(t.Context(), tx, c, ev, time.Unix(103, 0), true)
				return err
			})
			if e != nil || next.ID != p.ID || next.Fingerprint != p.Fingerprint {
				t.Fatal(next, e)
			}
			eqQuery(t, q, "1", `SELECT count(*) FROM deployment_admission_events`)
			eqQuery(t, q, "0", `SELECT count(*) FROM executor_run_history`)
		})
	}
}

func TestDeploymentStageRefreshDriftSummary(t *testing.T) {
	q, c, ev := stageFixture(t)
	var installation string
	if err := q.db.QueryRow(`SELECT installation_id FROM managed_deployment_identity WHERE singleton=1`).Scan(&installation); err != nil {
		t.Fatal(err)
	}
	ev.Markers = []fields{{"releasetracker.io/managed-by": installation, "releasetracker.io/target-id": "fixture", "releasetracker.io/schema": "1"}}
	review, err := deployplan.ReviewTask(c.ID, fields{"config_identity": "fixture"}, ev)
	if err != nil {
		t.Fatal(err)
	}
	execQueue(t, q, `INSERT INTO managed_targets(target_id,executor_id,identity_key,baseline,last_task_id,created_at,updated_at) VALUES('fixture',1,?,'previous',99,0,0)`, review.IdentityKey)
	p, err := q.StageDeployment(t.Context(), c, ev)
	if err != nil || p.Reason != "configuration_drift" || p.Summary["baseline_task_id"] != json.Number("99") {
		t.Fatal(p, err)
	}
	execQueue(t, q, `UPDATE deployment_plans SET summary=json_remove(summary,'$.baseline_task_id') WHERE task_id=100`)
	err = q.transaction(t.Context(), func(tx *sql.Tx) error {
		refreshed, err := q.stageDeployment(t.Context(), tx, c, ev, time.Unix(103, 0), true)
		if err == nil && (refreshed.ID != p.ID || refreshed.Fingerprint != p.Fingerprint || refreshed.State != "pending" || !reflect.DeepEqual(refreshed.Summary, p.Summary)) {
			t.Fatal(refreshed)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	eqQuery(t, q, "queued:1:0", `SELECT state||':'||approval_pending||':'||attempts FROM tasks WHERE id=100`)
}

func TestDeploymentStageRestorationRollback(t *testing.T) {
	q, c, ev := stageFixture(t)
	var installation string
	if e := q.db.QueryRow(`SELECT installation_id FROM managed_deployment_identity WHERE singleton=1`).Scan(&installation); e != nil {
		t.Fatal(e)
	}
	ev.Markers = []fields{{"releasetracker.io/managed-by": installation, "releasetracker.io/target-id": "fixture-target", "releasetracker.io/schema": "1", "releasetracker.io/deployment-id": "99"}}
	ev.PreRolloutHash = point("previous")
	ev.BaselineTaskID = point(int64(99))
	review, e := deployplan.ReviewTask(c.ID, fields{"config_identity": "fixture"}, ev)
	if e != nil {
		t.Fatal(e)
	}
	execQueue(t, q, `INSERT INTO managed_targets(target_id,executor_id,identity_key,baseline,last_task_id,created_at,updated_at) VALUES('fixture-target',1,?,'previous',99,0,0)`, review.IdentityKey)
	execQueue(t, q, `INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,state,payload,result,max_retries,attempts,due_at,created_at,updated_at) VALUES(99,'deploy','previous','previous','fixture','succeeded','{"executor_id":1}','{"mutation_started":true}',0,1,0,0,0)`)
	execQueue(t, q, `INSERT INTO deployment_plans(id,task_id,executor_id,target_id,fingerprint,identity_key,evidence_hash,summary,state,reason,created_at,expires_at,approved_at,approved_by) VALUES(99,99,1,'fixture-target','previous',?,'previous','{}','applied','unmanaged',0,50,1,'admin')`, review.IdentityKey)
	execQueue(t, q, `CREATE TRIGGER fail_plan BEFORE INSERT ON deployment_plans WHEN NEW.task_id=100 BEGIN SELECT RAISE(ABORT,'fixture'); END`)
	if p, e := q.StageDeployment(t.Context(), c, ev); e == nil || p != nil {
		t.Fatal(p, e)
	}
	eqQuery(t, q, "previous:0.0", `SELECT baseline||':'||updated_at FROM managed_targets WHERE executor_id=1`)
	eqQuery(t, q, "running:owner:0", `SELECT state||':'||owner||':'||attempts FROM tasks WHERE id=100`)
	eqQuery(t, q, "1", `SELECT count(*) FROM deployment_plans`)
	eqQuery(t, q, "0", `SELECT count(*) FROM deployment_admission_events`)
	execQueue(t, q, `DROP TRIGGER fail_plan`)
	p, e := q.StageDeployment(t.Context(), c, ev)
	if e != nil || p.State != "approved" || p.Reason != "managed" {
		t.Fatal(p, e)
	}
	eqQuery(t, q, review.EvidenceHash, `SELECT baseline FROM managed_targets WHERE executor_id=1`)
}

func TestDeploymentStageLeavesApprovalQueueAfterBaselineRefresh(t *testing.T) {
	q, c, ev := stageFixture(t)
	p, e := q.StageDeployment(t.Context(), c, ev)
	if e != nil {
		t.Fatal(e)
	}
	var installation string
	if e = q.db.QueryRow(`SELECT installation_id FROM managed_deployment_identity WHERE singleton=1`).Scan(&installation); e != nil {
		t.Fatal(e)
	}
	ev.Markers = []fields{{"releasetracker.io/managed-by": installation, "releasetracker.io/target-id": p.TargetID, "releasetracker.io/schema": "1"}}
	review, e := deployplan.ReviewTask(c.ID, fields{"config_identity": "fixture"}, ev)
	if e != nil {
		t.Fatal(e)
	}
	execQueue(t, q, `INSERT INTO managed_targets(target_id,executor_id,identity_key,baseline,created_at,updated_at) VALUES(?,1,?,?,0,0)`, p.TargetID, review.IdentityKey, review.EvidenceHash)
	e = q.transaction(t.Context(), func(tx *sql.Tx) error {
		var err error
		p, err = q.stageDeployment(t.Context(), tx, c, ev, time.Unix(103, 0), true)
		return err
	})
	if e != nil || p.State != "approved" || p.Reason != "managed" {
		t.Fatal(p, e)
	}
	eqQuery(t, q, "queued:0:103.0:0", `SELECT state||':'||approval_pending||':'||due_at||':'||attempts FROM tasks WHERE id=100`)
	eqQuery(t, q, "1", `SELECT count(*) FROM deployment_plans WHERE state='superseded'`)
	eqQuery(t, q, "0", `SELECT count(*) FROM executor_run_history`)
	execQueue(t, q, `UPDATE tasks SET state='cancelled',approval_pending=1 WHERE id=100`)
	e = q.transaction(t.Context(), func(tx *sql.Tx) error {
		_, err := q.stageDeployment(t.Context(), tx, c, ev, time.Unix(104, 0), true)
		return err
	})
	if e == nil || e.Error() != "task_lease_lost" {
		t.Fatal(e)
	}
}
