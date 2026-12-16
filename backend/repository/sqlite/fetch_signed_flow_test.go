package sqlite

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"github.com/dalamudx/ReleaseTracker/backend/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/source"
	"github.com/dalamudx/ReleaseTracker/backend/internal/worker"
	uc "github.com/dalamudx/ReleaseTracker/backend/usecase/fetch"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/notifications"
	hook "github.com/dalamudx/ReleaseTracker/backend/usecase/webhook"
	"github.com/gin-gonic/gin"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReleasedFetchSignedFlow(t *testing.T) {
	base := os.Getenv("RT_FETCH_DB")
	if base == "" {
		t.Skip("requires the released two-source webhook database")
	}
	ctx := t.Context()
	dir := filepath.Join(base, "signed-flow")
	now := time.Now().Add(time.Minute)
	open := func() *Queue {
		q, e := OpenQueue(ctx, dir)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { q.Close() })
		q.now = func() time.Time { return now }
		return q
	}
	q := open()
	notif, err := q.CreateNotifier(ctx, notifications.CreateInput{Name: "verified image", Type: "webhook", URL: "https://notify.invalid", Enabled: true, Events: []string{"republish"}})
	if err != nil {
		t.Fatal(err)
	}
	var hookID string
	var image int64
	if e := q.db.QueryRow(`SELECT h.id,i.id FROM repository_webhooks h JOIN aggregate_tracker_sources s ON s.id=h.tracker_source_id JOIN aggregate_trackers t ON t.id=s.aggregate_tracker_id JOIN aggregate_tracker_sources i ON i.aggregate_tracker_id=t.id AND i.source_type='container' WHERE t.name='hook-check'`).Scan(&hookID, &image); e != nil {
		t.Fatal(e)
	}
	execQueue(t, q, `UPDATE tasks SET due_at=9999999999 WHERE state IN ('queued','retry_wait');INSERT INTO deployment_environments(id,name,type,enabled,config,created_at,updated_at) VALUES(1,'isolated','docker',1,'{"socket":"unix:///not-mounted/docker.sock"}','now','now');INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,tracker_source_id,channel_name,enabled,update_mode,target_ref,created_at,updated_at) VALUES(1,'demo','docker',1,'hook-check',?,'stable',1,'immediate','{"mode":"container","container_name":"nginx"}','now','now')`, image)
	route := gin.New()
	route.POST("/api/webhooks/repository/:hook_id", controller.RepositoryWebhook(&hook.Receiver{Store: q}))
	send := func(valid bool) int {
		const body = `{"action":"completed","repository":{"html_url":"https://github.com/org/check"},"workflow_run":{"status":"completed","conclusion":"success","head_branch":"refs/tags/1.2.3","id":7,"path":"build"}}`
		req := httptest.NewRequest("POST", "/api/webhooks/repository/"+hookID, strings.NewReader(body))
		req.Header.Set("X-Github-Event", "workflow_run")
		req.Header.Set("X-Github-Delivery", "synthetic-signed-flow")
		key := "synthetic-receipt-proof"
		if !valid {
			key = "wrong"
		}
		mac := hmac.New(sha256.New, []byte(key))
		mac.Write([]byte(body))
		req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		w := httptest.NewRecorder()
		route.ServeHTTP(w, req)
		return w.Code
	}
	if n := send(false); n != 401 {
		t.Fatal(n)
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM source_refresh_requests`)
	if n := send(true); n != 202 {
		t.Fatal(n)
	}
	if n := send(true); n != 200 {
		t.Fatal(n)
	}
	id, e := q.DispatchWebhookFetch(ctx, now)
	if id == 0 || e != nil {
		t.Fatal(id, e)
	}
	eqQuery(t, q, "2", `SELECT count(*) FROM source_refresh_requests WHERE task_id=?`, id)
	sha := "sha256:" + strings.Repeat("a", 64)
	failGit := false
	wire := discoveryTransport(func(req *http.Request) (*http.Response, error) {
		body := ""
		status := 200
		header := http.Header{}
		switch req.URL.Host + req.URL.Path {
		case "api.github.com/repos/org/check/releases":
			if failGit {
				status = 503
			} else {
				body = `[{"tag_name":"v1.2.3","name":"Release","html_url":"https://github.com/org/check/releases/v1.2.3"}]`
			}
		case "api.github.com/repos/org/check/commits/v1.2.3":
			body = `{"sha":"a1"}`
		case "registry.invalid/v2/":
		case "registry.invalid/v2/nginx/tags/list":
			body = `{"tags":["latest","1.2.3","1.0"]}`
		case "registry.invalid/v2/nginx/manifests/latest", "registry.invalid/v2/nginx/manifests/1.0", "registry.invalid/v2/nginx/manifests/1.2.3":
			if req.Method != "HEAD" {
				t.Fatal(req.Method)
			}
			header.Set("Docker-Content-Digest", sha)
		default:
			t.Fatal(req.Method, req.URL)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: header}, nil
	})
	read := source.ReleaseReader(wire)
	run := func(id int64) {
		t.Helper()
		c := take(t, q, "fetch", 1, id)
		if e := worker.FetchHandler(q, uc.Execute(q, read))(ctx, *c); e != nil {
			t.Fatal(e)
		}
	}
	run(id)
	eqQuery(t, q, "succeeded", `SELECT state FROM tasks WHERE id=?`, id)
	deploy, e := q.DispatchDesired(ctx, now)
	if e != nil || deploy == 0 {
		t.Fatal(deploy, e)
	}
	eqQuery(t, q, sha, `SELECT json_extract(payload,'$.targets[0].target[1]') FROM tasks WHERE id=?`, deploy)
	q.Close()
	q = open()
	for range 2 {
		if n, e := q.DispatchWebhookFetch(ctx, now); n != 0 || e != nil {
			t.Fatal(n, e)
		}
	}
	eqQuery(t, q, "2", `SELECT count(*) FROM source_refresh_requests WHERE task_id=? AND state='completed' AND source_fetch_run_id IS NOT NULL`, id)
	eqQuery(t, q, "1", `SELECT count(*) FROM tasks WHERE kind='deploy'`)
	now = now.Add(time.Minute)
	failGit = true
	sha = "sha256:" + strings.Repeat("b", 64)
	partial, e := q.EnqueueFetch(ctx, FetchRequest{Tracker: "hook-check", Mode: "manual"}, now)
	if e != nil {
		t.Fatal(e)
	}
	run(partial)
	eqQuery(t, q, "retry_wait", `SELECT state FROM tasks WHERE id=?`, partial)
	eqQuery(t, q, "0", `SELECT count(*) FROM release_notification_outbox WHERE notifier_id=?`, notif.ID)
	eqQuery(t, q, "v1.2.3", `SELECT last_version FROM tracker_status WHERE name='hook-check'`)
	eqQuery(t, q, "1", `SELECT count(*) FROM source_release_history WHERE tracker_source_id=? AND digest=?`, image, sha)
	if got, err := q.DispatchDesired(ctx, now); got != 0 || err != errStaleDesired {
		t.Fatalf("stale target not rejected: %d %v", got, err)
	}
	eqQuery(t, q, "1", `SELECT count(*) FROM tasks WHERE kind='deploy'`)
	now = now.Add(10 * time.Minute)
	failGit = false
	run(partial)
	eqQuery(t, q, "1", `SELECT count(*) FROM release_notification_outbox WHERE notifier_id=? AND event='republish'`, notif.ID)
	next, e := q.DispatchDesired(ctx, now)
	if e != nil || next <= deploy {
		t.Fatal("missing new confirmed deployment", next, e)
	}
	eqQuery(t, q, "2", `SELECT count(*) FROM tasks WHERE kind='deploy'`)
	eqQuery(t, q, sha, `SELECT json_extract(payload,'$.targets[0].target[1]') FROM tasks WHERE id=?`, next)
	eqQuery(t, q, "2", `SELECT count(*) FROM tasks WHERE kind='deploy'`)
	if again, e := q.DispatchDesired(ctx, now); e != nil || again != 0 {
		t.Fatal("expected no due revision", again, e)
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM executor_run_history`)
	eqQuery(t, q, "0", `SELECT count(*) FROM pragma_foreign_key_check`)
}
