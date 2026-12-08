package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"maps"
	"reflect"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
)

// SubmitDockerContainer takes a single write lease. Capture the exact saved ref too: named
// executors omit their container ID from configuration identity but it still fences a rebind.
func (q *Queue) SubmitDockerContainer(ctx context.Context, c Claim, run int64, apply deployplan.StackReplicaApply) (DeploymentWrite, error) {
	if apply == nil {
		return DeploymentWrite{}, errWriteBlocked
	}
	return q.submitNativeContainer(ctx, c, run, "docker", func(ctx context.Context, m runtimeconn.Material, ref fields, key []byte, b deployplan.BoundServices, owner map[string]string, point deployplan.ContainerCheckpoint, record func(context.Context, string) error) error {
		return apply(ctx, m, ref, key, b, owner, func(ctx context.Context, ev deployplan.Evidence, s, base fields) error {
			_, err := point(ctx, ev, s, base)
			return err
		}, record)
	})
}

func (q *Queue) SubmitPodmanContainer(ctx context.Context, c Claim, run int64, apply deployplan.ContainerApply) (DeploymentWrite, error) {
	return q.submitNativeContainer(ctx, c, run, "podman", apply)
}

func (q *Queue) submitNativeContainer(ctx context.Context, c Claim, run int64, kind string, apply deployplan.ContainerApply) (w DeploymentWrite, err error) {
	if c.Kind != "deploy" || run <= 0 || apply == nil {
		return w, errWriteBlocked
	}
	var executor int64
	var before serviceTaskInputs
	var ref fields
	var owner map[string]string
	load := func(ctx context.Context, tx *sql.Tx) (serviceTaskInputs, fields, map[string]string, error) {
		s, e := q.serviceTaskInputs(ctx, tx, executor, c.ID, kind, "container")
		if e != nil {
			return s, nil, nil, e
		}
		var raw string
		if e = tx.QueryRowContext(ctx, `SELECT target_ref FROM executors WHERE id=?`, executor).Scan(&raw); e != nil {
			return s, nil, nil, e
		}
		r, e := materialJSON(&raw)
		if e != nil {
			return s, nil, nil, e
		}
		o, e := stackOwner(ctx, tx, c.ID)
		return s, r, o, e
	}
	err = q.transaction(ctx, func(tx *sql.Tx) error {
		if e := tx.QueryRowContext(ctx, `SELECT json_extract(payload,'$.executor_id') FROM tasks WHERE `+owned+` AND kind='deploy' AND json_extract(result,'$.run_id')=? AND json_type(result,'$.mutation_started')='false'`, c.ID, c.Owner, epoch(q.now()), run).Scan(&executor); e != nil {
			return errWriteBlocked
		}
		var e error
		before, ref, owner, e = load(ctx, tx)
		return e
	})
	if err != nil {
		return
	}
	check := func(ctx context.Context, tx *sql.Tx) error {
		s, r, o, e := load(ctx, tx)
		if e != nil {
			return e
		}
		if !reflect.DeepEqual(before, s) || !reflect.DeepEqual(ref, r) || !reflect.DeepEqual(owner, o) {
			return errPayloadChanged
		}
		return nil
	}
	var snapshot int64
	var lineage, member fields
	path := "$." + kind + "_submission"
	var previous, candidate string
	active := func(ctx context.Context, tx *sql.Tx) error {
		if e := check(ctx, tx); e != nil {
			return e
		}
		if kind == "podman" {
			if err := checkPodmanWriteBinding(ctx, tx, executor, lineage); err != nil {
				return err
			}
		}
		var n int
		return tx.QueryRowContext(ctx, `SELECT 1 FROM tasks WHERE `+owned+` AND kind='deploy' AND json_extract(result,'$.run_id')=? AND json_extract(result,'$.snapshot_id')=? AND json_type(result,'$.mutation_started')='true' AND coalesce(json_extract(payload,?),'')=? AND NOT EXISTS(SELECT 1 FROM settings WHERE key='restore.review_required')`, c.ID, c.Owner, epoch(q.now()), run, snapshot, path+".candidate_id", candidate).Scan(&n)
	}
	point := func(ctx context.Context, ev deployplan.Evidence, snap, base fields) error {
		if w.task != 0 {
			return q.transaction(ctx, func(tx *sql.Tx) error { return active(ctx, tx) })
		}
		image := str(snap["image"])
		previous = str(snap["container_id"])
		b, ok := before.Bindings[""]
		saved, _ := snap["create_config"].(fields)
		proof, _ := snap["recovery_evidence"].(fields)
		engine, _ := snap["engine_identity"].(fields)
		name := str(ref["container_name"])
		id := str(ref["container_id"])
		if !ok || len(before.Bindings) != 1 || ev.Recovery != "container_config" || snap["runtime_type"] != kind || !configDigest.MatchString(previous) || image == "" || saved["image"] != image || ev.Configuration["current_image"] != image || name != "" && snap["container_name"] != name || id != "" && !strings.HasPrefix(previous, id) || kind == "docker" && (str(engine["daemon_id"]) == "" || engine["kind"] != "docker") || base["kind"] != "container" {
			return errWriteBlocked
		}
		iid := str(proof["image_id"])
		if !strings.HasPrefix(iid, "sha256:") || !configDigest.MatchString(strings.TrimPrefix(iid, "sha256:")) {
			return errWriteBlocked
		}
		target, e := deployplan.ServiceImage(image, b.SourceImage, b.Registry, b.Tag, b.Digest, b.Selection, b.Reference)
		if e != nil {
			return e
		}
		pin, e := deployplan.ServiceImage(image, b.SourceImage, b.Registry, b.Tag, b.Digest, b.Selection, "digest")
		if e != nil {
			return e
		}
		sub, e := json.Marshal(fields{"engine_id": engine["daemon_id"], "name": snap["container_name"], "original_ref": ref, "previous_id": previous, "previous_image_id": iid, "target": target, "approved_image": pin, "owner": owner})
		if e != nil {
			return e
		}
		raw, e := json.Marshal(base)
		if e != nil {
			return e
		}
		w, e = q.checkpointRuntimeWrite(ctx, c, run, ev, raw, nil, nil, nil, func(tx *sql.Tx, exec int64) error {
			if exec != executor {
				return errWriteBlocked
			}
			if e := check(ctx, tx); e != nil {
				return e
			}
			var e error
			savedSnap := snap
			if kind == "podman" {
				lineage, e = bindPodmanWrite(ctx, tx, executor, snap, owner, epoch(q.now()))
				if e != nil {
					return e
				}
				member = lineage["members"].([]any)[0].(fields)
				savedSnap = maps.Clone(snap)
				savedSnap["podman_target_lineage"] = lineage
			}
			snapshot, e = q.insertEncryptedSnapshot(ctx, tx, executor, run, "pre_update", q.now().Local().Format("2006-01-02T15:04:05.999999"), image, savedSnap)
			if e != nil {
				return e
			}
			r, e := tx.ExecContext(ctx, `UPDATE tasks SET payload=json_set(payload,?,json(?)),result=json_set(result,'$.snapshot_id',?) WHERE `+owned+` AND json_type(payload,?) IS NULL`, path, string(sub), snapshot, c.ID, c.Owner, epoch(q.now()), path)
			if e != nil {
				return e
			}
			n, e := r.RowsAffected()
			if e == nil && n != 1 {
				return errWriteBlocked
			}
			return e
		})
		return e
	}
	err = apply(ctx, before.Material, ref, []byte(q.jwtSecret), before.Bindings, owner, func(ctx context.Context, ev deployplan.Evidence, s, b fields) (fields, error) {
		if err := point(ctx, ev, s, b); err != nil {
			return nil, err
		}
		return member, nil
	}, func(ctx context.Context, cid string) error {
		if w.task == 0 || !configDigest.MatchString(cid) || cid == previous || candidate != "" {
			return errWriteBlocked
		}
		e := q.transaction(ctx, func(tx *sql.Tx) error {
			if e := active(ctx, tx); e != nil {
				return e
			}
			_, e := tx.ExecContext(ctx, `UPDATE tasks SET payload=json_set(payload,?,?) WHERE id=?`, path+".candidate_id", cid, c.ID)
			return e
		})
		if e == nil {
			candidate = cid
		}
		return e
	})
	if err == nil && (w.task == 0 || candidate == "") {
		err = errWriteBlocked
	}
	if err == nil {
		w.dockerCandidate = candidate
		w.podmanLineage = lineage
		w.dockerMaterial, err = before.Material.Fingerprint()
	}
	return
}
