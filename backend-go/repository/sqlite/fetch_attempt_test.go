package sqlite

import (
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
)

func TestFetchAttemptFences(t *testing.T) {
	q, dir := newTestQueue(t)
	ctx := t.Context()
	at := time.Date(2026, 10, 1, 1, 2, 3, 0, time.UTC)
	q.now = func() time.Time { return at }
	execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(71,'check','now','now'); INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,source_config,created_at,updated_at) VALUES(10,71,'git','github','{"repo":"org/test"}','now','now'),(11,71,'other','github','{"repo":"org/other"}','now','now')`)
	request := FetchRequest{Tracker: "check", Mode: "manual", SourceIDs: []int64{10}}
	id, e := q.EnqueueFetch(ctx, request, at)
	if e != nil {
		t.Fatal(e)
	}
	c := take(t, q, "fetch", 1, id)
	check := func(q *Queue, code string) {
		t.Helper()
		d, e := q.PrepareFetch(ctx, *c)
		if e != nil {
			t.Fatal(e)
		}
		if code == "" {
			if d != nil {
				t.Fatal(d)
			}
			return
		}
		if d == nil || d.Code == nil || *d.Code != code {
			t.Fatal(d)
		}
		if code == "source_cooldown" && (d.State != "queued" || d.DueAt == nil || !d.DueAt.Equal(at.Add(time.Second))) {
			t.Fatal(d)
		}
	}
	check(q, "")
	if _, e = q.beginSourceRun(ctx, *c, 10); !errors.Is(e, sql.ErrNoRows) {
		t.Fatal(e)
	}
	execQueue(t, q, `INSERT INTO source_fetch_runs(tracker_source_id,trigger_mode,started_at,status,created_at) VALUES(11,'manual',?,'success','now')`, fetchStamp(at))
	check(q, "")
	execQueue(t, q, `INSERT INTO source_fetch_runs(tracker_source_id,trigger_mode,started_at,status,created_at) VALUES(10,'manual',?,'failed','now')`, fetchStamp(at.Add(-29*time.Second)))
	check(q, "source_cooldown")
	eqQuery(t, q, "0", `SELECT count(*) FROM task_attempts`)
	at = at.Add(time.Second)
	check(q, "")
	if n, e := q.StartAttempt(ctx, *c); e != nil || n != 1 {
		t.Fatal(n, e)
	}
	if _, e = q.beginSourceRun(ctx, *c, 11); !errors.Is(e, errFetchChanged) {
		t.Fatal(e)
	}
	run, e := q.beginSourceRun(ctx, *c, 10)
	if e != nil {
		t.Fatal(e)
	}
	item := selection.Candidate{Kind: "github", Tracker: "check", Release: discovery.Release{Version: "1.2.3", Tag: "v1.2.3", Name: "test"}}
	result := sourceFetchResult{Items: []selection.Candidate{item}, Observed: []selection.Candidate{item}, Filtered: 1}
	execQueue(t, q, `UPDATE aggregate_trackers SET description='changed' WHERE id=71`)
	check(q, "configuration_changed")
	if e = q.saveSourceFetch(ctx, &run, result); !errors.Is(e, errFetchChanged) {
		t.Fatal(e)
	}
	execQueue(t, q, `UPDATE aggregate_trackers SET description=NULL WHERE id=71`)
	missing := func() {
		t.Helper()
		for _, table := range []string{"source_release_history", "source_current_candidates", "source_release_observations", "source_inventory_scans", "tracker_current_releases"} {
			eqQuery(t, q, "0", "SELECT count(*) FROM "+table)
		}
		eqQuery(t, q, "running", `SELECT status FROM source_fetch_runs WHERE id=?`, run.id)
	}
	missing()
	execQueue(t, q, `CREATE TRIGGER fail_fetch_end BEFORE UPDATE OF status ON source_fetch_runs WHEN NEW.status='success' BEGIN SELECT RAISE(ABORT,'test'); END`)
	if e = q.saveSourceFetch(ctx, &run, result); e == nil {
		t.Fatal("injected failure committed")
	}
	missing()
	execQueue(t, q, `DROP TRIGGER fail_fetch_end`)
	calls := 0
	q.now = func() time.Time {
		calls++
		if calls == 1 {
			return at
		}
		return at.Add(time.Minute)
	}
	if e = q.saveSourceFetch(ctx, &run, result); !errors.Is(e, errFetchLease) {
		t.Fatal(e)
	}
	missing()
	q.now = func() time.Time { return at }
	if e = q.saveSourceFetch(ctx, &run, result); e != nil {
		t.Fatal(e)
	}
	eqQuery(t, q, "success:1:1", `SELECT status||':'||fetched_count||':'||filtered_in_count FROM source_fetch_runs WHERE id=?`, run.id)
	if e = q.saveSourceFetch(ctx, &run, result); !errors.Is(e, sql.ErrNoRows) {
		t.Fatal(e)
	}
	eqQuery(t, q, "1", `SELECT count(*) FROM source_release_history`)
	eqQuery(t, q, "0", `SELECT count(*) FROM tracker_current_releases`)
	q2, e := OpenQueue(ctx, dir)
	if e != nil {
		t.Fatal(e)
	}
	defer q2.Close()
	q2.now = q.now
	execQueue(t, q, `INSERT INTO source_fetch_runs(tracker_source_id,trigger_mode,started_at,status,created_at) VALUES(11,'manual',?,'running','now')`, fetchStamp(at))
	if _, e = q2.RecoverExpired(ctx, false); e != nil {
		t.Fatal(e)
	}
	eqQuery(t, q, "1", `SELECT count(*) FROM source_fetch_runs WHERE status='running'`)
	if _, e = q2.RecoverExpired(ctx, true); e != nil {
		t.Fatal(e)
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM source_fetch_runs WHERE status='running'`)
	if _, e = q.PrepareFetch(ctx, *c); !errors.Is(e, errFetchLease) {
		t.Fatal(e)
	}
}
