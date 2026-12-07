package sqlite

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
)

// SubmitDockerCompose checkpoints the entire baseline, but records write receipts only for selected members.
func (q *Queue) SubmitDockerCompose(ctx context.Context, c Claim, run int64, apply deployplan.ComposeReplicaApply) (w DeploymentWrite, err error) {
	if c.Kind != "deploy" || run <= 0 || apply == nil {
		return w, errWriteBlocked
	}
	var executor, sid int64
	var before serviceTaskInputs
	var owner map[string]string
	load := func(ctx context.Context, tx *sql.Tx) (serviceTaskInputs, map[string]string, error) {
		v, e := q.serviceTaskInputs(ctx, tx, executor, c.ID, "docker", "docker_compose")
		if e != nil {
			return v, nil, e
		}
		o, e := stackOwner(ctx, tx, c.ID)
		return v, o, e
	}
	err = q.transaction(ctx, func(tx *sql.Tx) error {
		if e := tx.QueryRowContext(ctx, `SELECT json_extract(payload,'$.executor_id') FROM tasks WHERE `+owned+` AND kind='deploy' AND json_extract(result,'$.run_id')=? AND json_type(result,'$.mutation_started')='false'`, c.ID, c.Owner, epoch(q.now()), run).Scan(&executor); e != nil {
			return errWriteBlocked
		}
		var e error
		before, owner, e = load(ctx, tx)
		return e
	})
	if err != nil {
		return
	}
	check := func(ctx context.Context, tx *sql.Tx) error {
		now, o, e := load(ctx, tx)
		if e != nil {
			return e
		}
		if !reflect.DeepEqual(now, before) || !reflect.DeepEqual(o, owner) {
			return errPayloadChanged
		}
		return nil
	}
	ref := before.Executor.Executor["target_ref"].(fields)
	var members []fields
	var previous, candidates map[string]bool
	count := 0
	var saved string
	active := func(ctx context.Context, tx *sql.Tx) error {
		if e := check(ctx, tx); e != nil {
			return e
		}
		var n int
		return tx.QueryRowContext(ctx, `SELECT 1 FROM tasks WHERE `+owned+` AND json_type(result,'$.mutation_started')='true' AND json_extract(result,'$.run_id')=? AND json_extract(result,'$.snapshot_id')=? AND json_extract(payload,'$.docker_compose_submission')=? AND NOT EXISTS(SELECT 1 FROM settings WHERE key='restore.review_required')`, c.ID, c.Owner, epoch(q.now()), run, sid, saved).Scan(&n)
	}
	var sub fields
	point := func(ctx context.Context, ev deployplan.Evidence, snap, base fields) error {
		if w.task != 0 {
			return q.transaction(ctx, func(tx *sql.Tx) error { return active(ctx, tx) })
		}
		writes, e := deployplan.DockerComposeWrites(before.Bindings, ev)
		if e != nil {
			return e
		}
		rows, _ := snap["snapshots"].([]any)
		engine, _ := snap["engine_identity"].(fields)
		if len(writes) == 0 || len(rows) == 0 || engine["kind"] != "docker" || str(engine["daemon_id"]) == "" || snap["runtime_type"] != "docker" || snap["mode"] != "docker_compose" || snap["project"] != ref["project"] || base["kind"] != "docker_compose" {
			return errWriteBlocked
		}
		peers := fields{}
		previous = map[string]bool{}
		candidates = map[string]bool{}
		images := map[string]string{}
		members = nil
		for _, raw := range rows {
			row, _ := raw.(fields)
			id := str(row["container_id"])
			service := str(row["compose_service"])
			image := str(row["image"])
			if !configDigest.MatchString(id) || previous[id] || row["compose_project"] != ref["project"] || service == "" || image == "" {
				return errWriteBlocked
			}
			previous[id] = true
			b, selected := writes[service]
			if !selected {
				peers[id] = row
				continue
			}
			pin, e := deployplan.ServiceImage(image, b.SourceImage, b.Registry, b.Tag, b.Digest, b.Selection, "digest")
			if e != nil {
				return e
			}
			images[service] = image
			target, e := deployplan.ServiceImage(image, b.SourceImage, b.Registry, b.Tag, b.Digest, b.Selection, b.Reference)
			if e != nil {
				return e
			}
			cfg, _ := row["create_config"].(fields)
			labels, _ := cfg["labels"].(fields)
			members = append(members, fields{"service": service, "previous_id": id, "name": row["container_name"], "approved_image": pin, "target": target, "replica": labels["com.docker.compose.container-number"]})
		}
		if len(images) != len(writes) {
			return errWriteBlocked
		}
		parts := []string{}
		for s, i := range images {
			parts = append(parts, s+"="+i)
		}
		slices.Sort(parts)
		peerHash, e := deployplan.ProtectedState([]byte(q.jwtSecret), peers)
		if e != nil {
			return e
		}
		sub = fields{"project": ref["project"], "peer_hash": peerHash, "engine_id": engine["daemon_id"], "owner": owner, "members": members}
		fingerprint, e := before.Material.Fingerprint()
		if e != nil {
			return e
		}
		sub["connection_fingerprint"] = hex.EncodeToString(fingerprint[:])
		blob, e := json.Marshal(sub)
		if e != nil {
			return e
		}
		saved = string(blob)
		baseline, e := json.Marshal(base)
		if e != nil {
			return e
		}
		w, e = q.checkpointRuntimeWrite(ctx, c, run, ev, baseline, nil, nil, nil, func(tx *sql.Tx, ex int64) error {
			if ex != executor {
				return errWriteBlocked
			}
			if e := check(ctx, tx); e != nil {
				return e
			}
			var e error
			// Approval samples omit the display fields required by released recovery readers.
			payload := maps.Clone(snap)
			payload["image"] = strings.Join(parts, "; ")
			services, _ := ref["services"].([]any)
			payload["services"] = append([]any{}, services...)
			sid, e = q.insertEncryptedSnapshot(ctx, tx, ex, run, "pre_update", q.now().Local().Format("2006-01-02T15:04:05.999999"), payload["image"], payload)
			if e != nil {
				return e
			}
			r, e := tx.ExecContext(ctx, `UPDATE tasks SET payload=json_set(payload,'$.docker_compose_submission',json(?)),result=json_set(result,'$.snapshot_id',?) WHERE `+owned+` AND json_type(payload,'$.docker_compose_submission') IS NULL`, saved, sid, c.ID, c.Owner, epoch(q.now()))
			if e != nil {
				return e
			}
			n, e := r.RowsAffected()
			if n != 1 {
				return errWriteBlocked
			}
			return e
		})
		return e
	}
	err = apply(ctx, before.Material, ref, []byte(q.jwtSecret), before.Bindings, owner, point, func(ctx context.Context, old, cid string) error {
		if w.task == 0 || count >= len(members) || members[count]["previous_id"] != old || !configDigest.MatchString(cid) || previous[cid] || candidates[cid] {
			return errWriteBlocked
		}
		members[count]["candidate_id"] = cid
		next, e := json.Marshal(sub)
		if e != nil {
			return e
		}
		e = q.transaction(ctx, func(tx *sql.Tx) error {
			if e := active(ctx, tx); e != nil {
				return e
			}
			_, e := tx.ExecContext(ctx, `UPDATE tasks SET payload=json_set(payload,'$.docker_compose_submission',json(?)) WHERE id=?`, string(next), c.ID)
			return e
		})
		if e == nil {
			saved = string(next)
			count++
			candidates[cid] = true
		}
		return e
	})
	if err == nil && (w.task == 0 || count != len(members)) {
		err = errWriteBlocked
	}
	if err == nil {
		w.composeSubmitted = true
	}
	return
}
