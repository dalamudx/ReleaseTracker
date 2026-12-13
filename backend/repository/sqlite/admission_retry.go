package sqlite

import (
	"context"
	"database/sql"
	"errors"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/runtimeprobe"
)

const evidencePatience = 120

// AdmissionReadFailed never retries a mutation or charges a read-only inspection to the deployment budget.
func (q *Queue) AdmissionReadFailed(ctx context.Context, c Claim, cause error) error {
	if errors.Is(cause, errPayloadChanged) || errors.Is(cause, errStaleDesired) || errors.Is(cause, errSnapshotUnsupported) || errors.Is(cause, errNoManualTarget) || errors.Is(cause, sql.ErrNoRows) {
		return q.FailClaimedTask(ctx, c, "admission_failed")
	}
	limit, code, stalled := evidencePatience, "admission_evidence_unavailable", "admission_evidence_stalled"
	switch {
	case errors.Is(cause, deployplan.ErrKubeNeverPull):
		limit, stalled = 1, deployplan.ErrKubeNeverPull.Error()
	case errors.Is(cause, deployplan.ErrKubeImageRepository):
		limit, stalled = 1, deployplan.ErrKubeImageRepository.Error()
	case errors.Is(cause, deployplan.ErrKubeManifest):
		code, stalled = deployplan.ErrKubeManifest.Error(), deployplan.ErrKubeManifest.Error()
	case errors.Is(cause, runtimeprobe.ErrArtifactEvidence):
		code, stalled = runtimeprobe.ErrArtifactEvidence.Error(), runtimeprobe.ErrArtifactEvidence.Error()
	}
	now := epoch(q.now())
	r, err := q.db.ExecContext(ctx, `UPDATE tasks SET
		state=CASE WHEN coalesce(json_extract(result,'$.admission_evidence_failures'),0)+1>=? THEN 'needs_attention' ELSE 'queued' END,
		error_code=CASE WHEN coalesce(json_extract(result,'$.admission_evidence_failures'),0)+1>=? THEN ? ELSE ? END,
		result=json_set(coalesce(result,'{}'),'$.admission_evidence_failures',coalesce(json_extract(result,'$.admission_evidence_failures'),0)+1),
		due_at=?,updated_at=?,owner=NULL,lease_until=NULL
		WHERE `+owned+` AND kind='deploy' AND attempts=0 AND approval_pending=0 AND coalesce(json_extract(result,'$.mutation_started'),0)=0`,
		limit, limit, stalled, code, now+30, now, c.ID, c.Owner, now)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err == nil && n != 1 {
		return errLeaseLost
	}
	return err
}
