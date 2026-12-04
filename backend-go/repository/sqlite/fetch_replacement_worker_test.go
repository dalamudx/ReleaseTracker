package sqlite

import (
	"context"
	"database/sql"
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

func cloneFetchSnapshot(t *testing.T, q *Queue, dir string) string {
	t.Helper()
	tmp := t.TempDir()
	execQueue(t, q, `VACUUM INTO ?`, filepath.Join(tmp, "releases.db"))
	key, e := os.ReadFile(filepath.Join(dir, "system-secrets.json"))
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(tmp, "system-secrets.json"), key, 0600); e != nil {
		t.Fatal(e)
	}
	return tmp
}
func TestReleasedFetchStarted(t *testing.T) {
	base := os.Getenv("RT_FETCH_DB")
	if base == "" {
		t.Skip("requires released in-flight fetch")
	}
	for _, label := range []string{"delete-in-flight", "disable-in-flight"} {
		t.Run(label, func(t *testing.T) {
			ctx := t.Context()
			q, e := OpenQueue(ctx, filepath.Join(base, label))
			if e != nil {
				t.Fatal(e)
			}
			defer q.Close()
			var r sourceRun
			var lease float64
			var parent int64
			e = q.db.QueryRow(`SELECT t.id,t.owner,t.lease_until,f.id,s.id,a.id FROM tasks t JOIN aggregate_trackers a ON a.name=t.target_label JOIN aggregate_tracker_sources s ON s.aggregate_tracker_id=a.id JOIN source_fetch_runs f ON f.tracker_source_id=s.id WHERE t.state='running' AND a.name=? AND f.status='running'`, label).Scan(&r.claim.ID, &r.claim.Owner, &lease, &r.id, &r.source, &parent)
			if e != nil {
				t.Fatal(e)
			}
			r.claim.Kind = "fetch"
			clock := time.Unix(int64(lease)-1, 0)
			q.now = func() time.Time { return clock }
			eqQuery(t, q, "0", `SELECT count(*) FROM repository_webhooks WHERE tracker_source_id=? AND enabled`, r.source)
			dir := filepath.Join(base, label)
			t.Run("retry_requires_new_admission", func(t *testing.T) {
				copy, e := OpenQueue(ctx, cloneFetchSnapshot(t, q, dir))
				if e != nil {
					t.Fatal(e)
				}
				defer copy.Close()
				copy.now = q.now
				if e = copy.failSourceFetch(ctx, r); e != nil {
					t.Fatal(e)
				}
				if ok, e := copy.Finish(ctx, r.claim, Completion{State: "retry_wait"}); !ok || e != nil {
					t.Fatal(ok, e)
				}
				execQueue(t, copy, `UPDATE tasks SET due_at=? WHERE id<>? AND state IN ('queued','retry_wait')`, epoch(clock.Add(time.Hour)), r.claim.ID)
				retry := take(t, copy, "fetch", 1, r.claim.ID)
				if retry.Owner == r.claim.Owner {
					t.Fatal("owner was reused")
				}
				d, e := copy.PrepareFetch(ctx, *retry)
				if e != nil || d == nil || d.State != "superseded" {
					t.Fatal(d, e)
				}
				if n, e := copy.StartAttempt(ctx, *retry); n != 0 || !errors.Is(e, errFetchChanged) {
					t.Fatal(n, e)
				}
				eqQuery(t, copy, "1", `SELECT count(*) FROM task_attempts WHERE task_id=?`, r.claim.ID)
			})
			item := selection.Candidate{Kind: "github", Tracker: label, Release: discovery.Release{Tag: "v2.0", Version: "v2.0", Name: "v2.0", URL: "https://github.com/org/" + label + "/releases/v2.0", Commit: point("1234")}}
			if e = q.saveSourceFetch(ctx, r, sourceFetchResult{Items: []selection.Candidate{item}, Observed: []selection.Candidate{item}, Filtered: 1}); e != nil {
				t.Fatal(e)
			}
			eqQuery(t, q, "success", `SELECT status FROM source_fetch_runs WHERE id=?`, r.id)
			e = q.transaction(ctx, func(tx *sql.Tx) error {
				var h int64
				if e := tx.QueryRowContext(ctx, `SELECT id FROM source_release_history WHERE tracker_source_id=? AND commit_sha=?`, r.source, *item.Commit).Scan(&h); e != nil {
					return e
				}
				_, _, e := upsertTrackerHistory(ctx, tx, parent, item, h, nil, fetchStamp(clock))
				return e
			})
			if e != nil {
				t.Fatal(e)
			}
			runs := []sourceRun{r}
			if ok, e := q.publishFetch(ctx, r.claim, nil); ok || e == nil {
				t.Fatal("missing run", ok, e)
			}
			execQueue(t, q, `UPDATE aggregate_trackers SET enabled=0 WHERE id=?`, parent)
			if ok, e := q.publishFetch(ctx, r.claim, runs); ok || !errors.Is(e, errFetchChanged) {
				t.Fatal("disabled tracker", ok, e)
			}
			execQueue(t, q, `UPDATE aggregate_trackers SET enabled=1 WHERE id=?`, parent)
			calls := 0
			q.now = func() time.Time {
				calls++
				if calls == 1 {
					return clock
				}
				return clock.Add(time.Minute)
			}
			if ok, e := q.publishFetch(ctx, r.claim, runs); ok || !errors.Is(e, errFetchLease) {
				t.Fatal("lease expired at commit", ok, e)
			}
			eqQuery(t, q, "0", `SELECT count(*) FROM tracker_current_releases WHERE aggregate_tracker_id=?`, parent)
			q.now = func() time.Time { return clock }
			if ok, e := q.publishFetch(ctx, r.claim, runs); !ok || e != nil {
				t.Fatal(ok, e)
			}
			eqQuery(t, q, "v2.0", `SELECT tag_name FROM tracker_current_releases WHERE aggregate_tracker_id=?`, parent)
			preview, e := OpenPreview(ctx, cloneFetchSnapshot(t, q, dir))
			if e != nil {
				t.Fatal(e)
			}
			defer preview.Close()
			view, e := preview.Current(ctx, label, nil)
			if e != nil {
				t.Fatal(e)
			}
			latest, ok := view["latest_release"].(fields)
			if !ok || latest["tag_name"] != "v2.0" {
				t.Fatalf("published release not visible: %v", view)
			}
			result, _ := json.Marshal(fields{"source_fetch_run_ids": map[int64]int64{r.source: r.id}, "latest_version": "v2.0"})
			if ok, e := q.Finish(ctx, r.claim, Completion{State: "succeeded", Result: result}); !ok || e != nil {
				t.Fatal(ok, e)
			}
			eqQuery(t, q, "succeeded", `SELECT state FROM task_attempts WHERE task_id=? AND owner=?`, r.claim.ID, r.claim.Owner)
			if label == "delete-in-flight" {
				eqQuery(t, q, "0", `SELECT count(*) FROM source_refresh_requests WHERE task_id=?`, r.claim.ID)
			}
			eqQuery(t, q, "0", `SELECT count(*) FROM tasks WHERE kind='deploy'`)
		})
	}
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
