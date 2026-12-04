package sqlite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/source"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/worker"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestReleasedFetchStarted(t *testing.T) {
	base := os.Getenv("RT_FETCH_DB")
	if base == "" {
		t.Skip("requires released in-flight fetch")
	}
	ctx := t.Context()
	q, e := OpenQueue(ctx, filepath.Join(base, "delete-in-flight"))
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	var r sourceRun
	var lease float64
	e = q.db.QueryRow(`SELECT t.id,t.owner,t.lease_until,f.id,s.id FROM tasks t JOIN aggregate_trackers a ON a.name=t.target_label JOIN aggregate_tracker_sources s ON s.aggregate_tracker_id=a.id JOIN source_fetch_runs f ON f.tracker_source_id=s.id WHERE t.state='running' AND a.name='delete-in-flight' AND f.status='running'`).Scan(&r.claim.ID, &r.claim.Owner, &lease, &r.id, &r.source)
	if e != nil {
		t.Fatal(e)
	}
	q.now = func() time.Time { return time.Unix(int64(lease)-1, 0) }
	eqQuery(t, q, "0", `SELECT count(*) FROM source_refresh_requests WHERE task_id=?`, r.claim.ID)
	item := selection.Candidate{Kind: "github", Tracker: "delete-in-flight", Release: discovery.Release{Tag: "v2.0", Version: "v2.0", Name: "v2.0", Commit: point("1234")}}
	if e = q.saveSourceFetch(ctx, r, sourceFetchResult{Items: []selection.Candidate{item}, Observed: []selection.Candidate{item}, Filtered: 1}); !errors.Is(e, errFetchChanged) {
		t.Fatal(e)
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM source_release_history WHERE tracker_source_id=?`, r.source)
	eqQuery(t, q, "0", `SELECT count(*) FROM tracker_current_releases WHERE aggregate_tracker_id=(SELECT aggregate_tracker_id FROM aggregate_tracker_sources WHERE id=?)`, r.source)
	eqQuery(t, q, "0", `SELECT count(*) FROM tasks WHERE kind='deploy'`)
}

// Drive the rebuilt task through the real GitHub adapter without a live network or a deployment worker.
func exerciseReplacementFetch(t *testing.T, q *Queue, c Claim, b int64) {
	t.Helper()
	ctx := t.Context()
	calls := 0
	var lastRun int64
	wire := discoveryTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Host != "api.github.com" || !strings.HasPrefix(r.URL.Path, "/repos/org/b/") {
			t.Fatalf("unexpected upstream %s", r.URL.Path)
		}
		status := 200
		body := `[{"tag_name":"v2.0","html_url":"https://github.com/org/b/releases/v2.0"}]`
		if calls == 1 {
			status = 503
			body = ""
		} else if strings.Contains(r.URL.Path, "/commits/") {
			body = `{"sha":"1234"}`
		}
		return &http.Response{StatusCode: status, Header: http.Header{"Retry-After": []string{"90"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	h := worker.FetchHandler(q, func(ctx context.Context, c Claim) (worker.FetchOutcome, error) {
		var out worker.FetchOutcome
		run, e := q.beginSourceRun(ctx, c, b)
		if e != nil {
			return out, e
		}
		lastRun = run.id
		cfg, e := q.DiscoverySource(ctx, b)
		if e != nil {
			return out, e
		}
		rows, e := source.FetchReleases(ctx, cfg, wire, func(discovery.Release) bool { return true })
		out.End.Result, _ = json.Marshal(fields{"source_fetch_run_ids": map[int64]int64{b: run.id}})
		if e != nil {
			var httpErr *source.HTTPFailure
			if !errors.As(e, &httpErr) {
				return out, e
			}
			code := httpErr.Error()
			out.End.State, out.End.Code, out.Retryable, out.RetryAfter = "failed", &code, httpErr.Retryable(), httpErr.RetryAfter
			return out, q.failSourceFetch(ctx, run)
		}
		var items []selection.Candidate
		for _, release := range rows {
			items = append(items, selection.Candidate{Release: release, Kind: cfg.Kind, Tracker: "two-hooks"})
		}
		out.End.State = "succeeded"
		return out, q.saveSourceFetch(ctx, run, sourceFetchResult{Items: items, Observed: items, Filtered: len(items)})
	})
	before := time.Now()
	if e := h(ctx, c); e != nil {
		t.Fatal(e)
	}
	eqQuery(t, q, "retry_wait:upstream_http_503", `SELECT state||':'||error_code FROM tasks WHERE id=?`, c.ID)
	eqQuery(t, q, "failed", `SELECT status FROM source_fetch_runs WHERE id=?`, lastRun)
	eqQuery(t, q, "0", `SELECT count(*) FROM source_release_history`)
	var due float64
	if e := q.db.QueryRow(`SELECT due_at FROM tasks WHERE id=?`, c.ID).Scan(&due); e != nil || due < epoch(before.Add(90*time.Second))-0.001 {
		t.Fatal(due, e)
	}
	clock := time.Unix(int64(due)+1, 0)
	q.now = func() time.Time { return clock }
	next := take(t, q, "fetch", 1, c.ID)
	if e := h(ctx, *next); e != nil {
		t.Fatal(e)
	}
	if calls != 3 {
		t.Fatal(calls)
	}
	if id, e := q.DispatchWebhookFetch(ctx, clock); id != 0 || e != nil {
		t.Fatal(id, e)
	}
	eqQuery(t, q, "2:succeeded", `SELECT attempts||':'||state FROM tasks WHERE id=?`, c.ID)
	eqQuery(t, q, "2", `SELECT count(*) FROM source_fetch_runs WHERE tracker_source_id=?`, b)
	eqQuery(t, q, "0", `SELECT count(*) FROM source_fetch_runs WHERE tracker_source_id<>?`, b)
	eqQuery(t, q, "1", `SELECT count(*) FROM source_release_history WHERE tracker_source_id=?`, b)
	eqQuery(t, q, fmt.Sprint("completed:", lastRun), `SELECT state||':'||source_fetch_run_id FROM source_refresh_requests WHERE task_id=?`, c.ID)
	eqQuery(t, q, strconv.FormatInt(c.ID, 10), `SELECT task_id FROM task_attempts WHERE owner=?`, next.Owner)
}
