package sqlite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend/domain/selection"
)

func TestReleasedGitOnlyAdmission(t *testing.T) {
	root := os.Getenv("RT_LEGACY_MANUAL_DB")
	if root == "" {
		t.Skip("requires the isolated 1.1.19 manual request oracle")
	}
	q, err := OpenQueue(t.Context(), filepath.Join(root, "git-only"))
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	req := EnqueueRequest{Kind: "deploy", TriggerMode: "manual", JoinRunning: true}
	var raw string
	var old int64
	if err = q.db.QueryRow(`SELECT t.id,t.target_label,t.resource_key,t.dedupe_key,t.payload FROM tasks t JOIN executors e ON e.id=json_extract(t.payload,'$.executor_id') WHERE e.name='git-only' AND t.kind='deploy'`).Scan(&old, &req.Label, &req.ResourceKey, &req.DedupeKey, &raw); err != nil {
		t.Fatal(err)
	}
	req.Payload = json.RawMessage(raw)
	for _, exists := range []bool{true, false} {
		if !exists {
			execQueue(t, q, `DELETE FROM task_triggers WHERE task_id=?`, old)
			execQueue(t, q, `DELETE FROM tasks WHERE id=?`, old)
		}
		if id, err := q.Enqueue(t.Context(), req, time.Now()); id != 0 || !errors.Is(err, ErrImageSourceRequired) {
			t.Fatalf("already queued=%t: %d %v", exists, id, err)
		}
		want := "0"
		if exists {
			want = "1"
		}
		eqQuery(t, q, want, `SELECT count(*) FROM tasks WHERE dedupe_key=?`, req.DedupeKey)
	}
}

// Replay actual released administrator requests, not just reconstructed target vectors.
func TestReleasedManualImageRequests(t *testing.T) {
	root := os.Getenv("RT_LEGACY_MANUAL_DB")
	if root == "" {
		t.Skip("requires the isolated 1.1.19 manual request oracle")
	}
	for _, phase := range []string{"conflict", "single", "shared"} {
		t.Run(phase, func(t *testing.T) {
			q, err := OpenQueue(t.Context(), filepath.Join(root, phase))
			if err != nil {
				t.Fatal(err)
			}
			defer q.Close()
			req := EnqueueRequest{Kind: "deploy", TriggerMode: "manual", JoinRunning: true}
			var old int64
			var raw string
			if err := q.db.QueryRow(`SELECT t.id,t.target_label,t.resource_key,t.dedupe_key,t.payload FROM tasks t JOIN executors e ON e.id=json_extract(t.payload,'$.executor_id') WHERE e.name='no-channel' AND t.kind='deploy' AND json_extract(t.payload,'$.manual') AND json_type(t.payload,'$.targets[0].source_id')='null' ORDER BY t.id DESC LIMIT 1`).Scan(&old, &req.Label, &req.ResourceKey, &req.DedupeKey, &raw); err != nil {
				t.Fatal(err)
			}
			req.Payload = json.RawMessage(raw)
			if phase == "conflict" {
				key := "test-replay"
				execQueue(t, q, `UPDATE task_triggers SET trigger_key=? WHERE task_id=? AND id=(SELECT max(id) FROM task_triggers WHERE task_id=?)`, key, old, old)
				req.TriggerKey = &key
			}
			wantConflict := phase == "conflict"
			if id, err := q.Enqueue(t.Context(), req, time.Now()); wantConflict && !errors.Is(err, ErrChooseImageSource) || !wantConflict && (err != nil || id != old) {
				t.Fatalf("released replay: id=%d err=%v", id, err)
			}
			var executor int64
			if e := q.db.QueryRow(`SELECT json_extract(payload,'$.executor_id') FROM tasks WHERE id=?`, old).Scan(&executor); e != nil {
				t.Fatal(e)
			}
			receipt, runErr := q.RunExecutor(t.Context(), fixtureApprover(t, q), executor)
			if wantConflict && !errors.Is(runErr, ErrChooseImageSource) || !wantConflict && (runErr != nil || receipt.ID != old) {
				t.Fatal("manual API target differs from released request", receipt, runErr)
			}
			execQueue(t, q, `DELETE FROM task_triggers WHERE task_id IN (SELECT id FROM tasks WHERE dedupe_key=?)`, req.DedupeKey)
			execQueue(t, q, `DELETE FROM tasks WHERE dedupe_key=?`, req.DedupeKey)
			id, err := q.Enqueue(t.Context(), req, time.Now())
			if wantConflict {
				if !errors.Is(err, ErrChooseImageSource) {
					t.Fatal(err)
				}
				eqQuery(t, q, "0", `SELECT count(*) FROM tasks WHERE dedupe_key=?`, req.DedupeKey)
				execQueue(t, q, `UPDATE executors SET tracker_source_id=11,channel_name='stable' WHERE name='no-channel'`)
				if _, e := q.Enqueue(t.Context(), req, time.Now()); !errors.Is(e, errNoManualTarget) {
					t.Fatal("old unbound coordinates after selecting B", e)
				}
				// The released POST after rebinding includes B's target and the new config identity.
				req.Payload, err = os.ReadFile(filepath.Join(root, phase, "rebound.json"))
				if err != nil {
					t.Fatal(err)
				}
				if id, err = q.Enqueue(t.Context(), req, time.Now()); err != nil {
					t.Fatal("explicit B", err)
				}
				testBoundContainerTask(t, q, executor, id)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			eqQuery(t, q, raw, `SELECT payload FROM tasks WHERE id=?`, id)
			// A stale display result, an incomplete candidate, or a different tag is not an authorization.
			var p fields
			if err = json.Unmarshal(req.Payload, &p); err != nil {
				t.Fatal(err)
			}
			p["targets"].([]any)[0].(fields)["target"].([]any)[0] = "0.1"
			req.Payload, _ = json.Marshal(p)
			if _, err = q.Enqueue(t.Context(), req, time.Now()); !errors.Is(err, errNoManualTarget) {
				t.Fatal("wrong tag", err)
			}
			req.Payload = json.RawMessage(raw)
			execQueue(t, q, `UPDATE source_current_candidates SET confirmed=0 WHERE tracker_source_id=10`)
			if _, err = q.Enqueue(t.Context(), req, time.Now()); !errors.Is(err, errNoManualTarget) {
				t.Fatal("unconfirmed", err)
			}
			execQueue(t, q, `UPDATE source_current_candidates SET confirmed=1 WHERE tracker_source_id=10;UPDATE source_inventory_scans SET updated_at='changed'`)
			if _, err = q.Enqueue(t.Context(), req, time.Now()); !errors.Is(err, errNoManualTarget) {
				t.Fatal("stale", err)
			}
		})
	}
}

func TestGitSourcesCannotAuthorizeDeployment(t *testing.T) {
	q, _ := newTestQueue(t)
	ctx := t.Context()
	execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(1,'git','now','now');INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,created_at,updated_at) VALUES(1,1,'repo','github','now','now');INSERT INTO deployment_environments(id,name,type,config,created_at,updated_at) VALUES(1,'offline','docker','{}','now','now');INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,update_mode,target_ref,created_at,updated_at) VALUES(1,'legacy','docker',1,'git','manual','{"mode":"container"}','now','now')`)
	req := taskReq("deploy", "offline", `{"executor_id":1,"manual":true,"targets":[{"tracker_name":"git","source_id":null,"channel":null,"target":["2.3.4",null],"chart_version":null,"chart_digest":null}]}`)
	if _, err := q.Enqueue(ctx, req, time.Now()); !errors.Is(err, ErrImageSourceRequired) {
		t.Fatal(err)
	}
	execQueue(t, q, `UPDATE executors SET tracker_source_id=1,channel_name='stable';INSERT INTO executor_service_bindings(executor_id,service,tracker_source_id,channel_name,created_at,updated_at) VALUES(1,'web',1,'stable','now','now')`)
	for _, mode := range []string{"container", "docker_compose", "helm_release"} {
		execQueue(t, q, `UPDATE executors SET target_ref=json_object('mode',?)`, mode)
		if id, err := q.Enqueue(ctx, req, time.Now()); err == nil || id != 0 {
			t.Fatalf("%s accepted git binding: %d %v", mode, id, err)
		}
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM tasks`)
	eqQuery(t, q, "0", `SELECT count(*) FROM task_triggers`)
}
func TestManualImageAdmission(t *testing.T) {
	q, _ := newTestQueue(t)
	ctx := t.Context()
	now := time.Now()
	a := "sha256:" + strings.Repeat("a", 64)
	b := "sha256:" + strings.Repeat("b", 64)
	execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(1,'legacy','now','now');INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,created_at,updated_at) VALUES(1,1,'a','container','now','now'),(2,1,'b','container','now','now');INSERT INTO deployment_environments(id,name,type,config,created_at,updated_at) VALUES(1,'offline','docker','{}','now','now');INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,update_mode,target_ref,created_at,updated_at) VALUES(1,'legacy','docker',1,'legacy','manual','{"mode":"container","container_name":"offline"}','now','now')`)
	publish := func(id int64, digest string) {
		t.Helper()
		if err := q.transaction(ctx, func(tx *sql.Tx) error {
			c := selection.Candidate{Release: discovery.Release{Tag: "1.0", Name: "1.0", Version: "1.0", Commit: &digest}, Kind: "container", Digest: &digest}
			if err := saveCandidates(ctx, tx, id, "container", []string{"1.0"}, []selection.Candidate{c}, "2026-01-01"); err != nil {
				return err
			}
			return refreshSourceSelections(ctx, tx, id, "2026-01-01")
		}); err != nil {
			t.Fatal(err)
		}
	}
	req := taskReq("deploy", "offline", `{"executor_id":1,"manual":true,"targets":[{"tracker_name":"legacy","channel":null,"source_id":null,"target":["1.0","`+a+`"],"chart_digest":null,"chart_version":null}]}`)
	req.TriggerKey = point("first")
	publish(1, a)
	id := addWork(t, q, req, now)
	execQueue(t, q, `INSERT INTO source_release_observations(tracker_source_id,source_release_key,name,tag_name,version,url,commit_sha,raw_payload,observed_at,created_at,updated_at) VALUES(2,'1.0','1.0','1.0','1.0','',?,'{}','now','now','now')`, b)
	if _, err := q.Enqueue(ctx, req, now); !errors.Is(err, errInventoryBackfill) {
		t.Fatal("sibling with legacy evidence must not disappear", err)
	}
	publish(2, b)
	if _, err := q.Enqueue(ctx, req, now); !errors.Is(err, ErrChooseImageSource) {
		t.Fatal("conflict should precede trigger join", err)
	}
	publish(2, a)
	if joined := addWork(t, q, req, now); joined != id {
		t.Fatal("same image duplicated")
	}
	eqQuery(t, q, "1", `SELECT count(*) FROM tasks`)
}
