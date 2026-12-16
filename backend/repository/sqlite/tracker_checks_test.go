package sqlite

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/source"
	"github.com/dalamudx/ReleaseTracker/backend/internal/worker"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/fetch"
)

func TestTrackerUpstreamDiagnostic(t *testing.T) {
	q, _ := newTestQueue(t)
	ctx := t.Context()
	execQueue(t, q, `UPDATE credentials SET type='github' WHERE name='synthetic'`)
	execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(71,'cli','2026-01-01T00:00:00','2026-01-01T00:00:00');
	INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,credential_name,source_config,created_at,updated_at)
	VALUES(10,71,'github','github','synthetic','{"repo":"cli/cli1","fetch_mode":"graphql_first"}','2026-01-01T00:00:00','2026-01-01T00:00:00')`)
	id, err := q.EnqueueFetch(ctx, FetchRequest{Tracker: "cli", Mode: "manual"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	read := source.ReleaseReader(discoveryTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/graphql" {
			t.Fatal(req.URL.Path)
		}
		body := `{"errors":[{"type":"NOT_FOUND","path":["repository"],"message":"Could not resolve cli/cli1","debug":"private"}]}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	}))
	if err := worker.FetchHandler(q, fetch.Execute(q, read))(ctx, *take(t, q, "fetch", 1, id)); err != nil {
		t.Fatal(err)
	}
	eqQuery(t, q, "github_repository_not_found", `SELECT error_code FROM tasks WHERE id=?`, id)
	eqQuery(t, q, "github", `SELECT json_extract(result,'$.source_failures[0].source_key') FROM tasks WHERE id=?`, id)
	eqQuery(t, q, "Could not resolve cli/cli1", `SELECT json_extract(result,'$.source_failures[0].upstream.message') FROM task_attempts WHERE task_id=?`, id)
	eqQuery(t, q, "0", `SELECT instr(result,'private') FROM tasks WHERE id=?`, id)
	tx, err := q.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	item, err := trackerDetail(ctx, tx, "cli")
	if err != nil {
		t.Fatal(err)
	}
	c := item["status"].(fields)["source_checks"].([]trackerSourceCheck)[0]
	if c.TaskID != id || c.Upstream == nil || c.Upstream.Code != "NOT_FOUND" || c.Upstream.Message != "Could not resolve cli/cli1" {
		t.Fatal(c)
	}
}

func TestTrackerChecks(t *testing.T) {
	q, _ := newTestQueue(t)
	ctx := t.Context()
	execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(71,'checks','2026-01-01T00:00:00','2026-01-01T00:00:00');
	INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_rank,source_key,source_type,source_config,created_at,updated_at) VALUES
	(10,71,1,'a','github','{"repo":"org/a"}','2026-01-01T00:00:00','2026-01-01T00:00:00'),(11,71,2,'b','github','{"repo":"org/b"}','2026-01-01T00:00:00','2026-01-01T00:00:00');
	INSERT INTO source_fetch_runs(id,tracker_source_id,trigger_mode,started_at,finished_at,status,error_message,created_at) VALUES
	(41,10,'manual','2026-01-02T00:00:00','2026-01-02T00:00:05','failed','private diagnostic','2026-01-02T00:00:00'),
	(42,11,'manual','2026-01-02T00:00:00','2026-01-02T00:00:06','success',NULL,'2026-01-02T00:00:00')`)
	id, err := q.EnqueueFetch(ctx, FetchRequest{Tracker: "checks", Mode: "manual", SourceIDs: []int64{10}}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	read := func() fields {
		t.Helper()
		tx, err := q.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		item, err := trackerDetail(ctx, tx, "checks")
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.Marshal(item)
		if strings.Contains(string(b), "private") {
			t.Fatal("leaked raw diagnostic")
		}
		return item["status"].(fields)
	}
	if a := read()["active_checks"].([]activeTrackerCheck)[0]; a.State != "queued" || a.TaskID != id || len(a.SourceIDs) != 1 || a.SourceIDs[0] != 10 {
		t.Fatal(a)
	}
	execQueue(t, q, `UPDATE tasks SET state='retry_wait',error_code='upstream_http_503',result='{"source_fetch_run_ids":{"10":41},"source_failures":[{"source_id":10,"code":"upstream_http_503","message":"private","upstream":{"status":503,"message":"Not available","headers":"private"}}]}' WHERE id=?`, id)
	s := read()
	c := s["source_checks"].([]trackerSourceCheck)
	if len(c) != 2 || c[0].Error != "upstream_http_503" || c[0].TaskID != id || c[0].Upstream == nil || c[0].Upstream.Message != "Not available" || c[0].Upstream.Status != 503 || c[1].Error != "" || c[1].Upstream != nil || s["active_checks"].([]activeTrackerCheck)[0].Error != c[0].Error {
		t.Fatal(s)
	}
	execQueue(t, q, `UPDATE tasks SET state='failed',cleared_at=1 WHERE id=?`, id)
	if s = read(); s["active_checks"] != nil || s["source_checks"].([]trackerSourceCheck)[0].TaskID != 0 {
		t.Fatal(s)
	}
	execQueue(t, q, `INSERT INTO source_fetch_runs(tracker_source_id,trigger_mode,started_at,finished_at,status,created_at) VALUES(10,'manual','2026-01-03T00:00:00','2026-01-03T00:00:01','success','2026-01-03T00:00:00')`)
	if c := read()["source_checks"].([]trackerSourceCheck)[0]; c.Error != "" || c.TaskID != 0 || c.Upstream != nil {
		t.Fatal(c)
	}
}
