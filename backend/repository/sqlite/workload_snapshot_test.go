package sqlite

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Replay the actual queued request, not a reconstructed payload. Only inspect queue and configuration; this oracle has no live Portainer endpoint.
func replayReleasedStackTask(t *testing.T, q *Queue, id, executor int64) {
	t.Helper()
	var raw string
	req := EnqueueRequest{Kind: "deploy", TriggerMode: "manual", JoinRunning: true}
	if e := q.db.QueryRow(`SELECT target_label,resource_key,dedupe_key,payload FROM tasks WHERE id=? AND kind='deploy' AND json_extract(payload,'$.executor_id')=?`, id, executor).Scan(&req.Label, &req.ResourceKey, &req.DedupeKey, &raw); e != nil {
		t.Fatal(e)
	}
	req.Payload = json.RawMessage(raw)
	// Source, channel, digest and executor are identical. Only the frozen service differs.
	if e := q.transaction(t.Context(), func(tx *sql.Tx) error {
		p, e := materialJSON(&raw)
		if e != nil {
			return e
		}
		policy := p["policy_bindings"].([]any)
		if len(policy) != 2 {
			t.Fatal("fixture must have two bindings")
		}
		first := policy[0].(fields)
		if _, e = tx.ExecContext(t.Context(), `UPDATE executor_service_bindings SET service='unbound-peer' WHERE executor_id=? AND service=?`, executor, first["service"]); e != nil {
			return e
		}
		if e = verifyLegacyManual(t.Context(), tx, p, req.ResourceKey); e != errNoManualTarget {
			t.Fatal("renamed service admitted under old task", e)
		}
		return errPayloadChanged
	}); e != errPayloadChanged {
		t.Fatal("fixture rollback", e)
	}
	if got, e := q.Enqueue(t.Context(), req, time.Now()); e != nil || got != id {
		t.Fatal("released Portainer task not reused", got, e)
	}
	var p fields
	if json.Unmarshal(req.Payload, &p) != nil || p["manual"] != true {
		t.Fatal("invalid released task")
	}
	e := q.transaction(t.Context(), func(tx *sql.Tx) error {
		v, e := storedDeploymentSnapshot(t.Context(), tx, executor)
		if e != nil {
			return e
		}
		if p["config_identity"] != v.Identity {
			t.Fatal("released task bound to another configuration")
		}
		if _, e = tx.Exec(`UPDATE executors SET target_ref=json_set(target_ref,'$.stack_id',12345) WHERE id=?`, executor); e != nil {
			return e
		}
		v, e = storedDeploymentSnapshot(t.Context(), tx, executor)
		if e != nil {
			return e
		}
		if p["config_identity"] == v.Identity {
			t.Fatal("new stack ID authorized by old payload")
		}
		return errPayloadChanged
	})
	if e != errPayloadChanged {
		t.Fatal("expected fixture transaction rollback", e)
	}
}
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
		Task           int64
		RunTask        int64 `json:"run_task"`
		Identity       string
		Config, Health fields
		Resolved       any
	}
	if e = d.Decode(&cases); e != nil || len(cases) != 5 {
		t.Fatal(e, len(cases))
	}
	ctx := t.Context()
	parent, e := OpenQueue(ctx, dir)
	if e != nil {
		t.Fatal(e)
	}
	defer parent.Close()
	q, e := OpenQueue(ctx, cloneFetchSnapshot(t, parent, dir))
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	token := fixtureApprover(t, q)
	for _, s := range cases {
		if s.Task > 0 {
			replayReleasedStackTask(t, q, s.Task, s.ID)
		}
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
		for range 2 {
			receipt, err := q.RunExecutor(ctx, token, s.ID)
			if err != nil || receipt.ID != s.RunTask || receipt.State != "queued" {
				t.Fatal("manual run differs from released enqueue", s.ID, receipt, err)
			}
		}
		if s.Config["deployment_environment_type"] == "kubernetes" {
			testKubeQueueEvidence(t, q, s.ID, s.RunTask)
		}
	}
	stack := cases[3].ID
	for _, patch := range []string{`'$.endpoint_id',8`, `'$.stack_id',0`, `'$.stack_type','swarm'`} {
		e := q.transaction(ctx, func(tx *sql.Tx) error {
			if _, e := tx.ExecContext(ctx, `UPDATE executors SET target_ref=json_set(target_ref,`+patch+`) WHERE id=?`, stack); e != nil {
				return e
			}
			_, e := storedDeploymentSnapshot(ctx, tx, stack)
			return e
		})
		if e != errSnapshotUnsupported {
			t.Fatal("invalid Portainer binding accepted", patch, e)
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
	execQueue(t, q, `UPDATE deployment_environments SET config='{"in_cluster":true,"namespaces":["elsewhere"]}' WHERE type='kubernetes'`)
	if e = q.transaction(ctx, func(tx *sql.Tx) error { _, e := storedDeploymentSnapshot(ctx, tx, cases[0].ID); return e }); e != errSnapshotUnsupported {
		t.Fatal("unauthorized namespace", e)
	}
}
