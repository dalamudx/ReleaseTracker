package sqlite

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"

	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
)

// Keep the verified old -> new ID edge, not the private create spec, after the safety snapshot is pruned.
func saveComposeRestoreReceipt(ctx context.Context, tx *sql.Tx, task int64, v recoveryInputs, ids []string) error {
	images := map[string]string{}
	for _, raw := range v.snapshot["snapshots"].([]any) {
		row := raw.(fields)
		iid, err := recovery.CapturedEngineImage(row)
		if err != nil {
			return err
		}
		images[str(row["container_id"])] = iid
	}
	p := v.composePoint
	members := []fields{}
	for i, raw := range p["members"].([]any) {
		m := raw.(fields)
		image := images[str(m["previous_id"])]
		if image == "" || !configDigest.MatchString(ids[i]) {
			return errPayloadChanged
		}
		members = append(members, fields{"previous_id": m["candidate_id"], "candidate_id": ids[i], "image_id": image, "service": m["service"], "name": m["name"], "replica": m["replica"], "pod_id": m["pod_id"]})
	}
	raw, err := json.Marshal(fields{"members": members, "project": p["project"], "engine_id": p["engine_id"], "connection_fingerprint": p["connection_fingerprint"]})
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE tasks SET result=json_set(result,'$.compose_restore',json(?)) WHERE id=?`, string(raw), task)
	return err
}

// Follow verified replacements from the captured IDs. A matching name, project or image
// never enrolls a newly discovered container, and an unbound peer is never a write target.
func (q *Queue) composeRecoveryPoint(ctx context.Context, tx *sql.Tx, executor, id int64, v recoveryInputs) (fields, error) {
	var trigger string
	var origin int64
	if err := tx.QueryRowContext(ctx, `SELECT trigger,coalesce(executor_run_id,0) FROM executor_snapshots WHERE executor_id=? AND id=?`, executor, id).Scan(&trigger, &origin); err != nil {
		return nil, err
	}
	fp, err := v.material.Fingerprint()
	if err != nil {
		return nil, err
	}
	connection := hex.EncodeToString(fp[:])
	snap := v.snapshot
	engine, _ := snap["engine_identity"].(fields)
	bound := map[string]bool{}
	for _, item := range v.executor.Executor["service_bindings"].([]any) {
		bound[str(item.(fields)["service"])] = true
	}
	manual := trigger == "manual" && snap["config_identity"] == v.executor.Identity && snap["connection_fingerprint"] == connection
	current := map[string]fields{}
	var ordered []fields
	for _, raw := range snap["snapshots"].([]any) {
		row := raw.(fields)
		if !bound[str(row["compose_service"])] {
			continue
		}
		cid := str(row["container_id"])
		if !configDigest.MatchString(cid) || current[cid] != nil {
			return nil, recovery.ErrReview
		}
		labels, _ := row["create_config"].(fields)["labels"].(fields)
		m := fields{"previous_id": cid, "candidate_id": cid, "name": row["container_name"], "service": row["compose_service"], "replica": labels["com.docker.compose.container-number"], "pod_id": row["pod_id"]}
		m["image_id"], err = recovery.CapturedEngineImage(row)
		if err != nil {
			return nil, err
		}
		current[cid] = m
		ordered = append(ordered, m)
	}
	var generation int64
	if v.material.Kind == "podman" {
		n, _ := snap["podman_target_lineage"].(fields)["generation"].(json.Number)
		generation, err = n.Int64()
		if err != nil {
			return nil, err
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT t.kind,json_extract(t.payload,'$.config_identity'),json_extract(t.result,'$.run_id'),
		CASE t.kind WHEN 'deploy' THEN json_extract(t.result,'$.snapshot_id') ELSE json_extract(t.result,'$.pre_rollback_snapshot_id') END AS checkpoint,
		CASE WHEN t.kind='recover' THEN json_extract(t.result,'$.compose_restore')
			WHEN json_type(t.payload,'$.docker_compose_submission') IS NULL OR json_type(t.payload,'$.podman_compose_submission') IS NULL THEN json_extract(t.payload,?) END,
		coalesce(l.from_generation,0),coalesce(l.to_generation,0),coalesce(json_extract(t.result,'$.replica_candidate_ids'),json_array(json_extract(t.result,'$.replica_candidate_id')))
		FROM tasks t LEFT JOIN podman_target_lineage_transitions l ON l.executor_id=? AND l.executor_run_id=json_extract(t.result,'$.run_id')
		WHERE json_extract(t.payload,'$.executor_id')=? AND json_extract(t.result,'$.mutation_started')=1 AND checkpoint>=?
		AND (t.kind='deploy' OR (t.kind='recover' AND t.state='succeeded' AND json_extract(t.result,'$.recovery_outcome')='succeeded'))
		ORDER BY (SELECT max(a.id) FROM task_attempts a WHERE a.task_id=t.id),t.id`, "$."+v.material.Kind+"_compose_submission", executor, executor, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	found := manual
	for rows.Next() {
		var kind, identity, raw, candidates string
		var run, checkpoint, from, to int64
		if err := rows.Scan(&kind, &identity, &run, &checkpoint, &raw, &from, &to, &candidates); err != nil {
			return nil, err
		}
		if checkpoint == id && run == origin && (kind == "deploy" && trigger == "pre_update" || kind == "recover" && trigger == "pre_rollback") {
			found = true
		}
		p, err := materialJSON(&raw)
		if err != nil || !found || identity != v.executor.Identity || p["connection_fingerprint"] != connection || p["project"] != snap["project"] || p["engine_id"] != engine["daemon_id"] {
			return nil, recovery.ErrReview
		}
		if v.material.Kind == "podman" {
			if kind == "deploy" {
				b, _ := p["lineage"].(fields)
				historical := snap["podman_target_lineage"].(fields)
				n, _ := b["generation"].(json.Number)
				if gen, err := n.Int64(); err != nil || gen != from || b["target_id"] != historical["target_id"] || b["target_fingerprint"] != historical["target_fingerprint"] {
					return nil, recovery.ErrReview
				}
			}
			if from != generation || to != generation+1 {
				return nil, recovery.ErrReview
			}
			generation = to
		}
		members, _ := p["members"].([]any)
		var ids []string
		if len(members) == 0 || kind == "recover" && (json.Unmarshal([]byte(candidates), &ids) != nil || len(ids) != len(members)) {
			return nil, recovery.ErrReview
		}
		for i, item := range members {
			r, _ := item.(fields)
			old, cid := str(r["previous_id"]), str(r["candidate_id"])
			m := current[old]
			if m == nil || !configDigest.MatchString(cid) || current[cid] != nil || r["name"] != m["name"] || r["service"] != m["service"] || r["replica"] != m["replica"] || r["pod_id"] != m["pod_id"] {
				return nil, recovery.ErrReview
			}
			if kind == "recover" {
				if ids[i] != cid || !imageSHA256.MatchString(str(r["image_id"])) {
					return nil, recovery.ErrReview
				}
				m["image_id"] = r["image_id"]
				delete(m, "deployment")
			} else {
				r["owner"], r["engine_id"] = p["owner"], p["engine_id"]
				m["deployment"] = r
				delete(m, "image_id")
			}
			delete(current, old)
			m["candidate_id"] = cid
			current[cid] = m
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	members := []any{}
	for _, m := range ordered {
		if m["candidate_id"] != m["previous_id"] || manual {
			members = append(members, m)
		}
	}
	if !found || len(members) == 0 || generation != v.podmanGeneration {
		return nil, recovery.ErrReview
	}
	return fields{"project": snap["project"], "engine_id": engine["daemon_id"], "connection_fingerprint": connection, "members": members}, nil
}
