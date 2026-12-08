package sqlite

import (
	"context"
	"database/sql"
	"slices"
	"strings"
)

// The released lineage covers every replica, including unbound services that must not change.
func bindPodmanCompose(ctx context.Context, tx *sql.Tx, executor int64, ref, snap fields, owner map[string]string, stamp float64) (fields, error) {
	project := str(ref["project"])
	if project == "" || ref["mode"] != "docker_compose" || snap["runtime_type"] != "podman" || snap["mode"] != ref["mode"] || snap["project"] != project {
		return nil, errWriteBlocked
	}
	var services []string
	list, ok := ref["services"].([]any)
	if !ok && ref["services"] != nil {
		return nil, errWriteBlocked
	}
	for _, v := range list {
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
		r := str(labels["com.docker.compose.container-number"])
		if r == "" {
			r = str(labels["io.podman.compose.container-number"])
		}
		if r == "" {
			r = str(m["name"])
		}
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
