package sqlite

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/source"
	"github.com/dalamudx/ReleaseTracker/backend/internal/worker"
	uc "github.com/dalamudx/ReleaseTracker/backend/usecase/fetch"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/notifications"
)

func TestScheduledTrackerIntervals(t *testing.T) {
	q, _ := newTestQueue(t)
	now := time.Now()
	execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(1,'fast','now','now'),(2,'slow','now','now');
	INSERT INTO aggregate_tracker_sources(aggregate_tracker_id,source_type,source_key,source_config,created_at,updated_at) SELECT id,'container','image','{"registry":"registry.invalid","image":"nginx"}','now','now' FROM aggregate_trackers;
	INSERT INTO trackers(name,type,interval,created_at,updated_at) VALUES('fast','container',5,'now','now'),('slow','container',360,'now','now');
	INSERT INTO tracker_status(name,type,enabled,last_check) VALUES('fast','container',1,?),('slow','container',1,?)`, fetchStamp(now.Add(-6*time.Minute)), fetchStamp(now.Add(-61*time.Minute)))
	for _, step := range []struct {
		at   time.Time
		want int
	}{{now, 1}, {now, 0}, {now.Add(6 * time.Hour), 1}} {
		if n, err := q.EnqueueScheduledTrackers(t.Context(), step.at); err != nil || n != step.want {
			t.Fatalf("scheduled %d, want %d: %v", n, step.want, err)
		}
	}
	eqQuery(t, q, "fast", `SELECT target_label FROM tasks ORDER BY id LIMIT 1`)
}

func TestFetchToDesiredQueue(t *testing.T) {
	t.Parallel()
	q, dir := newTestQueue(t)
	ctx := t.Context()
	execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(71,'edge','2026-01-01T00:00:00','2026-01-01T00:00:00');INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_type,source_key,source_config,created_at,updated_at) VALUES(10,71,'container','image','{"registry":"registry.invalid","image":"nginx"}','2026-01-01T00:00:00','2026-01-01T00:00:00');INSERT INTO deployment_environments(id,name,type,enabled,config,created_at,updated_at) VALUES(1,'isolated','docker',1,'{"socket":"unix:///not-mounted/docker.sock"}','2026-01-01T00:00:00','2026-01-01T00:00:00');INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,tracker_source_id,channel_name,enabled,update_mode,target_ref,created_at,updated_at) VALUES(1,'demo','docker',1,'edge',10,'stable',1,'immediate','{"mode":"container","container_name":"nginx"}','2026-01-01T00:00:00','2026-01-01T00:00:00')`)
	delivered := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		delivered <- string(body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	if _, err := q.CreateNotifier(ctx, notifications.CreateInput{Name: "updates", Type: "webhook", URL: srv.URL, Enabled: true, Events: []string{"new_release", "republish"}}); err != nil {
		t.Fatal(err)
	}
	execQueue(t, q, `UPDATE executors SET health_check='{"readiness_enabled":true}' WHERE id=1`)
	digest := "sha256:" + strings.Repeat("a", 64)
	wire := discoveryTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "registry.invalid" {
			t.Fatal("non-fixture registry")
		}
		h := http.Header{}
		body := ""
		switch r.Method + " " + r.URL.Path {
		case "GET /v2/":
		case "GET /v2/nginx/tags/list":
			body = `{"tags":["1.0"]}`
		case "HEAD /v2/nginx/manifests/1.0":
			h.Set("Docker-Content-Digest", digest)
		default:
			t.Fatal("unexpected registry operation", r.Method, r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: h}, nil
	})
	now := time.Now()
	var deploy int64
	count := 0
	prior := map[string]int64{}
	for step, letter := range []string{"a", "a", "b", "a", "b", "a", "a"} {
		digest = "sha256:" + strings.Repeat(letter, 64)
		mode := "scheduled"
		if step == 0 {
			mode = "manual"
		}
		q.now = func() time.Time { return now }
		id, e := q.EnqueueFetch(ctx, FetchRequest{Tracker: "edge", Mode: mode}, now)
		if e != nil {
			t.Fatal(e)
		}
		claim := take(t, q, "fetch", 1, id)
		execute := uc.Execute(q, source.ReleaseReader(wire))
		h := worker.FetchHandler(q, execute)
		if step == 0 { // Stop after publication and dispatch but before the fetch worker records its own terminal state.
			interrupted := errors.New("simulated worker stop")
			crash := worker.FetchHandler(q, func(ctx context.Context, c Claim) (worker.FetchOutcome, error) {
				out, e := execute(ctx, c)
				if e != nil {
					return out, e
				}
				if out.End.State != "succeeded" {
					t.Fatal(out)
				}
				return out, interrupted
			})
			if e = crash(ctx, *claim); !errors.Is(e, interrupted) {
				t.Fatal(e)
			}
			eqQuery(t, q, "running", `SELECT state FROM tasks WHERE id=?`, id)
			first, e := q.DispatchDesired(ctx, now)
			if e != nil || first == 0 {
				t.Fatal(first, e)
			}
			q.Close()
			q, e = OpenQueue(ctx, dir)
			if e != nil {
				t.Fatal(e)
			}
			defer q.Close()
			q.now = func() time.Time { return now }
			if n, e := q.RecoverExpired(ctx, true); n != 1 || e != nil {
				t.Fatal(n, e)
			}
			eqQuery(t, q, "interrupted", `SELECT state FROM task_attempts WHERE task_id=?`, id)
			h = worker.FetchHandler(q, uc.Execute(q, source.ReleaseReader(wire)))
			retry := take(t, q, "fetch", 1, id)
			if e = h(ctx, *retry); e != nil {
				t.Fatal(e)
			}
			eqQuery(t, q, "queued:source_cooldown:1", `SELECT state||':'||error_code||':'||attempts FROM tasks WHERE id=?`, id)
			now = now.Add(31 * time.Second)
			claim = take(t, q, "fetch", 1, id)
			eqQuery(t, q, "1", `SELECT count(*) FROM task_triggers WHERE task_id=?`, first)
		}
		if e = h(ctx, *claim); e != nil {
			t.Fatal(e)
		}
		wantState := "succeeded"
		if step == 0 || step == 1 || step == 6 {
			wantState = "no_change"
		}
		eqQuery(t, q, wantState, `SELECT state FROM tasks WHERE id=?`, id)
		eqQuery(t, q, "1.0", `SELECT last_version FROM tracker_status WHERE name='edge' AND error IS NULL`)
		if step <= 2 {
			outbox := notifications.OutboxWorker{Store: q, Clock: func() float64 { return epoch(now) }, Deliverer: notifications.Deliverer{Sender: synthSender{client: srv.Client()}, Renderer: directTplRenderer{}}}
			worked, err := outbox.DeliverOneRelease(ctx)
			if err != nil || worked != (step != 1) {
				t.Fatalf("step %d: release delivery %v: %v", step, worked, err)
			}
			if worked {
				want := []string{"new_release", "", "republish"}[step]
				select {
				case body := <-delivered:
					if !strings.Contains(body, want) || !strings.Contains(body, "1.0") {
						t.Fatalf("expected %s for 1.0: %s", want, body)
					}
				default:
					t.Fatal("webhook not received")
				}
			}
		}
		q.Close()
		q, e = OpenQueue(ctx, dir)
		if e != nil {
			t.Fatal(e)
		}
		defer q.Close()
		// Confirm B without dispatching it before the next check.
		if step == 2 {
			now = now.Add(time.Minute)
			continue
		}
		got, e := q.DispatchDesired(ctx, now)
		if e != nil || got == 0 {
			t.Fatal(got, e)
		}
		repeat := step == 1 || step == 6
		if repeat {
			if got != deploy {
				t.Fatal("duplicate deployment", step, deploy, got)
			}
		} else {
			if got <= deploy {
				t.Fatal("old task reused", step, deploy, got)
			}
			count++
			if previous := prior[digest]; previous != 0 {
				eqQuery(t, q, strconv.FormatInt(previous, 10), `SELECT json_extract(payload,'$.desired_after_task_id') FROM tasks WHERE id=?`, got)
				eqQuery(t, q, "0", `SELECT count(*) FROM deployment_plans WHERE task_id=?`, got)
			}
			prior[digest] = got
		}
		deploy = got
		if step == 0 {
			plan(t, q, got)
		}
		if step == 3 {
			eqQuery(t, q, "1", `SELECT count(*) FROM deployment_plans WHERE state='superseded'`)
		}
		eqQuery(t, q, digest, `SELECT json_extract(payload,'$.targets[0].target[1]') FROM tasks WHERE id=? AND state='queued' AND attempts=0`, deploy)
		eqQuery(t, q, strconv.Itoa(count), `SELECT count(*) FROM tasks WHERE kind='deploy'`)
		now = now.Add(time.Minute)
	}
	eqQuery(t, q, "1", `SELECT count(*) FROM task_triggers WHERE task_id=?`, deploy)
	eqQuery(t, q, "0", `SELECT count(*) FROM executor_run_history`)
	checkWriteBoundary(t, q, dir, deploy, now)
}
