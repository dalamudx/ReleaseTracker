package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
	"strings"
)

func helmDigest(value any) string {
	d := "sha256:" + strings.TrimPrefix(strings.ToLower(str(value)), "sha256:")
	if !imageSHA256.MatchString(d) {
		return ""
	}
	return d
}
func helmReceipt(target fields) deployplan.HelmArtifact {
	release, _ := target["release"].(fields)
	var rev int
	switch n := release["version"].(type) {
	case int:
		rev = n
	case json.Number:
		i, _ := n.Int64()
		rev = int(i)
	}
	return deployplan.HelmArtifact{RecordUID: str(target["revision_uid"]), Version: str(target["chart_version"]), Digest: helmDigest(target["chart_digest"]), Revision: rev}
}

// A digest absent from the index must be bound to the verified archive before mutation.
func helmSubmittedDigest(payload, baseline fields) (string, error) {
	targets, _ := payload["targets"].([]any)
	if len(targets) != 1 {
		return "", errWriteBlocked
	}
	target, _ := targets[0].(fields)
	expected := helmDigest(target["chart_digest"])
	if raw := target["chart_digest"]; raw != nil && raw != "" && expected == "" {
		return "", errStaleDesired
	}
	submitted, present := baseline["submitted_chart_digest"]
	if expected == "" {
		expected = helmDigest(submitted)
	}
	if expected == "" || present && helmDigest(submitted) != expected {
		return "", errWriteBlocked
	}
	return expected, nil
}

func validateHelmReceipt(payload, baseline, target fields) error {
	v := helmReceipt(target)
	prev := helmReceipt(baseline)
	if target["kind"] != "helm_release" || baseline["kind"] != "helm_release" || v.RecordUID == "" || v.Digest == "" || v.Version == "" || prev.Revision < 1 || v.Revision != prev.Revision+1 {
		return errWriteBlocked
	}
	targets, _ := payload["targets"].([]any)
	if len(targets) != 1 {
		return errWriteBlocked
	}
	t, _ := targets[0].(fields)
	digest, e := helmSubmittedDigest(payload, baseline)
	if e != nil {
		return e
	}
	if str(t["chart_version"]) != v.Version || digest != v.Digest {
		return errStaleDesired
	}
	return nil
}

// InstalledHelmArtifact reads the newest submission receipt for this binding. It deliberately does not fill a 1.1.19 receipt with the UID of whatever happens to be live now.
func (q *Queue) InstalledHelmArtifact(ctx context.Context, executor int64) (deployplan.HelmArtifact, error) {
	return installedHelmArtifact(ctx, q.db.QueryRowContext, executor)
}
func installedHelmArtifact(ctx context.Context, query rowQuery, executor int64) (deployplan.HelmArtifact, error) {
	var out deployplan.HelmArtifact
	var raw string
	e := query(ctx, `SELECT coalesce((SELECT json_extract(o.verification,'$.target') FROM deployment_observations o JOIN tasks t ON t.id=o.task_id WHERE o.executor_id=e.id AND t.kind='deploy' AND json_extract(t.result,'$.mutation_complete')=1 AND json_extract(o.executor_config,'$.deployment_environment_id')=e.deployment_environment_id AND json_extract(o.executor_config,'$.target_ref.mode')='helm_release' AND json_extract(o.executor_config,'$.target_ref.namespace')=json_extract(e.target_ref,'$.namespace') AND json_extract(o.executor_config,'$.target_ref.release_name')=json_extract(e.target_ref,'$.release_name') ORDER BY o.task_id DESC LIMIT 1),json_object('chart_version',json_extract(e.target_ref,'$.chart_version'),'chart_digest',json_extract(e.target_ref,'$.chart_digest'),'release',json_object('version',json_extract(e.target_ref,'$.chart_revision')))) FROM executors e WHERE e.id=? AND json_extract(e.target_ref,'$.mode')='helm_release'`, executor).Scan(&raw)
	if errors.Is(e, sql.ErrNoRows) {
		return out, errSnapshotUnsupported
	}
	if e != nil {
		return out, e
	}
	v, e := materialJSON(&raw)
	if e != nil {
		return out, e
	}
	return helmReceipt(v), nil
}
