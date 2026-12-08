package sqlite

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	rt "github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/runtimeprobe"
)

func testComposeQueueWrite(t *testing.T, q *Queue, c Claim, run int64, dir, pin, token string, fail bool) {
	t.Helper()
	ctx := t.Context()
	execQueue(t, q, `CREATE TRIGGER reject_group_snapshot BEFORE INSERT ON executor_snapshots BEGIN SELECT RAISE(ABORT,'snapshot rejected'); END`)
	if w, e := q.SubmitDockerCompose(ctx, c, run, rt.SubmitDockerCompose); e == nil || w.task != 0 {
		t.Fatal("snapshot not required", e)
	}
	eqQuery(t, q, "false", `SELECT json_type(result,'$.mutation_started') FROM tasks WHERE id=?`, c.ID)
	execQueue(t, q, `DROP TRIGGER reject_group_snapshot`)
	if fail {
		execQueue(t, q, `CREATE TRIGGER reject_second BEFORE UPDATE ON tasks WHEN json_type(new.payload,'$.docker_compose_submission.members[1].candidate_id') IS NOT NULL BEGIN SELECT RAISE(ABORT,'receipt');END`)
	}
	w, e := q.SubmitDockerCompose(ctx, c, run, rt.SubmitDockerCompose)
	if w.task != c.ID || (e != nil) != fail {
		t.Fatal("group submit", e)
	}
	if _, e = q.SubmitDockerCompose(ctx, c, run, rt.SubmitDockerCompose); e == nil {
		t.Fatal("replayed group write")
	}
	if e := q.HandoffReadiness(ctx, w, Submission{Target: fields{"untrusted": true}}); (e != nil) != fail {
		t.Fatal("handed off unverified group")
	}
	if fail {
		if ok, e := q.Finish(ctx, c, Completion{State: "needs_attention"}); e != nil || !ok {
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
	var cid, owner string
	var second sql.NullString
	if e = reader.db.QueryRow(`SELECT json_extract(result,'$.snapshot_id'),json_extract(payload,'$.docker_compose_submission.members[0].candidate_id'),json_extract(payload,'$.docker_compose_submission.members[1].candidate_id'),json_extract(payload,'$.docker_compose_submission.owner."releasetracker.io/deployment-id"') FROM tasks WHERE id=?`, c.ID).Scan(&sid, &cid, &second, &owner); e != nil {
		t.Fatal(e)
	}
	snap, e := reader.readRecoverySnapshot(ctx, 1, sid)
	if e != nil || snap["project"] != "review-group" || len(snap["snapshots"].([]any)) != 3 || !configDigest.MatchString(cid) || second.Valid == fail || second.Valid && (!configDigest.MatchString(second.String) || second.String == cid) {
		t.Fatal("group snapshot or receipts", e)
	}
	eqQuery(t, reader, "api:"+pin, `SELECT json_extract(payload,'$.docker_compose_submission.members[1].service')||':'||json_extract(payload,'$.docker_compose_submission.members[1].approved_image') FROM tasks WHERE id=?`, c.ID)
	if fail {
		eqQuery(t, reader, "needs_attention:1", `SELECT state||':'||attempts FROM tasks WHERE id=?`, c.ID)
	}
	if os.Getenv("RT_DOCKER_QUEUE_COMPOSE") == "success" {
		data, err := json.Marshal(snap)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "replay/group-snapshot.json"), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	var raw string
	if e = reader.db.QueryRow(`SELECT json_extract(payload,'$.docker_compose_submission') FROM tasks WHERE id=?`, c.ID).Scan(&raw); e != nil {
		t.Fatal(e)
	}
	point, e := materialJSON(&raw)
	if e != nil {
		t.Fatal(e)
	}
	material, e := reader.RuntimeMaterial(ctx, 1)
	if e != nil {
		t.Fatal(e)
	}
	observe := func() (fields, error) {
		return rt.ReadDockerComposeReplacements(ctx, material, []byte(reader.jwtSecret), point)
	}
	group, e := observe()
	if (e != nil) != fail {
		t.Fatal("reopened native read", e)
	}
	if !fail {
		rows := group["containers"].(fields)["api"].([]any)
		if len(rows) != 2 || rows[0].(fields)["id"] != cid || rows[1].(fields)["id"] != second.String {
			t.Fatal("incorrect reopened membership")
		}
		members := point["members"].([]any)
		one, two := members[0].(fields), members[1].(fields)
		one["candidate_id"], two["candidate_id"] = two["candidate_id"], one["candidate_id"]
		if g, e := observe(); e == nil || g != nil {
			t.Fatal("accepted swapped receipts")
		}
		one["candidate_id"], two["candidate_id"] = two["candidate_id"], one["candidate_id"]
		local, e := reader.PreviewKubeSnapshot(ctx, token, 1, &sid, false, nil)
		if e != nil || !local.Valid || local.Diff != nil {
			t.Fatal("local Compose preview", e, local.Validation)
		}
		preview, e := reader.PreviewKubeSnapshot(ctx, token, 1, &sid, true, rt.ReadKubeRecovery)
		if e != nil || !preview.Valid || preview.Diff == nil || preview.Diff.Fingerprint == nil || preview.Diff.Scope != "container_configuration" {
			t.Fatal("missing live Compose preview", e, preview.Validation)
		}
		diff := preview.Diff
		changed := map[string]bool{}
		for _, line := range diff.Lines {
			for _, name := range []string{"review-worker-1", "review-api-1", "review-api-2"} {
				if strings.HasPrefix(line.Path, "/containers/"+name+"/") {
					changed[name] = true
				}
			}
		}
		if len(changed) != 2 || !changed["review-api-1"] || !changed["review-api-2"] {
			t.Fatal("incorrect diff members", changed)
		}
		point["peer_hash"] = "stale"
		if g, e := observe(); e == nil || g != nil {
			t.Fatal("accepted changed unselected group")
		}
	}
	if !fail {
		rebind := os.Getenv("RT_DOCKER_QUEUE_COMPOSE") == "rebind"
		for i := 0; i < 14; i++ {
			if _, e := reader.ObserveReadiness(ctx, nil); e != nil {
				t.Fatal(e)
			}
			if rebind {
				var state string
				if e := reader.db.QueryRow(`SELECT state FROM deployment_observations WHERE task_id=?`, c.ID).Scan(&state); e != nil {
					t.Fatal(e)
				}
				if state == "finalizing" {
					execQueue(t, reader, `UPDATE executor_service_bindings SET service='worker' WHERE executor_id=1`)
				}
			}
			done, e := reader.FinalizeReadiness(ctx)
			if e != nil {
				t.Fatal(e)
			}
			if done {
				break
			}
			time.Sleep(time.Second)
		}
		if rebind {
			eqQuery(t, reader, "needs_attention:readiness_superseded:1", `SELECT state||':'||error_code||':'||attempts FROM tasks WHERE id=?`, c.ID)
		} else {
			eqQuery(t, reader, "succeeded:1", `SELECT state||':'||attempts FROM tasks WHERE id=?`, c.ID)
			if mode := os.Getenv("RT_DOCKER_QUEUE_COMPOSE"); mode == "restore" || mode == "reject-restore" {
				preview, err := reader.PreviewKubeRollback(ctx, token, 1, sid, rt.ReadKubeRecovery)
				if err != nil || !preview.Valid || preview.Diff == nil || preview.Diff.Fingerprint == nil {
					t.Fatal("restore preview", err, preview.Validation)
				}
				execQueue(t, reader, `UPDATE executor_service_bindings SET service='worker' WHERE executor_id=1`)
				if _, err := reader.SubmitKubeRollback(ctx, token, 1, sid, *preview.Diff.Fingerprint, rt.ReadKubeRecovery); err == nil {
					t.Fatal("old review authorized rebound service")
				}
				eqQuery(t, reader, "0", `SELECT count(*) FROM tasks WHERE kind='recover'`)
				execQueue(t, reader, `UPDATE executor_service_bindings SET service='api' WHERE executor_id=1`)
				confirm := func() int64 {
					job, err := reader.SubmitKubeRollback(ctx, token, 1, sid, *preview.Diff.Fingerprint, rt.ReadKubeRecovery)
					if err != nil {
						t.Fatal("restore confirmation", err)
					}
					return job.ID
				}
				job := confirm()
				if confirm() != job {
					t.Fatal("duplicate rollback")
				}
				if err = reader.Close(); err != nil {
					t.Fatal(err)
				}
				restored, err := OpenQueue(ctx, filepath.Dir(path))
				if err != nil {
					t.Fatal(err)
				}
				defer restored.Close()
				if mode == "reject-restore" {
					execQueue(t, restored, `CREATE TRIGGER reject_restore BEFORE UPDATE ON tasks WHEN json_array_length(new.result,'$.replica_candidate_ids')=2 BEGIN SELECT RAISE(ABORT,'receipt'); END`)
				}
				cl := take(t, restored, "recover", 1, job)
				err = restored.ExecuteClaimedKubeRecovery(ctx, *cl, rt.PrepareDockerRecovery)
				if (err != nil) != (mode == "reject-restore") {
					t.Fatal("execute Compose restore", err)
				}
				want := "succeeded:2:1"
				if mode == "reject-restore" {
					want = "needs_attention:1:1"
				}
				eqQuery(t, restored, want, `SELECT state||':'||json_array_length(result,'$.replica_candidate_ids')||':'||attempts FROM tasks WHERE id=?`, job)
				if next, err := restored.Claim(ctx, "recover", time.Minute, 1); err != nil || next != nil {
					t.Fatal("replayed Compose recovery", err)
				}
				var ids string
				if err = restored.db.QueryRow(`SELECT json_extract(result,'$.replica_candidate_ids') FROM tasks WHERE id=?`, job).Scan(&ids); err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(filepath.Join(dir, "restored-members"), []byte(ids), 0600); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	if e = os.WriteFile(filepath.Join(dir, "group-receipt"), []byte(cid+"\n"+second.String+"\n"+owner+"\n"), 0600); e != nil {
		t.Fatal(e)
	}
}
