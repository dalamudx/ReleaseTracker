package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func checkRuntimeWatch(t *testing.T, parent *Queue, dir string, w DeploymentWrite, now time.Time) {
	t.Helper()
	ctx := t.Context()
	q, e := OpenQueue(ctx, cloneFetchSnapshot(t, parent, dir))
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	q.now = func() time.Time { return now }
	execQueue(t, q, `UPDATE executors SET name='demo' WHERE id=1; UPDATE deployment_observations SET state='completed',outcome='healthy';UPDATE executor_run_history SET status='success' WHERE id=?`, w.run)
	execQueue(t, q, `UPDATE tasks SET state='succeeded' WHERE id=?`, w.task)
	execQueue(t, q, `INSERT INTO notifiers(name,type,url,events,enabled,created_at,updated_at) VALUES('watch','webhook','https://fixture.invalid','["error"]',1,'now','now'),('unsubscribed','webhook','https://fixture.invalid','[]',1,'now','now')`)
	calls := 0
	fail := func(context.Context, fields, fields) (fields, error) {
		calls++
		return nil, errors.New("fixture-private")
	}
	check := func(want bool, probe func(context.Context, fields, fields) (fields, error)) {
		t.Helper()
		saved, e := q.CheckRuntimeHealth(ctx, w.task, probe)
		if saved != want || e != nil {
			t.Fatal(saved, e)
		}
	}
	check(false, fail)
	if calls != 0 {
		t.Fatal("disabled watch probed")
	}
	execQueue(t, q, `INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES('system.runtime_health_interval_seconds','300','now')`)
	check(false, func(context.Context, fields, fields) (fields, error) {
		execQueue(t, q, `UPDATE executors SET name='changed' WHERE id=1`)
		return fields{"outcome": "healthy"}, nil
	})
	eqQuery(t, q, "0", `SELECT count(*) FROM settings WHERE key='runtime_health.'||?`, w.executor)
	execQueue(t, q, `UPDATE executors SET name='demo' WHERE id=1`)
	for i := 0; i < 4; i++ {
		if i == 2 {
			execQueue(t, q, `CREATE TRIGGER reject_watch_alert BEFORE INSERT ON release_notification_outbox BEGIN SELECT RAISE(ABORT,'fixture'); END`)
			if saved, err := q.CheckRuntimeHealth(ctx, w.task, fail); saved || err == nil {
				t.Fatal("alert failure advanced watch", saved, err)
			}
			eqQuery(t, q, "2", `SELECT json_extract(value,'$.failures') FROM settings WHERE key='runtime_health.'||?`, w.executor)
			execQueue(t, q, `DROP TRIGGER reject_watch_alert`)
		}
		check(true, fail)
		check(false, fail)
		now = now.Add(300 * time.Second)
	}
	if calls != 5 {
		t.Fatal("unexpected probe count", calls)
	}
	eqQuery(t, q, "unknown:4", `SELECT json_extract(value,'$.outcome')||':'||json_extract(value,'$.failures') FROM settings WHERE key='runtime_health.'||?`, w.executor)
	eqQuery(t, q, "1:3", `SELECT count(*)||':'||json_extract(release,'$.consecutive_failures') FROM release_notification_outbox WHERE event='error' AND release NOT LIKE '%fixture-private%'`)
	healthy := func(context.Context, fields, fields) (fields, error) { return fields{"outcome": "healthy"}, nil }
	for _, want := range []int{1, 0} {
		if n, err := q.InspectRuntimeHealth(ctx, healthy); err != nil || n != want {
			t.Fatal("inspection tick", n, err)
		}
	}
	eqQuery(t, q, "0:null", `SELECT json_extract(value,'$.failures')||':'||json_type(value,'$.incident') FROM settings WHERE key='runtime_health.'||?`, w.executor)
	eqQuery(t, q, "1", `SELECT count(*) FROM release_notification_outbox WHERE event='error' AND json_extract(release,'$.reason')='runtime_recovered'`)
	eqQuery(t, q, "succeeded:1", `SELECT state||':'||attempts FROM tasks WHERE id=?`, w.task)
	eqQuery(t, q, "success", `SELECT status FROM executor_run_history WHERE id=?`, w.run)
	t.Run("oldest first across executors", func(t *testing.T) {
		// The first target fails its read. It still counts as inspected, not as a deployment failure.
		for id := 901; id <= 917; id++ {
			execQueue(t, q, `INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,tracker_source_id,channel_name,enabled,update_mode,target_ref,health_check,created_at,updated_at) SELECT ?,name||?,deployment_environment_type,deployment_environment_id,tracker_name,tracker_source_id,channel_name,enabled,update_mode,target_ref,health_check,created_at,updated_at FROM executors WHERE id=?`, id, id, w.executor)
			var identity string
			if err := q.transaction(ctx, func(tx *sql.Tx) error {
				s, err := readExecutorSnapshot(ctx, tx, int64(id), true, true)
				identity = s.Identity
				return err
			}); err != nil {
				t.Fatal(err)
			}
			execQueue(t, q, `INSERT INTO executor_run_history(id,executor_id,started_at,status,created_at) VALUES(?,?,'now','success','now')`, id, id)
			execQueue(t, q, `INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,payload,state,max_retries,due_at,created_at,updated_at) SELECT ?,'deploy',resource_key,dedupe_key,target_label,json_set(payload,'$.executor_id',?,'$.config_identity',?),'succeeded',0,0,0,0 FROM tasks WHERE id=?`, id, id, identity, w.task)
			execQueue(t, q, `INSERT INTO deployment_observations(task_id,run_id,executor_id,resource_scope,executor_config,verification,finalization,started_at,deadline,due_at,state,outcome) SELECT ?,?,?,resource_scope,json_set(executor_config,'$.id',?),verification,finalization,started_at,deadline,due_at,state,outcome FROM deployment_observations WHERE task_id=?`, id, id, id, id, w.task)
		}
		seen := 0
		probe := func(_ context.Context, cfg, _ fields) (fields, error) {
			seen++
			id, err := cfg["id"].(json.Number).Int64()
			if err != nil || id != int64(900+seen) {
				t.Fatal("inspection order", id, seen)
			}
			if seen == 1 {
				return nil, errors.New("probe unavailable")
			}
			return fields{"outcome": "healthy"}, nil
		}
		for _, want := range []int{16, 1, 0} {
			n, err := q.InspectRuntimeHealth(ctx, probe)
			if err != nil || n != want {
				t.Fatal(n, err)
			}
		}
		eqQuery(t, q, "unknown", `SELECT json_extract(value,'$.outcome') FROM settings WHERE key='runtime_health.'||?`, 901)
		eqQuery(t, q, "healthy", `SELECT json_extract(value,'$.outcome') FROM settings WHERE key='runtime_health.'||?`, 917)
	})
}
