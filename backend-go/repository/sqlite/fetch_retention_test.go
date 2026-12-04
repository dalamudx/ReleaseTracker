package sqlite

import (
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
	"testing"
	"time"
)

func TestFetchCheckRetention(t *testing.T) {
	q, _ := newTestQueue(t)
	ctx := t.Context()
	now := time.Date(2026, 4, 2, 0, 0, 0, 0, time.UTC)
	q.now = func() time.Time { return now }
	execQueue(t, q, `INSERT INTO settings(key,value,updated_at) VALUES('system.release_history_retention_count','1','now');INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(71,'quota','now','now');INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,source_config,created_at,updated_at) VALUES(10,71,'a','github','{"repo":"org/a"}','now','now'),(11,71,'b','github','{"repo":"org/b"}','now','now')`)
	check := func(versions []string, failed, inject bool) {
		t.Helper()
		now = now.Add(time.Minute)
		id, e := q.EnqueueFetch(ctx, FetchRequest{Tracker: "quota", Mode: "manual"}, now)
		if e != nil {
			t.Fatal(e)
		}
		c := take(t, q, "fetch", 1, id)
		if n, e := q.StartAttempt(ctx, *c); e != nil || n != 1 {
			t.Fatal(n, e)
		}
		var runs []sourceRun
		for _, sid := range []int64{11, 10} {
			r, e := q.beginSourceRun(ctx, *c, sid)
			if e != nil {
				t.Fatal(e)
			}
			if failed && sid == 11 {
				e = q.failSourceFetch(ctx, r)
			} else {
				var items []selection.Candidate
				if sid == 10 {
					for _, v := range versions {
						items = append(items, selection.Candidate{Tracker: "quota", Kind: "github", Release: discovery.Release{Version: v, Tag: v, Name: v}})
					}
				}
				e = q.saveSourceFetch(ctx, &r, sourceFetchResult{Items: items, Observed: items, Filtered: len(items)})
			}
			if e != nil {
				t.Fatal(e)
			}
			runs = append(runs, r)
		}
		if inject {
			execQueue(t, q, `CREATE TRIGGER fail_retention BEFORE INSERT ON tracker_release_history_tombstones BEGIN SELECT raise(ABORT,'test');END`)
			if ok, e := q.publishFetch(ctx, *c, runs); ok || e == nil {
				t.Fatal("injected retention failure", ok, e)
			}
			eqQuery(t, q, "1.0", `SELECT version FROM tracker_current_releases WHERE aggregate_tracker_id=71`)
			eqQuery(t, q, "0", `SELECT count(*) FROM tracker_release_history WHERE version='3.0'`)
			eqQuery(t, q, "1", `SELECT count(*) FROM source_release_history WHERE version='3.0'`)
			execQueue(t, q, `DROP TRIGGER fail_retention`)
		}
		if ok, e := q.publishFetch(ctx, *c, runs); e != nil || ok == failed {
			t.Fatal(ok, e)
		}
		state := "succeeded"
		if failed {
			state = "failed"
		}
		if ok, e := q.Finish(ctx, *c, Completion{State: state}); !ok || e != nil {
			t.Fatal(ok, e)
		}
	}
	check([]string{"1.0"}, false, false)
	check([]string{"2.0"}, true, false)
	eqQuery(t, q, "1.0", `SELECT version FROM tracker_current_releases`)
	eqQuery(t, q, "2", `SELECT count(*) FROM tracker_release_history`)
	execQueue(t, q, `INSERT INTO tasks(kind,resource_key,dedupe_key,target_label,payload,state,max_retries,due_at,created_at,updated_at) SELECT 'recover','hold','hold','restore',json_object('tracker_release_history_id',id),'needs_attention',0,0,0,0 FROM tracker_release_history WHERE version='1.0'`)
	check([]string{"3.0", "2.0"}, false, true)
	eqQuery(t, q, "3.0", `SELECT version FROM tracker_current_releases`)
	eqQuery(t, q, "1.0,3.0", `SELECT group_concat(version) FROM (SELECT version FROM tracker_release_history ORDER BY version)`)
	execQueue(t, q, `UPDATE tasks SET state='succeeded' WHERE kind='recover'`)
	check([]string{"3.0", "2.0", "1.0"}, false, false)
	eqQuery(t, q, "3.0", `SELECT group_concat(version) FROM tracker_release_history`)
	eqQuery(t, q, "2", `SELECT count(*) FROM tracker_release_history_tombstones`)
	eqQuery(t, q, "1", `SELECT count(*) FROM tasks WHERE kind='recover'`)
	eqQuery(t, q, "0", `SELECT count(*) FROM pragma_foreign_key_check`)
}
