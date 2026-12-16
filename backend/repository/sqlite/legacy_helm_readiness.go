package sqlite

import (
	"context"
	"database/sql"
	"errors"
)

// A 1.1.19 observation identifies the workloads and revision, not the installed archive.
// Recover only the expected version for this probe. Never manufacture a Helm artifact receipt.
func legacyHelmVersion(ctx context.Context, query rowQuery, executor, run int64, cfg, v fields) (string, string, error) {
	const missing = "Helm deployment evidence incomplete"
	const changed = "Helm deployment target changed"
	var payload, verification, binding, originalConfig string
	var version sql.NullString
	var current bool
	err := query(ctx, `SELECT t.payload,o.verification,e.target_ref,o.executor_config,r.to_version,
		coalesce(e.enabled=1 AND e.deployment_environment_type='kubernetes'
		AND e.deployment_environment_id=json_extract(o.executor_config,'$.deployment_environment_id')
		AND e.tracker_source_id=json_extract(o.executor_config,'$.tracker_source_id')
		AND e.tracker_source_id=json_extract(t.payload,'$.targets[0].source_id')
		AND e.channel_name IS json_extract(t.payload,'$.targets[0].channel')
		AND r.id=(SELECT max(id) FROM executor_run_history WHERE executor_id=e.id),0)
		FROM deployment_observations o JOIN tasks t ON t.id=o.task_id
		JOIN executor_run_history r ON r.id=o.run_id AND r.executor_id=o.executor_id
		JOIN executors e ON e.id=o.executor_id
		WHERE o.executor_id=? AND o.run_id=? AND t.kind='deploy'
		AND json_extract(t.payload,'$.executor_id')=e.id AND json_extract(t.result,'$.run_id')=o.run_id
		AND json_extract(t.result,'$.mutation_complete')=1 AND json_extract(o.finalization,'$.to_version')=r.to_version`, executor, run).Scan(&payload, &verification, &binding, &originalConfig, &version, &current)
	if errors.Is(err, sql.ErrNoRows) {
		return "", missing, nil
	}
	if err != nil {
		return "", "", err
	}
	p, err := materialJSON(&payload)
	if err != nil {
		return "", "", err
	}
	original, err := materialJSON(&verification)
	if err != nil {
		return "", "", err
	}
	bound, err := materialJSON(&binding)
	if err != nil {
		return "", "", err
	}
	frozen, err := materialJSON(&originalConfig)
	if err != nil {
		return "", "", err
	}
	target, _ := original["target"].(fields)
	base, _ := original["baseline"].(fields)
	rev, prev := helmReceipt(target).Revision, helmReceipt(base).Revision
	items, _ := p["targets"].([]any)
	if len(items) != 1 || version.String == "" || target["kind"] != "helm_release" || base["kind"] != "helm_release" || prev < 1 || rev != prev+1 ||
		target["chart_version"] != nil || target["revision_uid"] != nil || target["chart_digest"] != nil || !sameBindingJSON(target, v["target"]) {
		return "", missing, nil
	}
	item, _ := items[0].(fields)
	digest := helmDigest(item["chart_digest"])
	if digest == "" || item["chart_version"] != version.String || original["to_version"] != version.String {
		return "", missing, nil
	}
	ref, _ := frozen["target_ref"].(fields)
	release, _ := target["release"].(fields)
	previous, _ := base["release"].(fields)
	workloads, _ := target["workloads"].(fields)
	refs, _ := ref["workloads"].([]any)
	if len(refs) == 0 || len(refs) != len(workloads) || ref["chart_revision"] != nil && ref["chart_revision"] != previous["version"] {
		return "", missing, nil
	}
	seen := map[string]bool{}
	for _, entry := range refs {
		w, _ := entry.(fields)
		key := str(w["kind"]) + "/" + str(w["name"])
		if seen[key] || workloads[key] == nil {
			return "", missing, nil
		}
		seen[key] = true
	}
	if !sameBindingJSON(refs, bound["workloads"]) {
		return "", changed, nil
	}
	if !current || cfg["deployment_environment_id"] != frozen["deployment_environment_id"] || !sameBindingJSON(ref, cfg["target_ref"]) ||
		bound["mode"] != "helm_release" || ref["mode"] != bound["mode"] || ref["namespace"] != bound["namespace"] || ref["release_name"] != bound["release_name"] || ref["chart_name"] != bound["chart_name"] ||
		bound["chart_version"] != version.String || helmDigest(bound["chart_digest"]) != digest || bound["chart_revision"] != release["version"] {
		return "", changed, nil
	}
	return version.String, "", nil
}
