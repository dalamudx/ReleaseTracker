package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/legacyjson"
	"reflect"
	"strconv"
)

var errPlanChanged = errors.New("deployment_plan_changed")
var errLeaseLost = errors.New("task_lease_lost")
var errPayloadChanged = errors.New("task_payload_changed")
var errAlreadyStarted = errors.New("mutation_already_started")
var errManagedMissing = errors.New("managed_target_missing")

// VerifyDeploymentApproval checks a live lease and fresh evidence against the most recent persisted plan. It does not checkpoint, authorize a remote write alone, or start an attempt.
func (q *Queue) VerifyDeploymentApproval(ctx context.Context, c Claim, ev deployplan.Evidence) (int64, error) {
	var id int64
	e := q.transaction(ctx, func(tx *sql.Tx) error {
		var err error
		id, err = verifyDeploymentApproval(ctx, tx, c, ev, epoch(q.now()))
		return err
	})
	if e != nil {
		return 0, e
	}
	return id, nil
}
func verifyDeploymentApproval(ctx context.Context, tx *sql.Tx, c Claim, ev deployplan.Evidence, now float64) (int64, error) {
	var payload string
	var started int
	e := tx.QueryRowContext(ctx, `SELECT payload,COALESCE(json_extract(result,'$.mutation_started'),0) FROM tasks WHERE kind='deploy' AND `+owned, c.ID, c.Owner, now).Scan(&payload, &started)
	if errors.Is(e, sql.ErrNoRows) {
		return 0, errLeaseLost
	}
	if e != nil {
		return 0, e
	}
	p, e := materialJSON(&payload)
	if e != nil {
		return 0, errPayloadChanged
	}
	claimed := string(c.Payload)
	other, e := materialJSON(&claimed)
	if e != nil || !reflect.DeepEqual(p, other) {
		return 0, errPayloadChanged
	}
	if started != 0 {
		return 0, errAlreadyStarted
	}
	r, e := deployplan.ReviewTask(c.ID, p, ev)
	if e != nil {
		return 0, errPlanChanged
	}
	var id, executor int64
	var target, finger, summary, state string
	var expires float64
	e = tx.QueryRowContext(ctx, `SELECT id,executor_id,target_id,fingerprint,summary,state,expires_at FROM deployment_plans WHERE task_id=? ORDER BY id DESC LIMIT 1`, c.ID).Scan(&id, &executor, &target, &finger, &summary, &state, &expires)
	if errors.Is(e, sql.ErrNoRows) {
		return 0, errPlanChanged
	}
	if e != nil {
		return 0, e
	}
	if state != "approved" || expires <= now {
		return 0, errPlanChanged
	}
	n, ok := p["executor_id"].(json.Number)
	if !ok || string(n) != strconv.FormatInt(executor, 10) {
		return 0, errPlanChanged
	}
	sum, e := materialJSON(&summary)
	if e != nil {
		return 0, errPlanChanged
	}
	if h, ok := sum["helm_identity_review"].(fields); ok && len(h) > 0 {
		s, e := legacyjson.Compact([]any{r.Fingerprint, h})
		if e != nil {
			return 0, errPlanChanged
		}
		d := sha256.Sum256([]byte(s))
		r.Fingerprint = hex.EncodeToString(d[:])
	} else if sum["helm_identity_review"] != nil && !ok {
		return 0, errPlanChanged
	}
	if finger != r.Fingerprint {
		return 0, errPlanChanged
	}
	var installation string
	e = tx.QueryRowContext(ctx, `SELECT i.installation_id FROM managed_targets t JOIN managed_deployment_identity i ON i.singleton=1 WHERE t.target_id=? AND t.executor_id=? AND t.identity_key=?`, target, executor, r.IdentityKey).Scan(&installation)
	if errors.Is(e, sql.ErrNoRows) || e == nil && installation == "" {
		return 0, errManagedMissing
	}
	if e != nil {
		return 0, e
	}
	reason, e := deploymentOwnershipReason(ctx, tx, ev, installation, target, r.IdentityKey)
	if e != nil {
		return 0, e
	}
	if reason != "" && reason != "marker_missing" {
		return 0, errors.New(reason)
	}
	return id, nil
}
