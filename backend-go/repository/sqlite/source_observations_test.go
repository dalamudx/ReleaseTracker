package sqlite

import (
	"database/sql"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
)

func TestReplaceObservationsRollbackAndScope(t *testing.T) {
	q, _ := newTestQueue(t)
	ctx := t.Context()
	execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(71,'tracker','now','now');INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,created_at,updated_at) VALUES(10,71,'image','container','now','now'),(11,71,'repo','github','now','now')`)
	const stamp = "2026-01-01T00:00:00"
	write := func(source int64, items ...selection.Candidate) error {
		return q.transaction(ctx, func(tx *sql.Tx) error {
			_, e := replaceSourceObservations(ctx, tx, 71, source, items, stamp, stamp)
			return e
		})
	}
	a, b := "aaa", "bbb"
	c := selection.Candidate{Release: discovery.Release{Name: "image", Version: "1", Tag: "1", Commit: &a}}
	birth := time.Date(2025, 2, 3, 0, 0, 0, 0, time.UTC)
	c.RegistryPushed = &birth
	if e := write(10, c); e != nil {
		t.Fatal(e)
	}
	if e := write(11, c); e != nil {
		t.Fatal(e)
	}
	c.RegistryPushed = nil
	if e := write(10, c); e != nil {
		t.Fatal(e)
	}
	check := func(wantSHA string, wantTime bool) {
		t.Helper()
		var sha string
		var has bool
		if e := q.db.QueryRow(`SELECT commit_sha,json_extract(raw_payload,'$.registry_pushed_at') IS NOT NULL FROM source_release_observations WHERE tracker_source_id=10`).Scan(&sha, &has); e != nil || sha != wantSHA || has != wantTime {
			t.Fatal(sha, has, e)
		}
	}
	check(a, true)
	c.Commit = &b
	execQueue(t, q, `CREATE TRIGGER refuse_link BEFORE INSERT ON canonical_release_observations BEGIN SELECT RAISE(ABORT,'forced failure');END`)
	if e := write(10, c); e == nil {
		t.Fatal("missing rollback")
	}
	check(a, true)
	execQueue(t, q, `DROP TRIGGER refuse_link`)
	if e := write(10, c); e != nil {
		t.Fatal(e)
	}
	check(b, false)
	if e := write(10); e != nil {
		t.Fatal(e)
	}
	var source int64
	var count int
	if e := q.db.QueryRow(`SELECT count(*),min(tracker_source_id) FROM source_release_observations`).Scan(&count, &source); e != nil || count != 1 || source != 11 {
		t.Fatal(count, source, e)
	}
}
