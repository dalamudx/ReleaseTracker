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
	id, name := str(snap["container_id"]), str(snap["container_name"])
	if executor < 1 || snap["runtime_type"] != "podman" || snap["pod_id"] != nil && snap["pod_id"] != "" || !configDigest.MatchString(id) || name == "" || name != strings.TrimLeft(strings.TrimSpace(name), "/") || snap["snapshots"] != nil {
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
	member := fields{"container_id": id, "name": name, "project": nil, "service": nil, "replica": nil, "markers": markers, "marker_state": state}
	members := []any{member}
	stable, err := legacyjson.Compact(fields{"mode": "container", "container_name": name})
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
		_, err = tx.ExecContext(ctx, `INSERT INTO podman_target_lineages(executor_id,target_id,mode,target_fingerprint,generation,members,created_at,updated_at) VALUES(?,?,'container',?,1,?,?,?)`, executor, target, fp, string(data), stamp, stamp)
		if err != nil {
			return nil, err
		}
		gen = 1
	case err != nil:
		return nil, err
	default:
		var recorded []any
		if existing != target || mode != "container" || fingerprint != fp || gen < 1 || json.Unmarshal([]byte(raw), &recorded) != nil || !sameBindingJSON(recorded, members) {
			return nil, errPayloadChanged
		}
	}
	return fields{"schema": json.Number("1"), "target_id": target, "generation": json.Number(strconv.FormatInt(gen, 10)), "target_fingerprint": fp, "members": members}, nil
}

func checkPodmanWriteBinding(ctx context.Context, tx *sql.Tx, executor int64, binding fields) error {
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT members FROM podman_target_lineages WHERE executor_id=? AND mode='container' AND target_id=? AND target_fingerprint=? AND generation=?`, executor, binding["target_id"], binding["target_fingerprint"], binding["generation"]).Scan(&raw)
	if err != nil {
		return err
	}
	var members []any
	if json.Unmarshal([]byte(raw), &members) != nil || !sameBindingJSON(members, binding["members"]) {
		return errPayloadChanged
	}
	return nil
}
