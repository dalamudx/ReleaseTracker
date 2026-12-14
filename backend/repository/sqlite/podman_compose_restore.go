package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"slices"
)

func (v recoveryInputs) currentPodmanBinding() fields {
	b := maps.Clone(v.snapshot["podman_target_lineage"].(fields))
	b["generation"] = v.podmanGeneration
	rows := make([]any, 0, len(v.podmanMembers))
	for _, m := range v.podmanMembers {
		rows = append(rows, m)
	}
	b["members"] = rows
	return b
}

func (q *Queue) finishEngineComposeRestore(ctx context.Context, tx *sql.Tx, task, executor, run int64, v recoveryInputs, verifiedIDs []string, stamp float64) error {
	var raw string
	if err := tx.QueryRowContext(ctx, `SELECT coalesce(json_extract(result,'$.replica_candidate_ids'),json_array(json_extract(result,'$.replica_candidate_id'))) FROM tasks WHERE id=?`, task).Scan(&raw); err != nil {
		return err
	}
	var ids []string
	rows, _ := v.composePoint["members"].([]any)
	if json.Unmarshal([]byte(raw), &ids) != nil || len(ids) == 0 || len(ids) != len(rows) || !slices.Equal(ids, verifiedIDs) {
		return errPayloadChanged
	}
	if err := saveComposeRestoreReceipt(ctx, tx, task, v, ids); err != nil || v.material.Kind != "podman" {
		return err
	}
	b := v.currentPodmanBinding()
	if err := checkPodmanBindingMode(ctx, tx, executor, "docker_compose", b); err != nil {
		return err
	}
	hist := map[string]fields{}
	for _, v := range v.snapshot["podman_target_lineage"].(fields)["members"].([]any) {
		m := v.(fields)
		hist[str(m["container_id"])] = m
	}
	next := make([]fields, len(v.podmanMembers))
	copy(next, v.podmanMembers)
	seen := map[string]bool{}
	for _, m := range next {
		seen[str(m["container_id"])] = true
	}
	for i, r := range rows {
		row := r.(fields)
		old := hist[str(row["previous_id"])]
		if old == nil || !configDigest.MatchString(ids[i]) || seen[ids[i]] || old["name"] != row["name"] || old["service"] != row["service"] {
			return errWriteBlocked
		}
		seen[ids[i]] = true
		found := false
		for j, m := range next {
			if m["container_id"] == row["candidate_id"] && m["name"] == old["name"] && m["replica"] == old["replica"] {
				next[j] = maps.Clone(old)
				next[j]["container_id"] = ids[i]
				found = true
				break
			}
		}
		if !found {
			return errWriteBlocked
		}
	}
	return savePodmanComposeGeneration(ctx, tx, executor, run, b, next, stamp)
}
