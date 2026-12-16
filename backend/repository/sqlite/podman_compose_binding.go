package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend/domain/recovery"
)

// The released lineage covers every replica, including unbound services that must not change.
func bindPodmanCompose(ctx context.Context, tx *sql.Tx, executor int64, ref, snap fields, owner map[string]string, stamp float64) (fields, error) {
	project := str(ref["project"])
	if project == "" || ref["mode"] != "docker_compose" || snap["deployment_environment_type"] != "podman" || snap["mode"] != ref["mode"] || snap["project"] != project {
		return nil, errWriteBlocked
	}
	var services []string
	list, ok := ref["services"].([]any)
	if !ok && ref["services"] != nil {
		return nil, errWriteBlocked
	}
	for _, v := range list {
		if preview, ok := v.(fields); ok {
			v = preview["service"]
		}
		s := strings.TrimSpace(str(v))
		if s == "" {
			return nil, errWriteBlocked
		}
		services = append(services, s)
	}
	slices.Sort(services)
	normalized := []any{}
	for _, s := range slices.Compact(services) {
		normalized = append(normalized, s)
	}
	rows, _ := snap["snapshots"].([]any)
	members := []any{}
	seen := map[string]bool{}
	for _, raw := range rows {
		row, _ := raw.(fields)
		m, err := podmanWriteMember(row, owner)
		if err != nil {
			return nil, err
		}
		cfg := row["create_config"].(fields)
		labels, _ := cfg["labels"].(fields)
		p := str(labels["com.docker.compose.project"])
		if p == "" {
			p = str(labels["io.podman.compose.project"])
		}
		s := str(row["compose_service"])
		if s == "" || row["compose_project"] != project || p != project || labels["com.docker.compose.service"] != s {
			return nil, errWriteBlocked
		}
		r := recovery.PodmanReplicaSlot(labels, str(m["name"]))
		id, name := str(m["container_id"]), str(m["name"])
		if seen["id:"+id] || seen["name:"+name] {
			return nil, errWriteBlocked
		}
		seen["id:"+id], seen["name:"+name] = true, true
		m["project"], m["service"], m["replica"] = project, s, r
		members = append(members, m)
	}
	slices.SortFunc(members, func(a, b any) int {
		for _, key := range []string{"service", "replica", "name", "container_id"} {
			if d := strings.Compare(str(a.(fields)[key]), str(b.(fields)[key])); d != 0 {
				return d
			}
		}
		return 0
	})
	return bindPodmanMembers(ctx, tx, executor, fields{"mode": "docker_compose", "project": project, "services": normalized}, owner, members, stamp)
}

// Advance only the slots with verified receipts; keep unselected members at their original IDs and marker states.
func advancePodmanCompose(ctx context.Context, tx *sql.Tx, executor, run int64, point fields, stamp float64) error {
	b, _ := point["lineage"].(fields)
	if e := checkPodmanBindingMode(ctx, tx, executor, "docker_compose", b); e != nil {
		return e
	}
	rows, _ := point["members"].([]any)
	old, _ := b["members"].([]any)
	if len(rows) == 0 || len(old) == 0 {
		return errWriteBlocked
	}
	replacements := map[string]fields{}
	used := map[string]bool{}
	for _, v := range rows {
		r, _ := v.(fields)
		prev, id := str(r["previous_id"]), str(r["candidate_id"])
		if !configDigest.MatchString(prev) || !configDigest.MatchString(id) || replacements[prev] != nil || used[id] {
			return errWriteBlocked
		}
		replacements[prev] = r
		used[id] = true
	}
	next := make([]fields, 0, len(old))
	for _, v := range old {
		member, _ := v.(fields)
		id := str(member["container_id"])
		if used[id] {
			return errWriteBlocked
		}
		if r := replacements[id]; r != nil {
			if member["name"] != r["name"] || member["service"] != r["service"] || member["project"] != point["project"] {
				return errWriteBlocked
			}
			member = maps.Clone(member)
			member["container_id"], member["marker_state"] = r["candidate_id"], "managed"
			delete(replacements, id)
		}
		next = append(next, member)
	}
	if len(replacements) > 0 {
		return errWriteBlocked
	}
	return savePodmanComposeGeneration(ctx, tx, executor, run, b, next, stamp)
}
func savePodmanComposeGeneration(ctx context.Context, tx *sql.Tx, executor, run int64, b fields, next []fields, stamp float64) error {
	raw, e := json.Marshal(next)
	if e != nil {
		return e
	}
	r, e := tx.ExecContext(ctx, `INSERT INTO podman_target_lineage_transitions(executor_id,executor_run_id,from_generation,to_generation,old_members,new_members,created_at) SELECT executor_id,?,generation,generation+1,members,?,? FROM podman_target_lineages WHERE executor_id=? AND generation=? AND mode='docker_compose'`, run, string(raw), stamp, executor, b["generation"])
	if e != nil {
		return e
	}
	if n, e := r.RowsAffected(); e != nil || n != 1 {
		return errWriteBlocked
	}
	r, e = tx.ExecContext(ctx, `UPDATE podman_target_lineages SET members=?,generation=generation+1,updated_at=? WHERE executor_id=? AND generation=?`, string(raw), stamp, executor, b["generation"])
	if e != nil {
		return e
	}
	if n, e := r.RowsAffected(); e != nil || n != 1 {
		return errWriteBlocked
	}
	return nil
}
