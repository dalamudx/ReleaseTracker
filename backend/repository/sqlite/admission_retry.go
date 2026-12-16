package sqlite

import (
	"context"
	"database/sql"
	"errors"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/helmrelease"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/runtimeprobe"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/sshruntime"
)

const evidencePatience = 120

// Only admit known public codes. Wrapped errors may contain private adapter inputs.
func admissionReason(err error) (code string, permanent bool) {
	if code, permanent := sshruntime.AdmissionReason(err); code != "" {
		return code, permanent
	}
	if code := helmrelease.AdmissionReason(err); code != "" {
		return code, false
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "inspection_timeout", false
	case errors.Is(err, deployenv.ErrCredentialType), errors.Is(err, deployenv.ErrMissingCredential):
		return "deployment_credential_invalid", true
	case errors.Is(err, deployenv.ErrMaterial), errors.Is(err, deployenv.ErrDisabled), errors.Is(err, runtimeprobe.ErrUnsupportedKubeAuth):
		return "deployment_environment_invalid", true
	}
	for _, reason := range []error{deployplan.ErrKubeNeverPull, deployplan.ErrKubeImageRepository, errSSHOwner,
		runtimeprobe.ErrAuth, runtimeprobe.ErrNamespace} {
		if errors.Is(err, reason) {
			return reason.Error(), true
		}
	}
	for _, reason := range []error{deployplan.ErrKubeManifest, runtimeprobe.ErrArtifactEvidence, runtimeprobe.ErrRequest,
		runtimeprobe.ErrWorkload, runtimeprobe.ErrMissing, runtimeprobe.ErrResponse, runtimeprobe.ErrStack, deployplan.ErrEvidence} {
		if errors.Is(err, reason) {
			return reason.Error(), false
		}
	}
	return "admission_evidence_unavailable", false
}

// AdmissionReadFailed never retries a mutation or charges a read-only inspection to the deployment budget.
func (q *Queue) AdmissionReadFailed(ctx context.Context, c Claim, cause error) error {
	if errors.Is(cause, errPayloadChanged) || errors.Is(cause, errStaleDesired) || errors.Is(cause, errSnapshotUnsupported) || errors.Is(cause, errNoManualTarget) || errors.Is(cause, sql.ErrNoRows) {
		return q.FailClaimedTask(ctx, c, "admission_failed")
	}
	reason, permanent := admissionReason(cause)
	limit, code, stalled := evidencePatience, "admission_evidence_unavailable", "admission_evidence_stalled"
	if permanent {
		limit, stalled = 1, reason
	} else if reason == deployplan.ErrKubeManifest.Error() || reason == runtimeprobe.ErrArtifactEvidence.Error() {
		code, stalled = reason, reason
	}
	now := epoch(q.now())
	r, err := q.db.ExecContext(ctx, `UPDATE tasks SET
		state=CASE WHEN coalesce(json_extract(result,'$.admission_evidence_failures'),0)+1>=? THEN 'needs_attention' ELSE 'queued' END,
		error_code=CASE WHEN coalesce(json_extract(result,'$.admission_evidence_failures'),0)+1>=? THEN ? ELSE ? END,
		result=json_set(coalesce(result,'{}'),'$.admission_evidence_failures',coalesce(json_extract(result,'$.admission_evidence_failures'),0)+1,'$.admission_reason',?),
		due_at=?,updated_at=?,owner=NULL,lease_until=NULL
		WHERE `+owned+` AND kind='deploy' AND attempts=0 AND approval_pending=0 AND coalesce(json_extract(result,'$.mutation_started'),0)=0`,
		limit, limit, stalled, code, reason, now+30, now, c.ID, c.Owner, now)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err == nil && n != 1 {
		return errLeaseLost
	}
	return err
}
