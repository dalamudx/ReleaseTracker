package sqlite

import (
	"database/sql"
	"errors"
	"fmt"
	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend/domain/selection"
	uc "github.com/dalamudx/ReleaseTracker/backend/usecase/trackermgmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func saveSourceConfig(t *testing.T, q *Queue, name, body string) error {
	t.Helper()
	cfg, err := uc.ParseConfig([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	return q.transaction(t.Context(), func(tx *sql.Tx) error {
		_, err := (trackerCommands{tx, time.Now(), q}).Save(t.Context(), &name, cfg)
		return err
	})
}

func TestTrackerSourceIdentity(t *testing.T) {
	q, _ := newTestQueue(t)
	execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(71,'focus','2026-01-01T00:00:00','2026-01-01T00:00:00'),(72,'other','2026-01-01T00:00:00','2026-01-01T00:00:00');
	INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,source_config,created_at,updated_at) VALUES(10,71,'repo','github','{"repo":"org/repo"}','2026-01-01T00:00:00','2026-01-01T00:00:00'),(20,72,'other','github','{"repo":"org/other"}','2026-01-01T00:00:00','2026-01-01T00:00:00')`)
	const body = `{"name":"focus","primary_changelog_source_key":"repo","sources":[{%s"source_key":"repo","source_type":"github","source_config":{"repo":"org/repo"}}%s]}`
	for _, id := range []int{0, -1, 10, 20, 999} {
		var invalid *uc.Invalid
		extra := fmt.Sprintf(`,{"id":%d,"source_key":"second","source_type":"github","source_config":{"repo":"org/second"}}`, id)
		if err := saveSourceConfig(t, q, "focus", fmt.Sprintf(body, `"id":10,`, extra)); !errors.As(err, &invalid) {
			t.Fatalf("source ID %d: %v", id, err)
		}
	}
	if err := saveSourceConfig(t, q, "focus", fmt.Sprintf(body, "", "")); err != nil {
		t.Fatal(err)
	}
	eqQuery(t, q, "10", `SELECT id FROM aggregate_tracker_sources WHERE aggregate_tracker_id=71`)
	if err := saveSourceConfig(t, q, "focus", fmt.Sprintf(body, `"id":null,`, "")); err != nil {
		t.Fatal(err)
	}
	eqQuery(t, q, "1", `SELECT count(*) FROM aggregate_tracker_sources WHERE aggregate_tracker_id=71 AND id<>10 AND source_key='repo'`)
	eqQuery(t, q, "other", `SELECT source_key FROM aggregate_tracker_sources WHERE id=20`)
	eqQuery(t, q, "0", `SELECT count(*) FROM pragma_foreign_key_check`)
}
func TestRenameSourcePreservesOnlyValidUnchangedSelections(t *testing.T) {
	for _, mode := range []string{"rename", "changed", "stale", "invalid"} {
		t.Run(mode, func(t *testing.T) {
			q, _ := newTestQueue(t)
			ctx := t.Context()
			const stamp = "2026-01-01T00:00:00"
			const cfg = `{"image":"library/nginx","registry":"docker.io"}`
			execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(71,'demo',?,?)`, stamp, stamp)
			execQueue(t, q, `INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,source_config,source_rank,created_at,updated_at) VALUES(10,71,'before','container',?,0,?,?)`, cfg, stamp, stamp)
			if err := q.transaction(ctx, func(tx *sql.Tx) error {
				item := selection.Candidate{Release: discovery.Release{Tag: "1.0", Version: "1.0"}, Tracker: "demo", Digest: point("sha256:" + strings.Repeat("a", 64))}
				if err := saveCandidates(ctx, tx, 10, "container", []string{"1.0"}, []selection.Candidate{item}, stamp); err != nil {
					return err
				}
				return refreshSourceSelections(ctx, tx, 10, stamp)
			}); err != nil {
				t.Fatal(err)
			}
			body := `{"name":"demo","primary_changelog_source_key":"after","sources":[{"id":10,"source_key":"after","source_type":"container","source_config":` + cfg + `}]}`
			want := "pending"
			switch mode {
			case "rename":
				want = "ready"
			case "changed":
				body = strings.Replace(body, "nginx", "haproxy", 1)
			case "stale":
				execQueue(t, q, `UPDATE tracker_channel_selections SET inventory_revision='stale'`)
			case "invalid":
				execQueue(t, q, `UPDATE tracker_channel_selections SET revision='invalid'`)
			}
			if err := saveSourceConfig(t, q, "demo", body); err != nil {
				t.Fatal(err)
			}
			rows, err := loadSelections(ctx, 71, q.db.QueryContext)
			if err != nil || len(rows) != 1 || rows[0].State != want || rows[0].SourceKey != "after" || rows[0].Payload["version"] != "1.0" || rows[0].Updated != stamp {
				t.Fatalf("rows: %+v, error: %v", rows, err)
			}
		})
	}
}

func TestBoundSourceHistoryProtection(t *testing.T) {
	q, _ := newTestQueue(t)
	ctx := t.Context()
	execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(71,'audit','now','now');INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,created_at,updated_at) VALUES(10,71,'one','github','now','now'),(11,71,'two','github','now','now');INSERT INTO source_fetch_runs(id,tracker_source_id,trigger_mode,started_at,status,created_at) VALUES(30,10,'manual','now','running','now'),(31,11,'manual','now','running','now')`)
	c := selection.Candidate{Kind: "github", Release: discovery.Release{Version: "1.0", Tag: "v1.0", Name: "one"}}
	var h, survivor int64
	e := q.transaction(ctx, func(tx *sql.Tx) error {
		a, e := appendSourceHistory(ctx, tx, 10, 30, []selection.Candidate{c}, "now")
		if e != nil {
			return e
		}
		b, e := appendSourceHistory(ctx, tx, 11, 31, []selection.Candidate{c}, "now")
		if e != nil {
			return e
		}
		survivor = b["1.0"]
		h, _, e = upsertTrackerHistory(ctx, tx, 71, c, a["1.0"], []int64{survivor}, "now")
		return e
	})
	if e != nil {
		t.Fatal(e)
	}
	execQueue(t, q, `UPDATE aggregate_trackers SET created_at='2026-01-01T00:00:00' WHERE id=71;UPDATE aggregate_tracker_sources SET created_at='2026-01-01T00:00:00' WHERE aggregate_tracker_id=71`)
	if err := saveSourceConfig(t, q, "audit", `{"name":"audit","primary_changelog_source_key":"two","release_notes":{"source":"custom_changelog","changelog_source_key":"one"},"sources":[
		{"id":11,"source_key":"one","source_type":"github","source_config":{"repo":"org/two"}},
		{"id":10,"source_key":"two","source_type":"github","source_config":{"repo":"org/one"}}]}`); err != nil {
		t.Fatal(err)
	}
	eqQuery(t, q, "10:one", `SELECT primary_changelog_source_id||':'||json_extract(release_notes_config,'$.changelog_source_key') FROM aggregate_trackers WHERE id=71`)
	eqQuery(t, q, "two", `SELECT s.source_key FROM tracker_release_history t JOIN source_release_history h ON h.id=t.primary_source_release_history_id JOIN aggregate_tracker_sources s ON s.id=h.tracker_source_id WHERE t.id=? AND s.id=10`, h)
	eqQuery(t, q, "one", `SELECT s.source_key FROM source_fetch_runs r JOIN aggregate_tracker_sources s ON s.id=r.tracker_source_id WHERE r.id=31 AND s.id=11`)
	execQueue(t, q, `INSERT INTO tasks(kind,resource_key,dedupe_key,target_label,payload,state,max_retries,due_at,created_at,updated_at) VALUES('recover','audit','audit','audit',json_object('tracker_release_history_id',?),'needs_attention',0,0,0,0)`, h)
	cut := func() error {
		return q.transaction(ctx, func(tx *sql.Tx) error {
			w := trackerCommands{tx, time.Now(), q}
			ids, e := w.removals(ctx, 71, []int64{11}, false)
			if e != nil {
				return e
			}
			return w.removeSources(ctx, 71, ids)
		})
	}
	if e = cut(); !errors.Is(e, uc.ErrHistoryInUse) {
		t.Fatal(e)
	}
	eqQuery(t, q, "2", `SELECT count(*) FROM source_release_history`)
	execQueue(t, q, `UPDATE tasks SET state='succeeded' WHERE kind='recover'`)
	if e = cut(); e != nil {
		t.Fatal(e)
	}
	eqQuery(t, q, fmt.Sprint(survivor), `SELECT primary_source_release_history_id FROM tracker_release_history WHERE id=?`, h)
	eqQuery(t, q, "primary", `SELECT contribution_kind FROM tracker_release_history_sources WHERE tracker_release_history_id=? AND source_release_history_id=?`, h, survivor)
	eqQuery(t, q, "1", `SELECT count(*) FROM tasks WHERE kind='recover'`)
	eqQuery(t, q, "0", `SELECT count(*) FROM pragma_foreign_key_check`)
}
func TestBoundSourceRemovalScope(t *testing.T) {
	q, dir := newTestQueue(t)
	ctx := t.Context()
	execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(71,'focus','2026-01-01T00:00:00','2026-01-01T00:00:00'),(72,'other','2026-01-01T00:00:00','2026-01-01T00:00:00');INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,source_config,created_at,updated_at) VALUES(10,71,'a','container','{}','2026-01-01T00:00:00','2026-01-01T00:00:00'),(11,71,'b','helm','{}','2026-01-01T00:00:00','2026-01-01T00:00:00'),(12,71,'keep','github','{"repo":"org/keep"}','2026-01-01T00:00:00','2026-01-01T00:00:00'),(20,72,'a','container','{}','2026-01-01T00:00:00','2026-01-01T00:00:00');INSERT INTO deployment_environments(id,name,type,enabled,config,created_at,updated_at) VALUES(1,'unused','docker',0,'{}','now','now');INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,tracker_source_id,enabled,update_mode,target_ref,created_at,updated_at) VALUES(2,'helm-disabled','kubernetes',1,'focus',11,0,'manual','{"mode":"helm_release"}','now','now'),(4,'compose-foreign-parent','docker',1,'other',20,1,'manual','{"mode":"docker_compose"}','now','now'),(6,'single','docker',1,'focus',10,1,'manual','{"mode":"container"}','now','now'),(8,'unrelated','docker',1,'other',20,1,'manual','{"mode":"container"}','now','now');INSERT INTO executor_service_bindings(executor_id,service,tracker_source_id,channel_name,created_at,updated_at) VALUES(4,'web',10,'stable','now','now'),(4,'sidecar',10,'stable','now','now')`)
	name := "focus"
	cfg, e := uc.ParseConfig([]byte(`{"name":"focus","description":"must roll back","primary_changelog_source_key":"keep","sources":[{"source_key":"keep","source_type":"github","source_config":{"repo":"org/keep"}}]}`))
	if e != nil {
		t.Fatal(e)
	}
	want := []uc.ExecutorRef{{ID: 2, Name: "helm-disabled"}, {ID: 4, Name: "compose-foreign-parent"}, {ID: 6, Name: "single"}}
	for _, whole := range []bool{false, true} {
		e = q.transaction(ctx, func(tx *sql.Tx) error {
			w := trackerCommands{tx, time.Now(), q}
			if whole {
				_, e := w.Delete(ctx, name)
				return e
			}
			_, e := w.Save(ctx, &name, cfg)
			return e
		})
		var conflict *uc.BoundSources
		if !errors.As(e, &conflict) || !reflect.DeepEqual(want, conflict.Executors) {
			t.Fatal(whole, conflict, e)
		}
		eqQuery(t, q, "3", `SELECT count(*) FROM aggregate_tracker_sources WHERE aggregate_tracker_id=71`)
		eqQuery(t, q, "0", `SELECT count(*) FROM aggregate_trackers WHERE description='must roll back'`)
	}
	if err := saveSourceConfig(t, q, name, `{"name":"focus","primary_changelog_source_key":"image","sources":[
		{"id":10,"source_key":"image","source_type":"container","source_config":{"registry":"docker.io","image":"library/nginx"}},
		{"id":11,"source_key":"chart","source_type":"helm","source_config":{"repo":"https://example.org","chart":"demo"}},
		{"id":12,"source_key":"keep","source_type":"github","source_config":{"repo":"org/keep"}}]}`); err != nil {
		t.Fatal(err)
	}
	eqQuery(t, q, "image", `SELECT s.source_key FROM executors e JOIN aggregate_tracker_sources s ON s.id=e.tracker_source_id WHERE e.id=6 AND s.id=10`)
	eqQuery(t, q, "chart", `SELECT s.source_key FROM executors e JOIN aggregate_tracker_sources s ON s.id=e.tracker_source_id WHERE e.id=2 AND s.id=11`)
	eqQuery(t, q, "2", `SELECT count(*) FROM executor_service_bindings WHERE executor_id=4 AND tracker_source_id=10`)
	var bound *uc.BoundSources
	if err := saveSourceConfig(t, q, name, `{"name":"focus","primary_changelog_source_key":"image","sources":[{"id":null,"source_key":"image","source_type":"github","source_config":{"repo":"org/new"}}]}`); !errors.As(err, &bound) || !reflect.DeepEqual(bound.Executors, want) {
		t.Fatalf("replacement bypassed binding checks: %v", err)
	}
	eqQuery(t, q, "image", `SELECT source_key FROM aggregate_tracker_sources WHERE id=10`)
	execQueue(t, q, `DELETE FROM executors WHERE id IN (2,6);DELETE FROM executor_service_bindings WHERE executor_id=4`)
	q2, e := OpenQueue(ctx, dir)
	if e != nil {
		t.Fatal(e)
	}
	defer q2.Close()
	tx, e := q2.db.BeginTx(ctx, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback()
	if _, e = tx.ExecContext(ctx, `INSERT INTO executor_service_bindings(executor_id,service,tracker_source_id,channel_name,created_at,updated_at) VALUES(4,'just-bound',10,'stable','now','now')`); e != nil {
		t.Fatal(e)
	}
	start := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		close(start)
		done <- q.transaction(ctx, func(tx *sql.Tx) error { _, e := (trackerCommands{tx, time.Now(), q}).Delete(ctx, name); return e })
	}()
	<-start
	if e = tx.Commit(); e != nil {
		t.Fatal(e)
	}
	var conflict *uc.BoundSources
	if e = <-done; !errors.As(e, &conflict) || len(conflict.Executors) != 1 || conflict.Executors[0].ID != 4 {
		t.Fatal(e)
	}
	execQueue(t, q, `DELETE FROM executor_service_bindings WHERE executor_id=4;CREATE TRIGGER abort_after_sources BEFORE DELETE ON aggregate_trackers BEGIN SELECT raise(ABORT,'test');END`)
	del := func() error {
		return q.transaction(ctx, func(tx *sql.Tx) error { _, e := (trackerCommands{tx, time.Now(), q}).Delete(ctx, name); return e })
	}
	if e = del(); e == nil {
		t.Fatal("injected final failure succeeded")
	}
	eqQuery(t, q, "3", `SELECT count(*) FROM aggregate_tracker_sources WHERE aggregate_tracker_id=71`)
	execQueue(t, q, `DROP TRIGGER abort_after_sources`)
	if e = del(); e != nil {
		t.Fatal(e)
	}
	eqQuery(t, q, "1", `SELECT count(*) FROM aggregate_tracker_sources WHERE aggregate_tracker_id=72`)
	eqQuery(t, q, "0", `SELECT count(*) FROM pragma_foreign_key_check`)
}
