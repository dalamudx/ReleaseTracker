package sqlite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend/domain/selection"
)

func TestScopedContainerPublication(t *testing.T) {
	q, dir := newTestQueue(t)
	ctx := t.Context()
	execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(71,'scope','2026-01-01','2026-01-01')`)
	for _, s := range []int64{10, 11, 12} {
		execQueue(t, q, `INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,source_config,created_at,updated_at) VALUES(?,71,?,'container',json_object('registry','registry.example','image',?), '2026-01-01','2026-01-01')`, s, fmt.Sprint(s), fmt.Sprintf("scope/app%d", s))
	}
	execQueue(t, q, `INSERT INTO deployment_environments(id,name,type,enabled,config,created_at,updated_at) VALUES(1,'offline','docker',0,'{"socket":"unix:///no-runtime-here/docker.sock"}','2026-01-01','2026-01-01'); INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,update_mode,target_ref,created_at,updated_at) VALUES(1,'offline','docker',1,'scope','immediate','{"mode":"docker_compose","project":"offline"}','2026-01-01','2026-01-01')`)
	for i, svc := range []string{"c", "a", "b"} {
		execQueue(t, q, `INSERT INTO executor_service_bindings(executor_id,service,tracker_source_id,channel_name,created_at,updated_at) VALUES(1,?,?,'stable','2026-01-01','2026-01-01')`, svc, []int{12, 10, 11}[i])
	}
	digest := func(s int64, v string) string { return fmt.Sprintf("sha256:%064x", s*10+int64(v[0])) }
	observe := func(s, r int64, v string) {
		t.Helper()
		at := fmt.Sprintf("2026-01-01T00:00:%02d", r)
		execQueue(t, q, `INSERT INTO source_fetch_runs(id,tracker_source_id,trigger_mode,started_at,status,created_at) VALUES(?,?,'manual',?,'running',?)`, r, s, at, at)
		if v == "" {
			execQueue(t, q, `UPDATE source_fetch_runs SET status='failed' WHERE id=?`, r)
			return
		}
		sha := digest(s, v)
		c := selection.Candidate{Kind: "container", Tracker: "scope", Digest: &sha, Release: discovery.Release{Tag: v, Version: v, Name: v, Commit: &sha}}
		err := q.transaction(ctx, func(tx *sql.Tx) error {
			items := []selection.Candidate{c}
			ids, e := appendSourceHistory(ctx, tx, s, r, items, at)
			if e != nil {
				return e
			}
			if _, _, e = upsertTrackerHistory(ctx, tx, 71, c, ids[sha], nil, at); e != nil {
				return e
			}
			if e = saveCandidates(ctx, tx, s, "container", []string{v}, items, at); e != nil {
				return e
			}
			_, e = tx.Exec(`UPDATE source_fetch_runs SET status='success' WHERE id=?`, r)
			return e
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	publish := func(runs map[int64]int64, want bool) {
		t.Helper()
		e := q.transaction(ctx, func(tx *sql.Tx) error {
			ok, e := publishCheckedProjection(ctx, tx, 71, runs, "2026-01-02T00:00:00")
			if ok != want {
				t.Fatalf("published=%v runs=%v", ok, runs)
			}
			return e
		})
		if e != nil {
			t.Fatal(e)
		}
	}
	export := os.Getenv("RT_BINDING_TEST_EXPORT")
	stage := 0
	if export != "" {
		key, err := os.ReadFile(filepath.Join(dir, "system-secrets.json"))
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(export, "system-secrets.json"), key, 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(a, b, c string) {
		t.Helper()
		err := q.transaction(ctx, func(tx *sql.Tx) error {
			for i, v := range []string{a, b, c} {
				s := 10 + int64(i)
				p, init, e := boundSelection(ctx, tx, s, "stable")
				if e != nil {
					return e
				}
				if !init || v == "" && p != nil || v != "" && (p["tag_name"] != v || p["artifact_digest"] != digest(s, v) || str(p["selection_revision"]) == "") {
					t.Fatalf("source %d want %q, got %v", s, v, p)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		wantServices := "a,b,c"
		if stage == 2 {
			wantServices = "b,c"
		}
		eqQuery(t, q, wantServices, `SELECT group_concat(json_extract(j.value,'$.service')) FROM executor_desired_state d,json_each(d.desired_target,'$.binding_targets') j WHERE d.executor_id=1 AND d.pending`)
		if export != "" {
			execQueue(t, q, `VACUUM INTO ?`, filepath.Join(export, fmt.Sprintf("%d.db", stage)))
		}
		stage++
	}
	observe(10, 30, "1.0")
	observe(11, 31, "1.0")
	observe(12, 32, "1.0")
	publish(map[int64]int64{10: 30, 11: 31, 12: 32}, true)
	check("1.0", "1.0", "1.0")
	observe(10, 33, "2.0")
	observe(11, 34, "")
	publish(map[int64]int64{10: 33, 11: 34}, false)
	check("", "1.0", "1.0")
	q.Close()
	var e error
	q, e = OpenQueue(ctx, dir)
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	observe(12, 35, "1.0")
	var before string
	if err := q.db.QueryRow(`SELECT desired_target FROM executor_desired_state WHERE executor_id=1`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	execQueue(t, q, `CREATE TRIGGER reject_desired BEFORE UPDATE ON executor_desired_state BEGIN SELECT RAISE(ABORT,'injected desired failure'); END`)
	e = q.transaction(ctx, func(tx *sql.Tx) error {
		_, err := publishCheckedProjection(ctx, tx, 71, map[int64]int64{12: 35}, "rollback-stamp")
		return err
	})
	if e == nil || !strings.Contains(e.Error(), "injected desired failure") {
		t.Fatal("late failure", e)
	}
	eqQuery(t, q, before, `SELECT desired_target FROM executor_desired_state WHERE executor_id=1`)
	eqQuery(t, q, "0", `SELECT count(*) FROM tracker_channel_selections WHERE updated_at='rollback-stamp'`)
	execQueue(t, q, `DROP TRIGGER reject_desired`)
	publish(map[int64]int64{12: 35}, true)
	check("", "1.0", "1.0")
	e = q.transaction(ctx, func(tx *sql.Tx) error {
		_, e := publishCheckedProjection(ctx, tx, 71, map[int64]int64{10: 30}, "now")
		return e
	})
	if !errors.Is(e, sql.ErrNoRows) {
		t.Fatal("superseded run", e)
	}
	observe(10, 36, "2.0")
	publish(map[int64]int64{10: 36}, true)
	check("2.0", "1.0", "1.0")
	// A configured source that has never produced evidence cannot borrow a sibling's image.
	execQueue(t, q, `INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,source_config,created_at,updated_at) VALUES(90,71,'never-seen','container','{"registry":"registry.invalid","image":"never-seen","release_channels":[{"release_channel_key":"stable","name":"stable"}]}','2026-01-01','2026-01-01');UPDATE executor_service_bindings SET tracker_source_id=90 WHERE executor_id=1 AND service='a'`)
	observe(12, 37, "1.0")
	publish(map[int64]int64{12: 37}, true)
	eqQuery(t, q, "b,c", `SELECT group_concat(json_extract(j.value,'$.service')) FROM executor_desired_state d,json_each(d.desired_target,'$.binding_targets') j WHERE d.executor_id=1`)
	// A's only evidence is now a historical observation, not an initialized selection.
	execQueue(t, q, `INSERT INTO source_release_observations(tracker_source_id,source_release_key,name,tag_name,version,url,prerelease,observed_at,created_at,updated_at) VALUES(90,'9.0','9.0','9.0','9.0','',0,'now','now','now')`)
	publish(map[int64]int64{12: 37}, true)
	eqQuery(t, q, "0", `SELECT count(*) FROM source_inventory_scans WHERE tracker_source_id=90`)
	eqQuery(t, q, "b,c", `SELECT group_concat(json_extract(j.value,'$.service')) FROM executor_desired_state d,json_each(d.desired_target,'$.binding_targets') j WHERE d.executor_id=1`)
	observe(90, 38, "3.0")
	publish(map[int64]int64{90: 38}, true)
	eqQuery(t, q, digest(90, "3.0"), `SELECT json_extract(desired_target,'$.binding_targets[0].digest') FROM executor_desired_state WHERE executor_id=1 AND json_extract(desired_target,'$.binding_targets[0].tracker_source_id')=90`)
	// Losing all targets does not turn an empty plan into a new revision or reauthorize the old one.
	execQueue(t, q, `UPDATE aggregate_tracker_sources SET enabled=0 WHERE aggregate_tracker_id=71`)
	replayDesired(t, q, 1, "", false)
	eqQuery(t, q, "0", `SELECT count(*) FROM tasks`)
	e = q.transaction(ctx, func(tx *sql.Tx) error {
		var rev string
		if err := tx.QueryRow(`SELECT desired_state_revision FROM executor_desired_state WHERE executor_id=1`).Scan(&rev); err != nil {
			return err
		}
		return verifyAutomaticTargets(ctx, tx, fields{"executor_id": json.Number("1"), "manual": false, "auto_update_policy": "all", "desired_revision": rev, "selection_revision": json.Number("7")})
	})
	if !errors.Is(e, errStaleDesired) {
		t.Fatal("empty plan", e)
	}
}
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
