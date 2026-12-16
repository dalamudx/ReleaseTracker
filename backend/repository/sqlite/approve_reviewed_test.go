package sqlite

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"github.com/golang-jwt/jwt/v5"
	"testing"
	"time"
)

func fixtureApprover(t *testing.T, q *Queue) string {
	t.Helper()
	execQueue(t, q, `INSERT INTO users(id,username,email,password_hash,created_at) VALUES(77,'fixture-admin','admin@example.invalid','','2026-01-01T00:00:00');INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES('system.admin_user_id','77','2026-01-01T00:00:00')`)
	return fixtureApproverSession(t, q)
}

func fixtureApproverSession(t *testing.T, q *Queue) string {
	t.Helper()
	expiry := time.Now().UTC().Add(time.Hour)
	claims := jwt.MapClaims{"sub": "77", "type": "access", "exp": expiry.Unix()}
	token, e := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte(q.jwtSecret))
	if e != nil {
		t.Fatal(e)
	}
	h := sha256.Sum256([]byte(token))
	execQueue(t, q, `INSERT INTO sessions(user_id,token_hash,expires_at,created_at) VALUES(77,?,?,'2026-01-01')`, hex.EncodeToString(h[:]), expiry.Format(time.RFC3339))
	return token
}
func TestReviewedApproval(t *testing.T) {
	q, _ := newTestQueue(t)
	token := fixtureApprover(t, q)
	ctx := t.Context()
	now := time.Now()
	execQueue(t, q, `INSERT INTO deployment_environments(id,name,type,config,created_at,updated_at) VALUES(1,'fixture','docker','{}','now','now');INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,enabled,update_mode,target_ref,created_at,updated_at) VALUES(1,'fixture','docker',1,'fixture',1,'immediate','{}','now','now');INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,state,payload,max_retries,attempts,approval_pending,due_at,created_at,updated_at) VALUES(100,'deploy','deployment-mutations','fixture','fixture','queued','{"executor_id":1,"config_identity":"fixture","manual":true}',0,0,1,0,0,0)`)
	p := fields{"executor_id": json.Number("1"), "config_identity": "fixture", "manual": true}
	ev := deployplan.Evidence{Runtime: "fixture", Target: "fixture", Configuration: fields{"current_image": "nginx:1"}, Recovery: "container_config"}
	r, e := deployplan.ReviewTask(100, p, ev)
	if e != nil {
		t.Fatal(e)
	}
	execQueue(t, q, `INSERT INTO deployment_plans(id,task_id,executor_id,target_id,fingerprint,identity_key,evidence_hash,summary,state,reason,created_at,expires_at) VALUES(101,100,1,'fixture',?,?,?,'{}','pending','unmanaged',0,?)`, r.Fingerprint, r.IdentityKey, r.EvidenceHash, epoch(now.Add(time.Minute)))
	q.now = func() time.Time { return now }
	approve := func() error { return q.ApproveReviewedDeployment(ctx, token, 100, 101, r.Fingerprint, ev) }
	if e = q.ApproveReviewedDeployment(ctx, "bad", 100, 101, r.Fingerprint, ev); e != identity.ErrInvalid {
		t.Fatal(e)
	}
	ev.Target = "different"
	if e = approve(); e != errPlanChanged {
		t.Fatal(e)
	}
	ev.Target = "fixture"
	execQueue(t, q, `CREATE TRIGGER late_failure BEFORE UPDATE ON tasks BEGIN SELECT RAISE(ABORT,'fixture'); END`)
	if e = approve(); e == nil {
		t.Fatal("failed transaction accepted")
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM managed_targets`)
	execQueue(t, q, `DROP TRIGGER late_failure`)
	if e = approve(); e != nil {
		t.Fatal(e)
	}
	now = now.Add(time.Second)
	if e = approve(); e != nil {
		t.Fatal(e)
	}
	eqQuery(t, q, "fixture-admin:0", `SELECT approved_by||':'||approval_pending FROM deployment_plans p JOIN tasks t ON p.task_id=t.id WHERE p.id=101`)
	now = now.Add(time.Minute)
	if e = approve(); e != errPlanChanged {
		t.Fatal("expired receipt", e)
	}
	execQueue(t, q, `DELETE FROM sessions`)
	if e = approve(); e != identity.ErrRevoked {
		t.Fatal(e)
	}
}
