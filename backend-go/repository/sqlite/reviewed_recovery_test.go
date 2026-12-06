package sqlite

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"maps"
	"os"
	"path/filepath"
	"testing"
)

func TestReleasedRollbackConfirmation(t *testing.T) {
	dir := os.Getenv("RT_REVIEWED_ROLLBACK")
	if dir == "" {
		t.Skip("requires recovery-submission oracle")
	}
	file, e := os.Open(filepath.Join(dir, "rollback-confirmation.json"))
	if e != nil {
		t.Fatal(e)
	}
	defer file.Close()
	var v struct {
		Eid, A, B, Task               int64
		Token, Original, Fresh        string
		Current, Executor, Connection fields
	}
	d := json.NewDecoder(file)
	d.UseNumber()
	if d.Decode(&v) != nil || v.A == v.B || v.Original == v.Fresh {
		t.Fatal("invalid fixture")
	}
	ctx := t.Context()
	q, e := OpenQueue(ctx, dir)
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	checkReleasedRollbackPreviewHTTP(t, q, dir)
	calls := 0
	var change func()
	spec := v.Current["workload"].(fields)["api_spec"].(fields)
	read := func(_ context.Context, m runtimeconn.Material, ref, snap fields) (recovery.Comparison, error) {
		calls++
		if m.Kind != "kubernetes" || ref["name"] != "fixture" {
			t.Fatal("wrong target")
		}
		if change != nil {
			change()
		}
		saved := snap["workload"].(fields)
		return recovery.NewComparison("one", recovery.ProjectSpec(spec), recovery.ProjectSpec(saved["api_spec"].(fields))), nil
	}
	inputs, _, e := func() (r recoveryInputs, a string, e error) {
		tx, e := q.db.BeginTx(ctx, nil)
		if e != nil {
			return
		}
		defer tx.Rollback()
		return q.recoveryInputs(ctx, tx, v.Token, v.Eid, v.A)
	}()
	if e != nil {
		t.Fatal(e)
	}
	ex := maps.Clone(inputs.executor.Executor)
	ex["health_check"] = inputs.executor.Health
	for _, pair := range []struct {
		name string
		a, b fields
	}{{"executor", ex, v.Executor}, {"connection", inputs.executor.Connection, v.Connection}} {
		for key, want := range pair.b {
			if !sameBindingJSON(pair.a[key], want) {
				t.Errorf("%s.%s differs from release", pair.name, key)
			}
		}
	}
	spec["replicas"] = json.Number("3")
	p, e := q.PreviewKubeRollback(ctx, v.Token, v.Eid, v.A, read)
	if e != nil || p.Diff == nil || p.Diff.Fingerprint == nil || *p.Diff.Fingerprint != v.Original {
		t.Fatal("initial preview differs", e)
	}
	spec["replicas"] = json.Number("4")
	count := func() int {
		var n int
		if e := q.db.QueryRow(`SELECT count(*) FROM tasks WHERE kind='recover'`).Scan(&n); e != nil {
			t.Fatal(e)
		}
		return n
	}
	n := count()
	for _, bad := range []struct {
		id     int64
		finger string
	}{{v.A, v.Original}, {v.B, v.Fresh}, {v.A, ""}, {0, v.Fresh}} {
		_, e = q.SubmitKubeRollback(ctx, v.Token, v.Eid, bad.id, bad.finger, read)
		if !errors.Is(e, recovery.ErrReview) || count() != n {
			t.Fatal("unreviewed request permitted", bad.id, e)
		}
	}
	p, e = q.PreviewKubeRollback(ctx, v.Token, v.Eid, v.A, read)
	if e != nil || p.Diff == nil || p.Diff.Fingerprint == nil || *p.Diff.Fingerprint != v.Fresh {
		t.Fatal("refreshed fingerprint differs", e)
	}
	r, e := q.SubmitKubeRollback(ctx, v.Token, v.Eid, v.A, v.Fresh, read)
	if e != nil || r.ID != v.Task || r.State != "queued" || count() != n {
		t.Fatal("did not join released reviewed task", r, e)
	}
	// A binding change during the live GET must not join an already queued task.
	change = func() { execQueue(t, q, `UPDATE executors SET description='changed during GET' WHERE id=?`, v.Eid) }
	_, e = q.SubmitKubeRollback(ctx, v.Token, v.Eid, v.A, v.Fresh, read)
	if e != recovery.ErrReview || count() != n {
		t.Fatal("configuration changed during GET", e)
	}
	change = nil
	execQueue(t, q, `UPDATE executors SET description=? WHERE id=?`, v.Executor["description"], v.Eid)
	execQueue(t, q, `UPDATE tasks SET state='cancelled' WHERE id=?`, v.Task)
	r, e = q.SubmitKubeRollback(ctx, v.Token, v.Eid, v.A, v.Fresh, read)
	if e != nil || r.ID == v.Task || count() != n+1 {
		t.Fatal("new task not inserted", r, e)
	}
	eqQuery(t, q, v.Fresh, `SELECT json_extract(payload,'$.review_fingerprint') FROM tasks WHERE id=? AND attempts=0 AND max_retries=0`, r.ID)
	checkRecoveryHTTP(t, q, v.Token, v.Eid, v.A, v.B, r.ID, v.Original, v.Fresh, spec)
	// The released database also contains legacy unreviewed tasks; claim only the newly confirmed occurrence in this isolated fixture.
	execQueue(t, q, `UPDATE tasks SET state='cancelled' WHERE id!=? AND state='queued'`, r.ID)
	cl := take(t, q, "recover", 1, r.ID)
	checkRecoveryWriteBoundaries(t, q, dir, *cl, read)
	if e = q.VerifyClaimedKubeRollback(ctx, *cl, read); e != nil {
		t.Fatal(e)
	}
	spec["replicas"] = json.Number("5")
	if e = q.VerifyClaimedKubeRollback(ctx, *cl, read); e != recovery.ErrReview {
		t.Fatal("queued task silently refreshed", e)
	}
	spec["replicas"] = json.Number("4")
	change = func() { execQueue(t, q, `UPDATE tasks SET lease_until=0 WHERE id=?`, r.ID) }
	if e = q.VerifyClaimedKubeRollback(ctx, *cl, read); e != errLeaseLost {
		t.Fatal("lease change during review", e)
	}
	change = nil
	change = func() { execQueue(t, q, `DELETE FROM sessions`) }
	_, e = q.SubmitKubeRollback(ctx, v.Token, v.Eid, v.A, v.Fresh, read)
	if e != identity.ErrRevoked || count() != n+1 {
		t.Fatal("revoked during review", e)
	}
	before := calls
	_, e = q.PreviewKubeRollback(ctx, v.Token, v.Eid, v.A, read)
	if e != identity.ErrRevoked || before != calls {
		t.Fatal("outbound read after revocation", e)
	}
}
