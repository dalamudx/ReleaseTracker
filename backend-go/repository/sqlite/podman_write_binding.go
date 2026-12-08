package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/legacyjson"
)

// Called inside the admitted write transaction: a rejected capture must not establish ownership.
func bindPodmanWrite(ctx context.Context, tx *sql.Tx, executor int64, snap fields, owner map[string]string, stamp float64) (fields, error) {
	if snap["pod_id"] != nil && snap["pod_id"] != "" || snap["snapshots"] != nil {
		return nil, errWriteBlocked
	}
	m, err := podmanWriteMember(snap, owner)
	if err != nil {
		return nil, err
	}
	return bindPodmanMembers(ctx, tx, executor, fields{"mode": "container", "container_name": m["name"]}, owner, []any{m}, stamp)
}

func podmanWriteMember(snap fields, owner map[string]string) (fields, error) {
	id, name := str(snap["container_id"]), str(snap["container_name"])
	if snap["runtime_type"] != "podman" || !configDigest.MatchString(id) || name == "" || name != strings.TrimLeft(strings.TrimSpace(name), "/") {
		return nil, errWriteBlocked
	}
	cfg, ok := snap["create_config"].(fields)
	if !ok || cfg["name"] != name {
		return nil, errWriteBlocked
	}
	labels, ok := cfg["labels"].(fields)
	if !ok && cfg["labels"] != nil {
		return nil, errWriteBlocked
	}
	target := owner["releasetracker.io/target-id"]
	if target == "" || owner["releasetracker.io/schema"] != "1" || owner["releasetracker.io/deployment-id"] == "" {
		return nil, errWriteBlocked
	}
	markers := fields{}
	seen := 0
	for _, k := range []string{"releasetracker.io/managed-by", "releasetracker.io/target-id", "releasetracker.io/schema"} {
		v := owner[k]
		if v == "" {
			return nil, errWriteBlocked
		}
		markers[k] = v
		if got := labels[k]; got != nil && got != "" {
			if got != v {
				return nil, errWriteBlocked
			}
			seen++
		}
	}
	state := "approved_unmanaged"
	if seen == 3 {
		state = "managed"
	} else if seen != 0 {
		return nil, errWriteBlocked
	}
	return fields{"container_id": id, "name": name, "project": nil, "service": nil, "replica": nil, "markers": markers, "marker_state": state}, nil
}

func bindPodmanMembers(ctx context.Context, tx *sql.Tx, executor int64, ref fields, owner map[string]string, members []any, stamp float64) (fields, error) {
	target := owner["releasetracker.io/target-id"]
	if executor < 1 || target == "" || len(members) == 0 {
		return nil, errWriteBlocked
	}
	stable, err := legacyjson.Compact(ref)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(stable))
	fp := hex.EncodeToString(sum[:])
	var gen int64
	var existing, mode, fingerprint, raw string
	err = tx.QueryRowContext(ctx, `SELECT target_id,mode,target_fingerprint,generation,members FROM podman_target_lineages WHERE executor_id=?`, executor).Scan(&existing, &mode, &fingerprint, &gen, &raw)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		data, err := json.Marshal(members)
		if err != nil {
			return nil, err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO podman_target_lineages(executor_id,target_id,mode,target_fingerprint,generation,members,created_at,updated_at) VALUES(?,?,?,?,1,?,?,?)`, executor, target, ref["mode"], fp, string(data), stamp, stamp)
		if err != nil {
			return nil, err
		}
		gen = 1
	case err != nil:
		return nil, err
	default:
		var recorded []any
		if existing != target || mode != ref["mode"] || fingerprint != fp || gen < 1 || json.Unmarshal([]byte(raw), &recorded) != nil || !sameBindingJSON(recorded, members) {
			return nil, errPayloadChanged
		}
	}
	return fields{"schema": json.Number("1"), "target_id": target, "generation": json.Number(strconv.FormatInt(gen, 10)), "target_fingerprint": fp, "members": members}, nil
}

func podmanTransitionCurrent(ctx context.Context, tx *sql.Tx, executor, run, id any) (bool, error) {
	var ok bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM podman_target_lineages l JOIN podman_target_lineage_transitions s ON s.executor_id=l.executor_id AND s.to_generation=l.generation AND s.new_members=l.members WHERE l.executor_id=? AND l.mode='container' AND s.executor_run_id=? AND json_array_length(l.members)=1 AND json_extract(l.members,'$[0].container_id')=? AND json_extract(l.members,'$[0].marker_state')='managed')`, executor, run, id).Scan(&ok)
	return ok, err
}
func advancePodmanMember(ctx context.Context, tx *sql.Tx, executor, run, generation int64, newID, markerState string, now float64) error {
	_, e := tx.ExecContext(ctx, `INSERT INTO podman_target_lineage_transitions(executor_id,executor_run_id,from_generation,to_generation,old_members,new_members,created_at) SELECT executor_id,?,generation,generation+1,members,json_set(members,'$[0].container_id',?,'$[0].marker_state',?),? FROM podman_target_lineages WHERE executor_id=? AND generation=?`, run, newID, markerState, now, executor, generation)
	if e != nil {
		return e
	}
	r, e := tx.ExecContext(ctx, `UPDATE podman_target_lineages SET generation=generation+1,members=(SELECT new_members FROM podman_target_lineage_transitions WHERE executor_id=? AND to_generation=?),updated_at=? WHERE executor_id=? AND generation=?`, executor, generation+1, now, executor, generation)
	if e != nil {
		return e
	}
	if n, e := r.RowsAffected(); e != nil || n != 1 {
		return errWriteBlocked
	}
	return nil
}
func checkPodmanWriteBinding(ctx context.Context, tx *sql.Tx, executor int64, binding fields) error {
	return checkPodmanBindingMode(ctx, tx, executor, "container", binding)
}
func checkPodmanBindingMode(ctx context.Context, tx *sql.Tx, executor int64, mode string, binding fields) error {
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT members FROM podman_target_lineages WHERE executor_id=? AND mode=? AND target_id=? AND target_fingerprint=? AND generation=?`, executor, mode, binding["target_id"], binding["target_fingerprint"], binding["generation"]).Scan(&raw)
	if err != nil {
		return err
	}
	var members []any
	if json.Unmarshal([]byte(raw), &members) != nil || !sameBindingJSON(members, binding["members"]) {
		return errPayloadChanged
	}
	return nil
}
