package sqlite

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
)

func TestApprovalCannotMergeArchivedOwners(t *testing.T) {
	q, _ := newTestQueue(t)
	q.now = func() time.Time { return time.Unix(100, 0) }
	var installation string
	if e := q.db.QueryRow(`SELECT installation_id FROM managed_deployment_identity WHERE singleton=1`).Scan(&installation); e != nil {
		t.Fatal(e)
	}
	const prefix = "releasetracker.io/"
	ev := deployplan.Evidence{Runtime: "fixture-engine", Target: "fixture-target", Configuration: fields{"image": "fixture:1"}, Recovery: "compose_config", Markers: []fields{{prefix + "managed-by": installation, prefix + "target-id": "old-a", prefix + "schema": "1", prefix + "deployment-id": "10"}, {prefix + "managed-by": installation, prefix + "target-id": "old-b", prefix + "schema": "1", prefix + "deployment-id": "20"}}}
	p := fields{"executor_id": json.Number("1"), "config_identity": "fixture"}
	raw, e := json.Marshal(p)
	if e != nil {
		t.Fatal(e)
	}
	review, e := deployplan.ReviewTask(100, p, ev)
	if e != nil {
		t.Fatal(e)
	}
	execQueue(t, q, `INSERT INTO deployment_environments(id,name,type,config,created_at,updated_at) VALUES(1,'fixture','docker','{}','now','now'); INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,enabled,update_mode,target_ref,created_at,updated_at) VALUES(1,'fixture','docker',1,'fixture',1,'immediate','{}','now','now')`)
	for _, c := range []struct {
		id, executor int
		target       string
	}{{10, 11, "old-a"}, {20, 22, "old-b"}} {
		execQueue(t, q, `INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,state,payload,result,max_retries,attempts,due_at,created_at,updated_at) VALUES(?,'deploy',?,?,'fixture','succeeded','{}','{"mutation_started":true}',0,1,0,0,0)`, c.id, c.target, c.target)
		execQueue(t, q, `INSERT INTO deployment_plans(id,task_id,executor_id,target_id,fingerprint,identity_key,evidence_hash,summary,state,reason,created_at,expires_at,approved_at,approved_by) VALUES(?,?,?,?, 'fixture',?,'fixture','{}','applied','unmanaged',0,50,1,'admin')`, c.id, c.id, c.executor, c.target, review.IdentityKey)
	}
	execQueue(t, q, `INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,state,payload,max_retries,attempts,due_at,created_at,updated_at,owner,lease_until) VALUES(100,'deploy','current','current','fixture','running',?,0,0,0,0,0,'owner',200)`, string(raw))
	execQueue(t, q, `INSERT INTO deployment_plans(id,task_id,executor_id,target_id,fingerprint,identity_key,evidence_hash,summary,state,reason,created_at,expires_at,approved_at,approved_by) VALUES(100,100,1,'current',?,?,?,'{}','approved','unmanaged',0,200,99,'admin')`, review.Fingerprint, review.IdentityKey, review.EvidenceHash)
	execQueue(t, q, `INSERT INTO managed_targets(target_id,executor_id,identity_key,created_at,updated_at) VALUES('current',1,?,0,0)`, review.IdentityKey)
	c := Claim{ID: 100, Owner: "owner", Payload: raw}
	if _, e = q.VerifyDeploymentApproval(t.Context(), c, ev); e == nil || e.Error() != "target_marker_conflict" {
		t.Fatal("distinct archived owners must not become one approved claim", e)
	}
	ev.Markers = ev.Markers[:1]
	review, e = deployplan.ReviewTask(100, p, ev)
	if e != nil {
		t.Fatal(e)
	}
	execQueue(t, q, `UPDATE deployment_plans SET fingerprint=? WHERE id=100`, review.Fingerprint)
	if _, e = q.VerifyDeploymentApproval(t.Context(), c, ev); e != nil {
		t.Fatal("one proven archived owner remains reclaimable", e)
	}
	execQueue(t, q, `UPDATE tasks SET result='{}' WHERE id=10`)
	if _, e = q.VerifyDeploymentApproval(t.Context(), c, ev); e == nil || e.Error() != "target_marker_conflict" {
		t.Fatal("preview alone is not an ownership proof", e)
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM executor_run_history`)
}
