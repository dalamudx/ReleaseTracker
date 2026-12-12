package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Verify members against the recorded generation, not container names or live discovery.
// It does not attest that these members still exist in the runtime.
func podmanSnapshotLineage(ctx context.Context, tx *sql.Tx, executor int64, snapshot fields) (string, error) {
	var target, fingerprint, raw, mode string
	var current int64
	err := tx.QueryRowContext(ctx, `SELECT target_id,target_fingerprint,generation,members,mode FROM podman_target_lineages WHERE executor_id=?`, executor).Scan(&target, &fingerprint, &current, &raw, &mode)
	if errors.Is(err, sql.ErrNoRows) {
		return "Podman managed target has no recorded lineage", nil
	}
	if err != nil {
		return "", err
	}
	binding, _ := snapshot["podman_target_lineage"].(fields)
	if binding["schema"] != json.Number("1") {
		return "snapshot lacks verified Podman target lineage", nil
	}
	if (mode != "container" && mode != "docker_compose") || (mode == "docker_compose" && snapshot["mode"] != mode) || binding["target_id"] != target || binding["target_fingerprint"] != fingerprint {
		return "snapshot belongs to a different Podman managed target", nil
	}
	n, _ := binding["generation"].(json.Number)
	gen, err := n.Int64()
	if err != nil || gen < 1 || gen > current {
		return "snapshot Podman target lineage generation is not trusted", nil
	}
	members, _ := binding["members"].([]any)
	if len(members) == 0 {
		return "Podman target has no lineage members", nil
	}
	if mode == "container" && len(members) != 1 {
		return "snapshot Podman lineage members were not recorded", nil
	}
	byID := make(map[string]fields, len(members))
	slots := map[[4]any]bool{}
	for _, rawMember := range members {
		m, ok := rawMember.(fields)
		if !ok {
			return "Podman lineage member must be an object", nil
		}
		state, ok := m["marker_state"]
		if !ok {
			state = "managed"
		}
		if state != "managed" && state != "approved_unmanaged" {
			return "Podman target member has an invalid marker state", nil
		}
		labels, _ := m["markers"].(fields)
		markers := fields{}
		for _, k := range []string{"releasetracker.io/managed-by", "releasetracker.io/target-id", "releasetracker.io/schema"} {
			v, _ := labels[k].(string)
			if v == "" {
				return "Podman target member lacks complete approved markers", nil
			}
			markers[k] = v
		}
		id, _ := m["container_id"].(string)
		if utf8.RuneCountInString(id) < 8 || strings.IndexFunc(id, unicode.IsSpace) >= 0 {
			return "Podman target member lacks a stable full container ID", nil
		}
		name, _ := m["name"].(string)
		member := fields{"container_id": id, "name": strings.TrimLeft(name, "/"), "marker_state": state, "markers": markers}
		for _, k := range []string{"project", "service", "replica"} {
			member[k] = nil
			if v, ok := m[k].(string); ok {
				member[k] = v
			}
		}
		if _, exists := byID[id]; exists {
			return "Podman target lineage contains duplicate container IDs", nil
		}
		slot := [4]any{member["project"], member["service"], member["replica"], member["name"]}
		if slots[slot] {
			return "Podman target lineage contains ambiguous member slots", nil
		}
		slots[slot] = true
		byID[id] = member
	}
	if gen != current {
		err = tx.QueryRowContext(ctx, `SELECT old_members FROM podman_target_lineage_transitions WHERE executor_id=? AND from_generation=?`, executor, gen).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			return "snapshot Podman lineage generation was not recorded", nil
		}
		if err != nil {
			return "", err
		}
	}
	var recorded []fields
	if err := json.Unmarshal([]byte(raw), &recorded); err != nil {
		return "", err
	}
	for _, r := range recorded {
		id := str(r["container_id"])
		if !reflect.DeepEqual(byID[id], r) {
			return "snapshot Podman lineage members were not recorded", nil
		}
		delete(byID, id)
	}
	if len(byID) != 0 {
		return "snapshot Podman lineage members were not recorded", nil
	}
	return "", nil
}
