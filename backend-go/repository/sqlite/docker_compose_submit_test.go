package sqlite

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	rt "github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/runtimeprobe"
)

func testComposeQueueWrite(t *testing.T, q *Queue, c Claim, run int64, dir, pin string, fail bool) {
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
	if q.HandoffReadiness(ctx, w, Submission{}) == nil {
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
	if e = os.WriteFile(filepath.Join(dir, "group-receipt"), []byte(cid+"\n"+second.String+"\n"+owner+"\n"), 0600); e != nil {
		t.Fatal(e)
	}
}
