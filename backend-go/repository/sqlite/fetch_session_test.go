package sqlite

import (
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
	uc "github.com/dalamudx/ReleaseTracker/backend-go/usecase/fetch"
	"testing"
	"time"
)

func TestFetchSessionFences(t *testing.T) {
	q, _ := newTestQueue(t)
	ctx := t.Context()
	now := time.Now()
	q.now = func() time.Time { return now }
	execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(71,'guard','now','now');INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_rank,source_key,source_type,source_config,created_at,updated_at) VALUES(10,71,2,'a','github','{"repo":"org/a"}','now','now'),(11,71,1,'b','github','{"repo":"org/b"}','now','now')`)
	id, e := q.EnqueueFetch(ctx, FetchRequest{Tracker: "guard", Mode: "manual"}, now)
	if e != nil {
		t.Fatal(e)
	}
	c := take(t, q, "fetch", 1, id)
	if _, e = q.BeginFetch(ctx, *c); e == nil {
		t.Fatal("accepted unstarted attempt")
	}
	if _, e = q.StartAttempt(ctx, *c); e != nil {
		t.Fatal(e)
	}
	s, e := q.BeginFetch(ctx, *c)
	if e != nil {
		t.Fatal(e)
	}
	if e = s.Record(ctx, uc.Result{}); !errors.Is(e, invalidSession) {
		t.Fatal(e)
	}
	in, e := s.Next(ctx)
	if e != nil || in.ID != 11 || in.Source.Repo != "org/b" {
		t.Fatal(in, e)
	}
	if _, e = s.Next(ctx); !errors.Is(e, invalidSession) {
		t.Fatal(e)
	}
	if _, e = s.Complete(ctx); !errors.Is(e, invalidSession) {
		t.Fatal(e)
	}
	if e = s.Record(ctx, uc.Result{Failure: &uc.Failure{Code: "contains a URL"}}); e == nil {
		t.Fatal("accepted raw diagnostic")
	}
	items := []selection.Candidate{{Tracker: in.Tracker, Kind: in.Source.Kind, Release: discovery.Release{Version: "1.0", Tag: "1.0", Name: "1.0"}}}
	if e = s.Record(ctx, uc.Result{Batch: uc.Batch{Items: items, Observed: items, Filtered: 1}}); e != nil {
		t.Fatal(e)
	}
	execQueue(t, q, `UPDATE aggregate_tracker_sources SET source_config='{"repo":"org/replacement"}' WHERE id=10`)
	if _, e = s.Next(ctx); !errors.Is(e, errFetchChanged) {
		t.Fatal(e)
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM source_fetch_runs WHERE tracker_source_id=10`)
	execQueue(t, q, `UPDATE aggregate_tracker_sources SET source_config='{"repo":"org/a"}' WHERE id=10`)
	in, e = s.Next(ctx)
	if e != nil || in.ID != 10 {
		t.Fatal(in, e)
	}
	if e = s.Record(ctx, uc.Result{}); e != nil {
		t.Fatal(e)
	}
	execQueue(t, q, `CREATE TRIGGER reject_status BEFORE INSERT ON tracker_status BEGIN SELECT raise(ABORT,'test');END`)
	if _, e = s.Complete(ctx); e == nil {
		t.Fatal("status write failure committed")
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM tracker_release_history`)
	eqQuery(t, q, "0", `SELECT count(*) FROM tracker_current_releases`)
	eqQuery(t, q, "1", `SELECT count(*) FROM source_release_history`)
	execQueue(t, q, `DROP TRIGGER reject_status`)
	out, e := s.Complete(ctx)
	if e != nil || out.End.State != "succeeded" {
		t.Fatal(out, e)
	}
	if _, e = s.Complete(ctx); !errors.Is(e, invalidSession) {
		t.Fatal(e)
	}
}
