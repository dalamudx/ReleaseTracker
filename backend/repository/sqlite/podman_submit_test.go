package sqlite

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	rt "github.com/dalamudx/ReleaseTracker/backend/internal/adapter/runtimeprobe"
	"github.com/dalamudx/ReleaseTracker/backend/internal/testfixture"
)

func TestRootlessPodmanQueueUpdate(t *testing.T) {
	dir := os.Getenv("RT_ENGINE_TARGET_DIR")
	if dir == "" {
		t.Skip("requires a dedicated rootless service")
	}
	host, digest := testfixture.RootlessRegistry(t)
	id := os.Getenv("RT_RETAINED_CONTAINER")
	if !configDigest.MatchString(id) {
		t.Fatal("bad fixture ID")
	}
	q, token, _ := runExecutorFixture(t)
	ctx := t.Context()
	execQueue(t, q, `UPDATE deployment_environments SET type='podman',config=json_object('socket',?) WHERE id=1`, "unix://"+filepath.Join(dir, "native.sock"))
	execQueue(t, q, `UPDATE aggregate_tracker_sources SET source_config=json_set(source_config,'$.registry',?,'$.image','fixture') WHERE id=10`, host)
	execQueue(t, q, `UPDATE executors SET deployment_environment_type='podman',target_ref=json_object('mode','container','container_name','retained','container_id',?),image_selection_mode='use_tracker_image_and_tag',image_reference_mode='digest' WHERE id=1`, id)
	task, cl, run := prepareNativeQueueUpdate(t, q, token, "podman", digest, "")
	submit := func() (DeploymentWrite, error) {
		return q.SubmitPodmanContainer(ctx, *cl, run, rt.SubmitPodmanContainer)
	}
	execQueue(t, q, `CREATE TRIGGER reject_snapshot BEFORE INSERT ON executor_snapshots BEGIN SELECT RAISE(ABORT,'fixture rejected snapshot'); END`)
	if w, e := submit(); e == nil || !strings.Contains(e.Error(), "fixture rejected snapshot") || w.task != 0 {
		t.Fatal("snapshot insert did not fence native write", e)
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM podman_target_lineages`)
	execQueue(t, q, `DROP TRIGGER reject_snapshot`)
	fail := os.Getenv("RT_DROP_PODMAN_RECEIPT") == "1"
	if fail {
		execQueue(t, q, `CREATE TRIGGER reject_receipt BEFORE UPDATE ON tasks WHEN json_type(new.payload,'$.podman_submission.candidate_id') IS NOT NULL BEGIN SELECT RAISE(ABORT,'receipt'); END`)
	}
	w, e := submit()
	if w.task != task.ID || (e != nil) != fail {
		t.Fatal("unexpected native submission", e)
	}
	if _, e = submit(); e == nil {
		t.Fatal("replayed mutation")
	}
	if fail {
		if ok, e := q.Finish(ctx, *cl, Completion{State: "needs_attention"}); e != nil || !ok {
			t.Fatal("unconfirmed receipt", e)
		}
	}
	if !fail {
		execQueue(t, q, `CREATE TRIGGER reject_observation BEFORE INSERT ON deployment_observations BEGIN SELECT RAISE(ABORT,'fixture refused handoff'); END`)
		if err := q.HandoffReadiness(ctx, w, Submission{}); err == nil || !strings.Contains(err.Error(), "fixture refused handoff") {
			t.Fatal("did not reach atomic handoff", err)
		}
		eqQuery(t, q, "1", `SELECT generation FROM podman_target_lineages WHERE executor_id=1`)
		eqQuery(t, q, id, `SELECT json_extract(target_ref,'$.container_id') FROM executors WHERE id=1`)
		execQueue(t, q, `DROP TRIGGER reject_observation`)
		if err := q.HandoffReadiness(ctx, w, Submission{}); err != nil {
			t.Fatal("native handoff", err)
		}
	}
	var path string
	if e = q.db.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&path); e != nil {
		t.Fatal(e)
	}
	if e = q.Close(); e != nil {
		t.Fatal(e)
	}
	reader, e := OpenQueue(ctx, filepath.Dir(path))
	if e != nil {
		t.Fatal(e)
	}
	defer reader.Close()
	var sid int64
	var previous, pin string
	var cid sql.NullString
	if e = reader.db.QueryRow(`SELECT json_extract(result,'$.snapshot_id'),json_extract(payload,'$.podman_submission.previous_id'),json_extract(payload,'$.podman_submission.approved_image'),json_extract(payload,'$.podman_submission.candidate_id') FROM tasks WHERE id=?`, task.ID).Scan(&sid, &previous, &pin, &cid); e != nil || previous != id || pin != host+"/fixture@"+digest || cid.Valid == fail {
		t.Fatal("bad persisted receipt", e)
	}
	s, e := reader.readRecoverySnapshot(ctx, 1, sid)
	if e != nil || s["container_id"] != id || s["image"] != os.Getenv("RT_ENGINE_IMAGE") {
		t.Fatal("bad snapshot", e)
	}
	if e = reader.transaction(ctx, func(tx *sql.Tx) error {
		msg, err := podmanSnapshotLineage(ctx, tx, 1, s)
		if msg != "" {
			t.Fatal(msg)
		}
		return err
	}); e != nil {
		t.Fatal(e)
	}
	if fail {
		eqQuery(t, reader, "needs_attention:1", `SELECT state||':'||attempts FROM tasks WHERE id=?`, task.ID)
	} else if !configDigest.MatchString(cid.String) || strings.EqualFold(id, cid.String) || os.WriteFile(filepath.Join(dir, "podman-receipt"), []byte(cid.String), 0600) != nil {
		t.Fatal("bad replacement ID")
	}
	if !fail {
		var raw string
		if e = reader.db.QueryRow(`SELECT json_extract(payload,'$.podman_submission') FROM tasks WHERE id=?`, task.ID).Scan(&raw); e != nil {
			t.Fatal(e)
		}
		point, e := materialJSON(&raw)
		if e != nil {
			t.Fatal(e)
		}
		m, e := reader.RuntimeMaterial(ctx, 1)
		if e != nil {
			t.Fatal(e)
		}
		row, e := rt.ReadPodmanReplacement(ctx, m, point)
		if e != nil || row["id"] != cid.String || row["image_id"] != "sha256:"+strings.TrimPrefix(os.Getenv("RT_APPROVED_PODMAN_ID"), "sha256:") || row["image"] != pin {
			t.Fatal("reopened receipt did not verify native state", e)
		}
		for i := 0; i < 12; i++ {
			if _, e := reader.ObserveReadiness(ctx, nil); e != nil {
				t.Fatal(e)
			}
			if ok, e := reader.FinalizeReadiness(ctx); e != nil {
				t.Fatal(e)
			} else if ok {
				break
			}
			time.Sleep(time.Second)
		}
		eqQuery(t, reader, "succeeded:1", `SELECT state||':'||attempts FROM tasks WHERE id=?`, task.ID)
		eqQuery(t, reader, cid.String, `SELECT json_extract(members,'$[0].container_id') FROM podman_target_lineages WHERE executor_id=1 AND generation=2`)
		for k, v := range (fields{"candidate_id": id, "approved_image": host + "/fixture@sha256:" + strings.Repeat("e", 64), "name": "approval", "owner": fields{}}) {
			original := point[k]
			point[k] = v
			if got, e := rt.ReadPodmanReplacement(ctx, m, point); e == nil || got != nil {
				t.Fatal("accepted mismatched receipt field", k)
			}
			point[k] = original
		}
		queueNativeSnapshotRestore(t, reader, token, sid, filepath.Join(dir, "queue"), path)
	}
}

func queueNativeSnapshotRestore(t *testing.T, reader *Queue, token string, sid int64, dst, path string) {
	ctx := t.Context()
	preview, err := reader.PreviewKubeRollback(ctx, token, 1, sid, rt.ReadKubeRecovery)
	if err != nil || !preview.Valid || preview.Diff == nil || preview.Diff.Fingerprint == nil {
		t.Fatal("review pre-update snapshot", err, preview.Valid)
	}
	confirm, err := reader.SubmitKubeRollback(ctx, token, 1, sid, *preview.Diff.Fingerprint, rt.ReadKubeRecovery)
	if err != nil {
		t.Fatal(err)
	}
	duplicate, err := reader.SubmitKubeRollback(ctx, token, 1, sid, *preview.Diff.Fingerprint, rt.ReadKubeRecovery)
	if err != nil || duplicate.ID != confirm.ID {
		t.Fatal("duplicate restore", err)
	}
	// The shell inspects the update before starting a separate recovery process.
	if err = os.Mkdir(dst, 0700); err != nil {
		t.Fatal(err)
	}
	execQueue(t, reader, `VACUUM INTO ?`, filepath.Join(dst, "releases.db"))
	keys, err := os.ReadFile(filepath.Join(filepath.Dir(path), "system-secrets.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dst, "system-secrets.json"), keys, 0600); err != nil {
		t.Fatal(err)
	}
}
func TestRootlessPodmanGroupQueueRestore(t *testing.T) {
	mode := os.Getenv("RT_PODMAN_GROUP_QUEUE_RESTORE")
	if mode == "" {
		t.Skip("requires queued rootless group restore")
	}
	dir := os.Getenv("RT_ENGINE_TARGET_DIR")
	if filepath.Dir(dir) != "/data/temp" || !strings.HasPrefix(filepath.Base(dir), "pi-task.") {
		t.Fatal("invalid fixture path")
	}
	ctx := t.Context()
	q, err := OpenQueue(ctx, filepath.Join(dir, "group-queue"))
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	cl, err := q.Claim(ctx, "recover", time.Minute, 1)
	if err != nil || cl == nil {
		t.Fatal("claim", err)
	}
	fail := mode == "restore-reject-second"
	swapped := mode == "restore-swapped"
	if swapped {
		execQueue(t, q, `CREATE TRIGGER swap_restore AFTER UPDATE ON tasks WHEN new.kind='recover' AND json_array_length(new.result,'$.replica_candidate_ids')=2 AND json_array_length(old.result,'$.replica_candidate_ids')=1 BEGIN UPDATE tasks SET result=json_set(result,'$.replica_candidate_ids',json_array(json_extract(new.result,'$.replica_candidate_ids[1]'),json_extract(new.result,'$.replica_candidate_ids[0]'))) WHERE id=new.id; END`)
	}
	if fail {
		execQueue(t, q, `CREATE TRIGGER reject_restored BEFORE UPDATE ON tasks WHEN new.kind='recover' AND json_array_length(new.result,'$.replica_candidate_ids')=2 BEGIN SELECT RAISE(ABORT,'second restore receipt');END`)
	}
	err = q.ExecuteClaimedPodmanRecovery(ctx, *cl, rt.PreparePodmanRecovery)
	if swapped {
		if err == nil {
			t.Fatal("settled swapped receipts")
		}
		eqQuery(t, q, "needs_attention:1:2", `SELECT state||':'||attempts||':'||json_array_length(result,'$.replica_candidate_ids') FROM tasks WHERE id=?`, cl.ID)
		eqQuery(t, q, "2", `SELECT generation FROM podman_target_lineages`)
	} else if fail {
		if err == nil || !strings.Contains(err.Error(), "second restore receipt") {
			t.Fatal("missing receipt fence", err)
		}
		eqQuery(t, q, "needs_attention:1:1", `SELECT state||':'||attempts||':'||json_array_length(result,'$.replica_candidate_ids') FROM tasks WHERE id=?`, cl.ID)
		eqQuery(t, q, "2", `SELECT generation FROM podman_target_lineages`)
	} else {
		if err != nil {
			t.Fatal("restore group", err)
		}
		eqQuery(t, q, "succeeded:1:2", `SELECT state||':'||attempts||':'||json_array_length(result,'$.replica_candidate_ids') FROM tasks WHERE id=?`, cl.ID)
		eqQuery(t, q, "3:3", `SELECT generation||':'||json_array_length(members) FROM podman_target_lineages`)
		eqQuery(t, q, "2", `SELECT count(*) FROM podman_target_lineages l,json_each(l.members)m,json_each((SELECT result FROM tasks WHERE id=?),'$.replica_candidate_ids')r WHERE json_extract(m.value,'$.container_id')=r.value AND json_extract(m.value,'$.marker_state')='approved_unmanaged'`, cl.ID)
	}
	for i, s := range []string{"api-1", "api-2"} {
		if swapped {
			i = 1 - i
		}
		if i == 1 && fail {
			break
		}
		var id string
		if err = q.db.QueryRow(`SELECT json_extract(result,?) FROM tasks WHERE id=?`, []string{"$.replica_candidate_ids[0]", "$.replica_candidate_ids[1]"}[i], cl.ID).Scan(&id); err != nil || !configDigest.MatchString(id) {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, s+".restore"), []byte(id), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if next, e := q.Claim(ctx, "recover", time.Minute, 1); e != nil || next != nil {
		t.Fatal("reclaimed recovery", e)
	}
}
func TestRootlessPodmanQueueRestore(t *testing.T) {
	dir := os.Getenv("RT_ENGINE_TARGET_DIR")
	if dir == "" {
		t.Skip("requires completed rootless queue update")
	}
	if filepath.Dir(dir) != "/data/temp" || !strings.HasPrefix(filepath.Base(dir), "pi-task.") {
		t.Fatal("invalid fixture directory")
	}
	ctx := t.Context()
	q, err := OpenQueue(ctx, filepath.Join(dir, "queue"))
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	cl, err := q.Claim(ctx, "recover", time.Minute, 1)
	if err != nil || cl == nil {
		t.Fatal("claim restore", err)
	}
	if os.Getenv("RT_PODMAN_DROP_RESTORE_RECEIPT") == "1" {
		execQueue(t, q, `CREATE TRIGGER reject_restore_candidate BEFORE UPDATE OF result ON tasks WHEN new.kind='recover' AND json_extract(new.result,'$.replica_candidate_id') IS NOT NULL BEGIN SELECT RAISE(ABORT,'fixture'); END`)
		if err = q.ExecuteClaimedPodmanRecovery(ctx, *cl, rt.PreparePodmanRecovery); err == nil {
			t.Fatal("restore without durable receipt")
		}
		eqQuery(t, q, "needs_attention:1", `SELECT state||':'||attempts FROM tasks WHERE id=? AND json_type(result,'$.replica_candidate_id') IS NULL`, cl.ID)
		eqQuery(t, q, "2", `SELECT generation FROM podman_target_lineages`)
		if next, err := q.Claim(ctx, "recover", time.Minute, 1); err != nil || next != nil {
			t.Fatal("reclaimed failed restore", err)
		}
		return
	}
	if err = q.ExecuteClaimedPodmanRecovery(ctx, *cl, rt.PreparePodmanRecovery); err != nil {
		t.Fatal("restore pre-update snapshot", err)
	}
	eqQuery(t, q, "succeeded:1", `SELECT state||':'||attempts FROM tasks WHERE id=?`, cl.ID)
	eqQuery(t, q, "2", `SELECT count(*) FROM tasks`)
	var id string
	if err = q.db.QueryRow(`SELECT json_extract(e.target_ref,'$.container_id') FROM executors e JOIN podman_target_lineages l ON l.executor_id=e.id AND l.generation=3 AND json_extract(l.members,'$[0].container_id')=json_extract(e.target_ref,'$.container_id') AND json_extract(l.members,'$[0].marker_state')='approved_unmanaged' WHERE e.id=1`).Scan(&id); err != nil || !configDigest.MatchString(id) {
		t.Fatal("invalid restored lineage", err)
	}
	eqQuery(t, q, id, `SELECT json_extract(result,'$.replica_candidate_id') FROM tasks WHERE id=?`, cl.ID)
	if err = os.WriteFile(filepath.Join(dir, "restored-id"), []byte(id), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestRootlessPodmanComposeQueue(t *testing.T) {
	dir, mode := os.Getenv("RT_ENGINE_TARGET_DIR"), os.Getenv("RT_PODMAN_COMPOSE_QUEUE")
	if mode == "" {
		t.Skip("requires an isolated rootless Podman project")
	}
	if mode != "success" && mode != "reject-second" && mode != "lineage-drift" || filepath.Dir(dir) != "/data/temp" || !strings.HasPrefix(filepath.Base(dir), "pi-task.") {
		t.Fatal("invalid fixture")
	}
	host, digest := testfixture.RootlessRegistry(t)
	q, token, _ := runExecutorFixture(t)
	ctx := t.Context()
	execQueue(t, q, `UPDATE deployment_environments SET type='podman',config=json_object('socket',?) WHERE id=1`, "unix://"+filepath.Join(dir, "native.sock"))
	execQueue(t, q, `UPDATE aggregate_tracker_sources SET source_config=json_set(source_config,'$.registry',?,'$.image','fixture','$.release_channels',json('[{"name":"stable","release_channel_key":"explicit","enabled":true}]')) WHERE id=10`, host)
	execQueue(t, q, `UPDATE executors SET deployment_environment_type='podman', tracker_source_id=NULL,channel_name=NULL,target_ref='{"mode":"docker_compose","project":"review"}',image_selection_mode='use_tracker_image_and_tag',image_reference_mode='digest' WHERE id=1;INSERT INTO executor_service_bindings(executor_id,service,tracker_source_id,channel_name,created_at,updated_at) VALUES(1,'api',10,'stable','now','now')`)
	task, cl, run := prepareNativeQueueUpdate(t, q, token, "podman", digest, mode)
	submit := func() (DeploymentWrite, error) { return q.SubmitPodmanCompose(ctx, *cl, run, rt.SubmitPodmanCompose) }
	execQueue(t, q, `CREATE TRIGGER reject_group_snapshot BEFORE INSERT ON executor_snapshots BEGIN SELECT RAISE(ABORT,'group snapshot rejected');END`)
	if w, e := submit(); w.task != 0 || e == nil || !strings.Contains(e.Error(), "group snapshot rejected") {
		t.Fatal("missing snapshot fence", e)
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM podman_target_lineages`)
	execQueue(t, q, `DROP TRIGGER reject_group_snapshot`)
	fail := mode == "reject-second"
	if fail {
		execQueue(t, q, `CREATE TRIGGER reject_second BEFORE UPDATE ON tasks WHEN json_type(new.payload,'$.podman_compose_submission.members[1].candidate_id') IS NOT NULL BEGIN SELECT RAISE(ABORT,'second receipt');END`)
	}
	w, e := submit()
	if w.task != task.ID || (e != nil) != fail || fail && !strings.Contains(e.Error(), "second receipt") {
		t.Fatal("submit group", e)
	}
	if _, e := submit(); e == nil {
		t.Fatal("replayed group write")
	}
	if !fail {
		execQueue(t, q, `CREATE TRIGGER reject_transition BEFORE INSERT ON podman_target_lineage_transitions BEGIN SELECT RAISE(ABORT,'transition rejected');END`)
		if err := q.HandoffReadiness(ctx, w, Submission{}); err == nil || !strings.Contains(err.Error(), "transition rejected") {
			t.Fatal("missing atomic transition", err)
		}
		eqQuery(t, q, "1:0", `SELECT generation||':'||(SELECT count(*) FROM deployment_observations) FROM podman_target_lineages`)
		execQueue(t, q, `DROP TRIGGER reject_transition`)
	}
	if err := q.HandoffReadiness(ctx, w, Submission{}); (err != nil) != fail {
		t.Fatal("Podman group handoff", err)
	}
	if fail {
		if ok, e := q.Finish(ctx, *cl, Completion{State: "needs_attention"}); e != nil || !ok {
			t.Fatal(e)
		}
	}
	var path string
	if e = q.db.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&path); e != nil {
		t.Fatal(e)
	}
	q.Close()
	reader, e := OpenQueue(ctx, filepath.Dir(path))
	if e != nil {
		t.Fatal(e)
	}
	defer reader.Close()
	var sid int64
	var raw string
	if e = reader.db.QueryRow(`SELECT json_extract(result,'$.snapshot_id'),json_extract(payload,'$.podman_compose_submission') FROM tasks WHERE id=?`, task.ID).Scan(&sid, &raw); e != nil {
		t.Fatal(e)
	}
	p, e := materialJSON(&raw)
	if e != nil {
		t.Fatal(e)
	}
	snap, e := reader.readRecoverySnapshot(ctx, 1, sid)
	if e != nil || len(snap["snapshots"].([]any)) != 3 || len(snap["podman_target_lineage"].(fields)["members"].([]any)) != 3 {
		t.Fatal("missing group lineage", e)
	}
	if mode == "success" && os.Getenv("RT_PODMAN_SNAPSHOT_ORACLE") == "1" {
		raw, err := json.Marshal(snap)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, "group-snapshot.json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	local, err := reader.PreviewKubeSnapshot(ctx, token, 1, &sid, false, nil)
	if err != nil || !local.Valid || local.Integrity != "verified" || local.Diff != nil {
		t.Fatal("local Podman Compose preview", local.Validation, err)
	}
	if preview, err := reader.PreviewKubeSnapshot(ctx, token, 1, &sid, true, nil); err != nil || preview.Valid || preview.Diff != nil || preview.Validation == nil {
		t.Fatal("local metadata authorized recovery", err)
	}
	if !fail {
		preview, err := reader.PreviewKubeSnapshot(ctx, token, 1, &sid, true, rt.ReadKubeRecovery)
		if err != nil || !preview.Valid || preview.Diff == nil || preview.Diff.Fingerprint == nil {
			t.Fatal("missing live group review", preview.Validation, err)
		}
		if mode == "success" && os.Getenv("RT_PODMAN_SNAPSHOT_ORACLE") == "1" {
			err := reader.transaction(ctx, func(tx *sql.Tx) error {
				v, e := reader.loadReviewInputs(ctx, tx, 1, sid, "podman")
				if e != nil {
					return e
				}
				data, e := json.Marshal(fields{"executor": v.executor.Executor, "connection": v.executor.Connection, "key": reader.jwtSecret, "id": sid, "fingerprint": *preview.Diff.Fingerprint})
				if e != nil {
					return e
				}
				return os.WriteFile(filepath.Join(dir, "review.json"), data, 0600)
			})
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	want := "2:3"
	if fail {
		want = "1:3"
	}
	eqQuery(t, reader, want, `SELECT generation||':'||json_array_length(members) FROM podman_target_lineages WHERE executor_id=1 AND mode='docker_compose'`)
	rows := p["members"].([]any)
	m, err := reader.RuntimeMaterial(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	observe := func() (fields, error) { return rt.ReadDockerComposeReplacements(ctx, m, []byte(reader.jwtSecret), p) }
	observed, err := observe()
	if (err != nil) != fail {
		t.Fatal("reopened Podman group", err)
	}
	if !fail {
		if len(observed["containers"].(fields)["api"].([]any)) != 2 {
			t.Fatal("missing observed replicas")
		}
		one, two := rows[0].(fields), rows[1].(fields)
		for _, key := range []string{"candidate_id", "approved_image", "pod_id"} {
			old := one[key]
			one[key] = two["candidate_id"]
			if v, e := observe(); e == nil || v != nil {
				t.Fatal("accepted changed receipt", key)
			}
			one[key] = old
		}
	}
	if !fail {
		eqQuery(t, reader, "2", `SELECT count(*) FROM podman_target_lineages l,json_each(l.members) m,json_each((SELECT json_extract(payload,'$.podman_compose_submission.members') FROM tasks WHERE id=?)) r WHERE json_extract(m.value,'$.container_id')=json_extract(r.value,'$.candidate_id') AND json_extract(m.value,'$.marker_state')='managed'`, task.ID)
		for i := 0; i < 14; i++ {
			if _, err := reader.ObserveReadiness(ctx, nil); err != nil {
				t.Fatal(err)
			}
			if mode == "lineage-drift" {
				execQueue(t, reader, `UPDATE podman_target_lineages SET generation=generation+1 WHERE executor_id=1 AND EXISTS (SELECT 1 FROM deployment_observations WHERE state='finalizing')`)
			}
			done, err := reader.FinalizeReadiness(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if done {
				break
			}
			time.Sleep(time.Second)
		}
		if mode == "lineage-drift" {
			eqQuery(t, reader, "needs_attention:readiness_superseded:1", `SELECT state||':'||error_code||':'||attempts FROM tasks WHERE id=?`, task.ID)
		} else {
			eqQuery(t, reader, "succeeded:1", `SELECT state||':'||attempts FROM tasks WHERE id=?`, task.ID)
			if os.Getenv("RT_PODMAN_GROUP_QUEUE_RESTORE") != "" {
				queueNativeSnapshotRestore(t, reader, token, sid, filepath.Join(dir, "group-queue"), path)
			}
		}
	}
	if len(rows) != 2 {
		t.Fatal("wrong receipts")
	}
	for i, v := range rows {
		r := v.(fields)
		name := []string{"api-1", "api-2"}[i]
		id := str(r["candidate_id"])
		if r["name"] != name || r["service"] != "api" || r["approved_image"] != host+"/fixture@"+digest {
			t.Fatal("wrong member")
		}
		if i == 1 && fail {
			if id != "" {
				t.Fatal("stored rejected receipt")
			}
			continue
		}
		if !configDigest.MatchString(id) || os.WriteFile(filepath.Join(dir, name+".receipt"), []byte(id), 0600) != nil {
			t.Fatal("missing receipt")
		}
	}
	if e := os.WriteFile(filepath.Join(dir, "group-owner"), []byte(str(p["owner"].(fields)["releasetracker.io/deployment-id"])), 0600); e != nil {
		t.Fatal(e)
	}
	if fail {
		eqQuery(t, reader, "needs_attention:1", `SELECT state||':'||attempts FROM tasks WHERE id=?`, task.ID)
		if next, e := reader.Claim(ctx, "deploy", time.Minute, 1); e != nil || next != nil {
			t.Fatal("reclaimed rejected write", e)
		}
	}
}
