package sqlite

import (
	"database/sql"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReleasedApprovalCheck(t *testing.T) {
	dir := os.Getenv("RT_APPROVAL_DB")
	if dir == "" {
		t.Skip("requires released deployment approval oracle")
	}
	f, e := os.Open(filepath.Join(dir, "checks.json"))
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	var v struct {
		Task, Plan int64
		Ownership  []struct {
			Label, Reason string
			Evidence      deployplan.Evidence
		}
		Checks []struct {
			Label, Owner, Result string
			Now                  float64
			Payload              json.RawMessage
			Evidence             deployplan.Evidence
		}
	}
	d := json.NewDecoder(f)
	d.UseNumber()
	if e = d.Decode(&v); e != nil || len(v.Checks) != 6 {
		t.Fatal(e, len(v.Checks))
	}
	q, e := OpenQueue(t.Context(), dir)
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	for _, s := range v.Checks {
		q.now = func() time.Time { return time.Unix(int64(s.Now), 0) }
		id, e := q.VerifyDeploymentApproval(t.Context(), Claim{ID: v.Task, Owner: s.Owner, Payload: s.Payload}, s.Evidence)
		got := "ok"
		if e != nil {
			got = e.Error()
		}
		if got != s.Result || e == nil && id != v.Plan || e != nil && id != 0 {
			t.Fatalf("%s: got %s expected %s", s.Label, got, s.Result)
		}
	}
	var installation, target string
	if e = q.db.QueryRow(`SELECT installation_id FROM managed_deployment_identity WHERE singleton=1`).Scan(&installation); e != nil {
		t.Fatal(e)
	}
	if e = q.db.QueryRow(`SELECT target_id FROM deployment_plans WHERE id=?`, v.Plan).Scan(&target); e != nil {
		t.Fatal(e)
	}
	if len(v.Ownership) != 11 {
		t.Fatal("missing ownership vectors")
	}
	for _, s := range v.Ownership {
		review, e := deployplan.ReviewTask(v.Task, fields{"config_identity": "fixture"}, s.Evidence)
		if e != nil {
			t.Fatal(e)
		}
		var reason string
		e = q.transaction(t.Context(), func(tx *sql.Tx) error {
			var err error
			reason, err = deploymentOwnershipReason(t.Context(), tx, s.Evidence, installation, target, review.IdentityKey)
			return err
		})
		if e != nil || reason != s.Reason {
			t.Fatalf("%s: got %s want %s: %v", s.Label, reason, s.Reason, e)
		}
	}
	s := v.Checks[0]
	q.now = func() time.Time { return time.Unix(int64(s.Now), 0) }
	c := Claim{ID: v.Task, Owner: s.Owner, Payload: s.Payload}
	for _, failure := range []bool{false, true} {
		tmp := cloneFetchSnapshot(t, q, dir)
		qq, e := OpenQueue(t.Context(), tmp)
		if e != nil {
			t.Fatal(e)
		}
		func() {
			defer qq.Close()
			qq.now = q.now
			if _, e := qq.PrepareDeploymentRun(t.Context(), c, s.Evidence); e != errRunActive {
				t.Fatal("unregistered attempt", e)
			}
			if n, e := qq.StartAttempt(t.Context(), c); e != nil || n != 1 {
				t.Fatal(n, e)
			}
			if failure {
				execQueue(t, qq, `CREATE TRIGGER inject_receipt_failure BEFORE UPDATE OF result ON tasks BEGIN SELECT RAISE(ABORT,'fixture receipt failure'); END`)
			}
			run, e := qq.PrepareDeploymentRun(t.Context(), c, s.Evidence)
			if failure {
				if run != 0 || e == nil {
					t.Fatal("failed checkpoint retained run")
				}
				eqQuery(t, qq, "0", `SELECT count(*) FROM executor_run_history`)
				return
			}
			if e != nil || run <= 0 {
				t.Fatal("missing run", e)
			}
			eqQuery(t, qq, "1", `SELECT count(*) FROM tasks t JOIN executor_run_history r ON r.id=json_extract(t.result,'$.run_id') WHERE t.id=? AND r.id=? AND r.status='queued' AND json_type(t.result,'$.mutation_started')='false'`, c.ID, run)
			if _, e = qq.PrepareDeploymentRun(t.Context(), c, s.Evidence); e != errRunActive {
				t.Fatal("duplicate run", e)
			}
			if _, e = qq.RecoverExpired(t.Context(), true); e != nil {
				t.Fatal(e)
			}
			eqQuery(t, qq, "failed", `SELECT state FROM tasks WHERE id=?`, c.ID)
			eqQuery(t, qq, "1", `SELECT count(*) FROM executor_run_history WHERE id=? AND finished_at IS NOT NULL`, run)
		}()
	}
	eqQuery(t, q, "0", `SELECT coalesce(json_extract(result,'$.mutation_started'),0) FROM tasks WHERE id=?`, v.Task)
	execQueue(t, q, `UPDATE tasks SET result='{"mutation_started":true}' WHERE id=?`, v.Task)
	if _, e = q.VerifyDeploymentApproval(t.Context(), c, s.Evidence); e != errAlreadyStarted {
		t.Fatal("already written", e)
	}
	execQueue(t, q, `UPDATE tasks SET result='{}' WHERE id=?`, v.Task)
	execQueue(t, q, `DELETE FROM managed_targets`)
	if _, e = q.VerifyDeploymentApproval(t.Context(), c, s.Evidence); e != errManagedMissing {
		t.Fatal("missing ownership", e)
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM executor_run_history`)
}
