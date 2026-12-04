package sqlite

import (
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
)

func TestProjectionPublication(t *testing.T) {
	q, _ := newTestQueue(t)
	ctx := t.Context()
	const stamp = "2026-01-01T00:00:00"
	execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(71,'one','now','now'),(72,'other','now','now'); INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,created_at,updated_at) VALUES(10,71,'git','github','now','now'),(11,72,'other','github','now','now'); INSERT INTO source_fetch_runs(id,tracker_source_id,trigger_mode,started_at,status,created_at) VALUES(30,10,'manual','now','running','now'),(31,11,'manual','now','success','now')`)
	c := selection.Candidate{Kind: "github", Tracker: "one", Release: discovery.Release{Tag: "v1", Version: "1", Name: "One"}}
	if err := q.transaction(ctx, func(tx *sql.Tx) error {
		ids, e := appendSourceHistory(ctx, tx, 10, 30, []selection.Candidate{c}, stamp)
		if e != nil {
			return e
		}
		if _, _, e = upsertTrackerHistory(ctx, tx, 71, c, ids["1"], nil, stamp); e != nil {
			return e
		}
		return saveCandidates(ctx, tx, 10, c.Kind, nil, []selection.Candidate{c}, stamp)
	}); err != nil {
		t.Fatal(err)
	}
	publish := func(runs map[int64]int64, at string) (ok bool, err error) {
		err = q.transaction(ctx, func(tx *sql.Tx) error {
			var e error
			ok, e = publishCheckedProjection(ctx, tx, 71, runs, at)
			return e
		})
		return
	}
	runs := map[int64]int64{10: 30}
	if ok, e := publish(runs, stamp); e != nil || ok {
		t.Fatal("running", ok, e)
	}
	if ok, e := publish(nil, stamp); e == nil || ok {
		t.Fatal("missing runs", ok, e)
	}
	for _, foreign := range []map[int64]int64{{10: 31}, {11: 31}} {
		if ok, e := publish(foreign, stamp); !errors.Is(e, sql.ErrNoRows) || ok {
			t.Fatal("foreign run", ok, e)
		}
	}
	execQueue(t, q, `UPDATE source_fetch_runs SET status='success' WHERE id=30`)
	if ok, e := publish(runs, stamp); e != nil || !ok {
		t.Fatal("baseline", ok, e)
	}
	execQueue(t, q, `CREATE TRIGGER fail_publish BEFORE INSERT ON tracker_current_releases BEGIN SELECT RAISE(ABORT,'injected projection failure');END`)
	if ok, e := publish(runs, "2026-01-02T00:00:00"); e == nil || !strings.Contains(e.Error(), "injected projection failure") || ok {
		t.Fatal("late failure", ok, e)
	}
	var version, projected, selected string
	if err := q.db.QueryRowContext(ctx, `SELECT p.version,p.projected_at,c.updated_at FROM tracker_current_releases p JOIN tracker_channel_selections c ON c.aggregate_tracker_id=p.aggregate_tracker_id WHERE c.tracker_source_id=10`).Scan(&version, &projected, &selected); err != nil || version != "1" || projected != stamp || selected != stamp {
		t.Fatal(version, projected, selected, err)
	}
	// Never seed an empty bootstrap over real legacy history.
	execQueue(t, q, `DROP TRIGGER fail_publish; DELETE FROM source_inventory_scans WHERE tracker_source_id=10`)
	if ok, e := publish(runs, stamp); !errors.Is(e, errInventoryBackfill) || ok {
		t.Fatal("missing legacy inventory", ok, e)
	}
}
