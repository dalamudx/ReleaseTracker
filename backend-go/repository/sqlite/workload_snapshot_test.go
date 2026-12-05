package sqlite

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestReleasedWorkloadSnapshot(t *testing.T) {
	dir := os.Getenv("RT_WORKLOAD_DB")
	if dir == "" {
		t.Skip("requires workload-snapshot oracle")
	}
	f, e := os.Open(filepath.Join(dir, "workload-snapshot.json"))
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	d := json.NewDecoder(f)
	d.UseNumber()
	var cases []struct {
		ID             int64
		Identity       string
		Config, Health fields
		Resolved       any
	}
	if e = d.Decode(&cases); e != nil || len(cases) != 3 {
		t.Fatal(e, len(cases))
	}
	ctx := t.Context()
	q, e := OpenQueue(ctx, dir)
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	for _, s := range cases {
		e = q.transaction(ctx, func(tx *sql.Tx) error {
			v, e := storedDeploymentSnapshot(ctx, tx, s.ID)
			if e != nil {
				return e
			}
			if v.Identity != s.Identity || !sameBindingJSON(v.Executor, s.Config) || !sameBindingJSON(v.Health, s.Health) {
				t.Fatal("workload configuration or identity differs", s.ID)
			}
			b, e := executorBindings(ctx, tx, s.ID)
			if e != nil {
				return e
			}
			if len(b) != 2 || b[0].target == nil || b[1].target == nil {
				t.Fatal("missing bound image", s.ID)
			}
			if !sameBindingJSON([]fields{queueBindingTarget(b[0].target), queueBindingTarget(b[1].target)}, s.Resolved) {
				t.Fatal("released source coordinates differ", s.ID)
			}
			return nil
		})
		if e != nil {
			t.Fatal(s.ID, e)
		}
	}
	for _, item := range []struct {
		raw              string
		changed, invalid bool
	}{{"true", true, false}, {"false", false, false}, {`"true"`, false, true}} {
		execQueue(t, q, `UPDATE executors SET target_ref=json_set(target_ref,'$.allow_never_pull_override',json(?)) WHERE id=?`, item.raw, cases[0].ID)
		e = q.transaction(ctx, func(tx *sql.Tx) error {
			s, e := storedDeploymentSnapshot(ctx, tx, cases[0].ID)
			if e == nil && (s.Identity != cases[0].Identity) != item.changed {
				t.Fatal("binding policy identity mismatch")
			}
			return e
		})
		if (e != nil) != item.invalid {
			t.Fatal("binding flag validation", e)
		}
	}
	execQueue(t, q, `UPDATE runtime_connections SET config='{"in_cluster":true,"namespaces":["elsewhere"]}' WHERE type='kubernetes'`)
	if e = q.transaction(ctx, func(tx *sql.Tx) error { _, e := storedDeploymentSnapshot(ctx, tx, cases[0].ID); return e }); e != errSnapshotUnsupported {
		t.Fatal("unauthorized namespace", e)
	}
}
