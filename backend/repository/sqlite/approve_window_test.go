package sqlite

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
)

func TestReviewedApprovalWindow(t *testing.T) {
	for _, c := range []struct {
		name, stamp, zone, window, due string
		manual, failure                bool
	}{
		{name: "before opening", stamp: "2025-01-06T00:00:00Z", zone: "Asia/Shanghai", window: `{"start_time":"10:00","end_time":"11:00","days_of_week":[0]}`, due: "2025-01-06T02:00:00Z"},
		{name: "open", stamp: "2025-01-06T02:15:00Z", zone: "Asia/Shanghai", window: `{"start_time":"10:00","end_time":"11:00","days_of_week":[0]}`, due: "2025-01-06T02:15:00Z"},
		{name: "manual bypass", stamp: "2025-01-06T00:00:00Z", zone: "Asia/Shanghai", window: `{"start_time":"10:00","end_time":"11:00","days_of_week":[0]}`, due: "2025-01-06T00:00:00Z", manual: true},
		{name: "Monday early", stamp: "2025-01-05T17:00:00Z", zone: "Asia/Shanghai", window: `{"start_time":"23:00","end_time":"02:00","days_of_week":[0]}`, due: "2025-01-05T17:00:00Z"},
		{name: "Tuesday early closed", stamp: "2025-01-06T17:00:00Z", zone: "Asia/Shanghai", window: `{"start_time":"23:00","end_time":"02:00","days_of_week":[0]}`, due: "2025-01-12T16:00:00Z"},
		{name: "spring gap", stamp: "2025-03-09T06:00:00Z", zone: "America/New_York", window: `{"start_time":"02:30","end_time":"02:31"}`, due: "2025-03-10T06:30:00Z"},
		{name: "fall repeat", stamp: "2025-11-02T06:10:00Z", zone: "America/New_York", window: `{"start_time":"01:30","end_time":"01:31"}`, due: "2025-11-02T06:30:00Z"},
		{name: "unset window", stamp: "2025-01-06T00:00:00Z", due: "2025-01-06T00:05:00Z"},
		{name: "invalid zone falls back", stamp: "2025-01-06T00:00:00Z", zone: "invalid", window: `{"start_time":"01:00","end_time":"02:00"}`, due: "2025-01-06T01:00:00Z"},
		{name: "late failure", stamp: "2025-01-06T00:00:00Z", zone: "Asia/Shanghai", window: `{"start_time":"10:00","end_time":"11:00","days_of_week":[0]}`, due: "2025-01-06T02:00:00Z", failure: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			q, _ := newTestQueue(t)
			token := fixtureApprover(t, q)
			now, err := time.Parse(time.RFC3339, c.stamp)
			if err != nil {
				t.Fatal(err)
			}
			due, err := time.Parse(time.RFC3339, c.due)
			if err != nil {
				t.Fatal(err)
			}
			q.now = func() time.Time { return now }
			p := fields{"executor_id": json.Number("1"), "config_identity": "fixture", "manual": c.manual}
			raw, _ := json.Marshal(p)
			ev := deployplan.Evidence{Runtime: "fixture", Target: "fixture", Configuration: fields{"current_image": "nginx:1"}, Recovery: "container_config"}
			review, err := deployplan.ReviewTask(100, p, ev)
			if err != nil {
				t.Fatal(err)
			}
			execQueue(t, q, `INSERT INTO deployment_environments(id,name,type,config,created_at,updated_at) VALUES(1,'fixture','docker','{}','now','now'); INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,enabled,update_mode,target_ref,created_at,updated_at) VALUES(1,'fixture','docker',1,'fixture',1,'maintenance_window','{}','now','now')`)
			execQueue(t, q, `INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,state,payload,max_retries,attempts,approval_pending,due_at,created_at,updated_at) VALUES(100,'deploy','deployment-mutations','fixture','fixture','queued',?,0,0,1,0,0,0)`, string(raw))
			originalExpiry := epoch(now.Add(time.Minute))
			execQueue(t, q, `INSERT INTO deployment_plans(id,task_id,executor_id,target_id,fingerprint,identity_key,evidence_hash,summary,state,reason,created_at,expires_at) VALUES(101,100,1,'fixture',?,?,?,'{}','pending','unmanaged',0,?)`, review.Fingerprint, review.IdentityKey, review.EvidenceHash, originalExpiry)
			execQueue(t, q, `INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES('system.timezone',?,'now')`, c.zone)
			if c.window != "" {
				execQueue(t, q, `UPDATE executors SET maintenance_window=?`, c.window)
			}
			if c.failure {
				execQueue(t, q, `CREATE TRIGGER late_failure BEFORE UPDATE ON tasks BEGIN SELECT RAISE(ABORT,'fixture'); END`)
			}
			approve := func() error { return q.ApproveReviewedDeployment(t.Context(), token, 100, 101, review.Fingerprint, ev) }
			err = approve()
			if c.failure {
				if err == nil {
					t.Fatal("accepted failed transaction")
				}
				eqQuery(t, q, "pending:1", `SELECT p.state||':'||t.approval_pending FROM deployment_plans p JOIN tasks t ON t.id=p.task_id`)
				eqQuery(t, q, "0", `SELECT count(*) FROM managed_targets`)
				var expires float64
				if err = q.db.QueryRow(`SELECT expires_at FROM deployment_plans`).Scan(&expires); err != nil || expires != originalExpiry {
					t.Fatal(expires, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			// Repeated approval neither advances the window nor extends the existing grant.
			now = now.Add(time.Second)
			if err = approve(); err != nil {
				t.Fatal(err)
			}
			var storedDue, expires float64
			if err = q.db.QueryRow(`SELECT t.due_at,p.expires_at FROM tasks t JOIN deployment_plans p ON p.task_id=t.id`).Scan(&storedDue, &expires); err != nil {
				t.Fatal(err)
			}
			wantExpiry := originalExpiry
			if due.After(now.Add(-time.Second)) {
				wantExpiry = max(wantExpiry, epoch(due)+1800)
			}
			if storedDue != epoch(due) || expires != wantExpiry {
				t.Fatalf("due=%v expires=%v want %v %v", storedDue, expires, epoch(due), wantExpiry)
			}
			now = due.Add(-time.Second)
			claim, err := q.Claim(t.Context(), "deploy", time.Minute, 1)
			if err != nil || claim != nil {
				t.Fatal("claimed before approved window", claim, err)
			}
			now = due
			claim, err = q.Claim(t.Context(), "deploy", time.Minute, 1)
			if err != nil || claim == nil {
				t.Fatal("cannot claim at window", claim, err)
			}
		})
	}
}
