package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/outboundhttp"
	rtpl "github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/templates"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/notifications"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/templates"
	"github.com/gin-gonic/gin"
)

type synthSender struct {
	client *http.Client
}

func (s synthSender) PostJSON(ctx context.Context, rawURL string, body []byte) (outboundhttp.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, bytes.NewReader(body))
	if err != nil {
		return outboundhttp.Response{}, outboundhttp.ErrDestination
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return outboundhttp.Response{}, ctx.Err()
		}
		return outboundhttp.Response{}, outboundhttp.ErrNetwork
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return outboundhttp.Response{Status: resp.StatusCode, Body: b, RetryAfter: resp.Header.Get("Retry-After")}, nil
}

type directTplRenderer struct{}

func (directTplRenderer) RenderMany(_ context.Context, title, body string, contexts []map[string]any) ([]rtpl.RenderedPair, error) {
	return rtpl.RenderBatch(rtpl.RenderRequest{Title: title, Body: body, Contexts: contexts})
}

func TestOutboxesDedupeRetryBudgetCrashRestartAndNonBlockingTx(t *testing.T) {
	q, dir := newTestQueue(t)

	var statusCode atomic.Int32
	statusCode.Store(200)
	blockCh := make(chan struct{})
	var blockOnSend atomic.Bool
	var mu sync.Mutex
	var received []map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if blockOnSend.Load() {
			select {
			case <-blockCh:
			case <-r.Context().Done():
				return
			}
		}
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		mu.Lock()
		received = append(received, m)
		mu.Unlock()
		w.WriteHeader(int(statusCode.Load()))
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	defer close(blockCh)

	now := 1_700_000_000.0
	clock := func() float64 { return now }

	// Seed custom template + subscribed notifier.
	tpl, err := q.SaveNotificationTemplate(t.Context(), templates.Template{
		Name:         "SnapTpl",
		Title:        templates.DefaultTitle,
		Body:         "Original {{ locale }}",
		Translations: map[string]map[string]string{},
		Revision:     1,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	n, err := q.CreateNotifier(t.Context(), notifications.CreateInput{
		Name:       "Primary",
		Type:       "webhook",
		URL:        srv.URL + "/hook",
		Events:     []string{"new_release", "executor_run_success", "executor_approval_required"},
		Enabled:    true,
		Language:   "zh",
		TemplateID: tpl.ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	deliverer := notifications.Deliverer{
		Sender:   synthSender{client: srv.Client()},
		Renderer: directTplRenderer{},
		Sleep:    func(context.Context, time.Duration) error { return nil },
	}
	worker := &notifications.OutboxWorker{Store: q, Deliverer: deliverer, Clock: clock}

	// 1. Business transaction writes executor intent without waiting on blocked delivery.
	blockOnSend.Store(true)
	execQueue(t, q, `INSERT INTO runtime_connections(id,name,type,config,created_at,updated_at) VALUES(1,'c','docker','{}','2026-01-01','2026-01-01')`)
	execQueue(t, q, `INSERT INTO executors(id,name,runtime_type,runtime_connection_id,tracker_name,enabled,update_mode,target_ref,created_at,updated_at) VALUES(1,'ex','docker',1,'tr',1,'immediate','{}','2026-01-01','2026-01-01')`)
	execQueue(t, q, `INSERT INTO executor_run_history(id,executor_id,from_version,to_version,status,started_at,created_at) VALUES(42,1,'1.0','2.0','success','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`)

	txStart := time.Now()
	err = q.transaction(t.Context(), func(tx *sql.Tx) error {
		payload := map[string]any{
			"entity":        "executor_run",
			"run_id":        42,
			"executor_id":   1,
			"executor_name": "ex",
			"tracker_name":  "tr",
			"runtime_type":  "docker",
			"status":        "success",
			"from_version":  "1.0",
			"to_version":    "2.0",
		}
		if err := WriteExecutorNotificationIntentTx(t.Context(), tx, payload, false, "UTC", now); err != nil {
			return err
		}
		// Duplicate write in same tx is ignored via UNIQUE(run_id, final_result).
		return WriteExecutorNotificationIntentTx(t.Context(), tx, payload, false, "UTC", now)
	})
	if err != nil || time.Since(txStart) > time.Second {
		t.Fatalf("business tx must commit immediately without waiting for network: err=%v elapsed=%v", err, time.Since(txStart))
	}
	mu.Lock()
	if len(received) != 0 {
		t.Fatalf("business tx must not perform network delivery, got %d requests", len(received))
	}
	mu.Unlock()

	// 2. Expand freezes template snapshot; survives template edit, language change, and DB restart!
	expanded, err := worker.ExpandOneExecutorIntent(t.Context())
	if err != nil || !expanded {
		t.Fatalf("expand executor intent failed: expanded=%v err=%v", expanded, err)
	}
	if _, err := q.SaveNotificationTemplate(t.Context(), templates.Template{
		Name:         tpl.Name,
		Title:        tpl.Title,
		Body:         "Changed {{ locale }}",
		Translations: map[string]map[string]string{},
		Revision:     1,
	}, tpl.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := q.UpdateNotifier(t.Context(), n.ID, notifications.UpdateInput{HasLanguage: true, Language: "en"}); err != nil {
		t.Fatal(err)
	}

	// Simulate crash mid-delivery: cancel context while receiver is blocked, leaving row in 'sending'.
	cancelCtx, cancel := context.WithCancel(t.Context())
	go func() {
		time.Sleep(40 * time.Millisecond)
		cancel()
	}()
	_, err = worker.DeliverOneExecutor(cancelCtx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled during interrupted send, got %v", err)
	}
	var st string
	var attempts int
	if err := q.db.QueryRow("SELECT status,attempts FROM executor_notification_outbox WHERE run_id=42").Scan(&st, &attempts); err != nil {
		t.Fatal(err)
	}
	if st != "sending" || attempts != 1 {
		t.Fatalf("expected row stuck in sending attempts=1 after crash, got %s %d", st, attempts)
	}

	// Close & reopen DB (crash restart), recover 'sending', unblock receiver -> delivers frozen snapshot once.
	q.Close()
	q2, err := OpenQueue(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer q2.Close()
	blockOnSend.Store(false)
	worker2 := &notifications.OutboxWorker{Store: q2, Deliverer: deliverer, Clock: clock}
	if err := q2.RecoverExecutorSending(t.Context(), now, notifications.MaxAttempts); err != nil {
		t.Fatal(err)
	}
	ok, err := worker2.DeliverOneExecutor(t.Context())
	if err != nil || !ok {
		t.Fatalf("deliver after crash restart failed: ok=%v err=%v", ok, err)
	}
	mu.Lock()
	if len(received) != 1 {
		t.Fatalf("expected 1 delivered payload after restart, got %d", len(received))
	}
	bodyText, _ := received[0]["content"].(string)
	tplMeta, _ := received[0]["template"].(map[string]any)
	mu.Unlock()
	if !strings.Contains(bodyText, "Original zh") || strings.Contains(bodyText, "Changed") || tplMeta["revision"].(float64) != 1 {
		t.Fatalf("snapshot did not survive edit/language/restart: content=%q meta=%#v", bodyText, tplMeta)
	}

	// 3. Release outbox deduplication + exact 4-attempt retry budget & backoff schedule.
	relID := int64(9)
	rel := templates.SamplePayload("new_release", "normal").(templates.ReleasePayload)
	ins1, err := worker2.EnqueueReleaseNotification(t.Context(), "new_release", &relID, rel)
	if err != nil || ins1 != 1 {
		t.Fatalf("first release enqueue expected 1, got %d err=%v", ins1, err)
	}
	ins2, err := worker2.EnqueueReleaseNotification(t.Context(), "new_release", &relID, rel)
	if err != nil || ins2 != 0 {
		t.Fatalf("duplicate release enqueue must be ignored, got %d err=%v", ins2, err)
	}
	statusCode.Store(500)
	expectedDelays := []float64{30, 120, 600}
	for attempt := 1; attempt <= 4; attempt++ {
		worked, err := worker2.DeliverOneRelease(t.Context())
		if err != nil || !worked {
			t.Fatalf("attempt %d expected work, got worked=%v err=%v", attempt, worked, err)
		}
		if attempt < 4 {
			// Before backoff elapses, nothing is claimable.
			now += expectedDelays[attempt-1] - 1
			workedEarly, err := worker2.DeliverOneRelease(t.Context())
			if err != nil || workedEarly {
				t.Fatalf("attempt %d claimed before backoff elapsed", attempt)
			}
			now += 1
		}
	}
	if err := q2.db.QueryRow("SELECT status,attempts FROM release_notification_outbox").Scan(&st, &attempts); err != nil {
		t.Fatal(err)
	}
	if st != "failed" || attempts != 4 {
		t.Fatalf("expected terminal failed after 4 attempts, got %s %d", st, attempts)
	}
	now += 99999
	if worked, _ := worker2.DeliverOneRelease(t.Context()); worked {
		t.Fatalf("failed row must not retry beyond budget")
	}

	// 4. Admission event non-blocking tx + lease expiration reclamation + delivery.
	statusCode.Store(200)
	execQueue(t, q2, `INSERT INTO tasks(id,kind,resource_key,dedupe_key,target_label,state,payload,max_retries,attempts,approval_pending,due_at,created_at,updated_at) VALUES(501,'deploy','k','d','t','queued','{}',0,0,1,0,0,0)`)
	execQueue(t, q2, `INSERT INTO deployment_plans(id,task_id,executor_id,target_id,fingerprint,identity_key,evidence_hash,summary,state,reason,created_at,expires_at) VALUES(601,501,1,'tg','fp','ik','eh','{}','pending','manual',0,9999999999)`)
	err = q2.transaction(t.Context(), func(tx *sql.Tx) error {
		return WriteAdmissionEventTx(t.Context(), tx, 601, "executor_approval_required", map[string]any{
			"executor_name": "ex",
			"reason":        "manual approval",
		}, now)
	})
	if err != nil {
		t.Fatal(err)
	}
	if exp, err := worker2.ExpandOneAdmissionEvent(t.Context()); err != nil || !exp {
		t.Fatalf("expand admission failed: %v %v", exp, err)
	}
	// Simulate stuck 'sending' lease without restart: claim directly, then advance clock past 120s lease.
	claimed, err := q2.ClaimAdmissionOutbox(t.Context(), now, notifications.MaxAttempts, notifications.SendingLease)
	if err != nil || claimed == nil {
		t.Fatalf("claim admission failed: %v", err)
	}
	now += notifications.SendingLease + 1
	if ok, err := worker2.DeliverOneAdmission(t.Context()); err != nil || !ok {
		t.Fatalf("reclaim & deliver admission failed: %v %v", ok, err)
	}
	if err := q2.db.QueryRow("SELECT status,attempts FROM deployment_admission_notification_outbox").Scan(&st, &attempts); err != nil {
		t.Fatal(err)
	}
	if st != "delivered" || attempts != 2 {
		t.Fatalf("expected admission delivered on attempt 2 after lease expiry, got %s %d", st, attempts)
	}

	// 5. Disabled notifier marks pending outbox row as discarded without HTTP send.
	if _, err := q2.UpdateNotifier(t.Context(), n.ID, notifications.UpdateInput{HasEnabled: true, Enabled: false}); err != nil {
		t.Fatal(err)
	}
	if _, err := q2.EnqueueReleaseOutbox(t.Context(), []int64{n.ID}, "new_release", "discard-key", `{"_system":true,"message":"x"}`, now); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	before := len(received)
	mu.Unlock()
	if ok, err := worker2.DeliverOneRelease(t.Context()); err != nil || !ok {
		t.Fatalf("deliver discarded row failed: %v %v", ok, err)
	}
	if err := q2.db.QueryRow("SELECT status FROM release_notification_outbox WHERE dedupe_key='discard-key'").Scan(&st); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	after := len(received)
	mu.Unlock()
	if st != "discarded" || after != before {
		t.Fatalf("disabled notifier should discard with zero HTTP calls, status=%s calls=%d", st, after-before)
	}
}

func TestNotifiersHTTPCRUDAndTestEndpoint(t *testing.T) {
	q, _ := newTestQueue(t)
	adminToken := fixtureApprover(t, q)
	viewerToken := fixtureNonAdminToken(t, q)

	var testHits atomic.Int32
	var shouldFail atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		testHits.Add(1)
		if shouldFail.Load() {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
	}))
	defer srv.Close()

	deliverer := notifications.Deliverer{
		Sender:   synthSender{client: srv.Client()},
		Renderer: directTplRenderer{},
		Sleep:    func(context.Context, time.Duration) error { return nil },
	}
	access := identity.Access{Reader: sessionQueries{q.db}, KeyFunc: q.JWTKey}
	r := gin.New()
	controller.RegisterNotifiers(r, q, access, deliverer)

	call := func(method, path, token string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		req := httptest.NewRequest(method, "http://fixture"+path, bytes.NewReader(raw))
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	if rec := call("GET", "/api/notifiers", "", nil); rec.Code != 401 {
		t.Fatalf("expected 401, got %d", rec.Code)
	}
	if rec := call("GET", "/api/notifiers", viewerToken, nil); rec.Code != 403 {
		t.Fatalf("expected 403, got %d", rec.Code)
	}

	// Create wecom notifier & trigger POST /test
	rec := call("POST", "/api/notifiers", adminToken, fields{
		"name":     "WeCom Team",
		"type":     "wecom",
		"url":      srv.URL + "/wecom",
		"language": "zh",
		"events":   []string{"new_release"},
	})
	if rec.Code != 201 {
		t.Fatalf("create notifier failed: %d %s", rec.Code, rec.Body.String())
	}
	var created notifications.Notifier
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	idStr := int64ToStr(created.ID)

	if rec := call("POST", "/api/notifiers/"+idStr+"/test", adminToken, nil); rec.Code != 200 || testHits.Load() != 1 {
		t.Fatalf("test notifier failed: code=%d body=%s hits=%d", rec.Code, rec.Body.String(), testHits.Load())
	}
	shouldFail.Store(true)
	if rec := call("POST", "/api/notifiers/"+idStr+"/test", adminToken, nil); rec.Code != 400 {
		t.Fatalf("expected 400 when test delivery fails, got %d", rec.Code)
	}
}

func int64ToStr(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}


type captureSender struct {
	mu   sync.Mutex
	wire map[string]any
}

func (c *captureSender) PostJSON(_ context.Context, _ string, body []byte) (outboundhttp.Response, error) {
	var m map[string]any
	_ = json.Unmarshal(body, &m)
	c.mu.Lock()
	c.wire = m
	c.mu.Unlock()
	return outboundhttp.Response{Status: 200, Body: []byte(`{"errcode":0,"code":0,"ok":true}`)}, nil
}

func TestReleasedNotifiersAndChannelPayloadsOracle(t *testing.T) {
	dir := os.Getenv("RT_NOTIFIERS_DB")
	if dir == "" {
		t.Skip("requires released notifiers-outbox oracle")
	}
	q, err := OpenQueue(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()

	var meta struct {
		AdminToken  string `json:"admin_token"`
		ViewerToken string `json:"viewer_token"`
		HTTPCases   []struct {
			Name   string `json:"name"`
			Method string `json:"method"`
			Path   string `json:"path"`
			Auth   string `json:"auth"`
			Req    any    `json:"req"`
			Code   int    `json:"code"`
			Body   any    `json:"body"`
		} `json:"http_cases"`
		WireCases []struct {
			Name      string         `json:"name"`
			Channel   string         `json:"channel"`
			Event     string         `json:"event"`
			Language  string         `json:"language"`
			URL       string         `json:"url"`
			DetailURL string         `json:"detail_url"`
			Scenario  string         `json:"scenario"`
			Wire      map[string]any `json:"wire"`
		} `json:"wire_cases"`
	}
	raw, err := os.ReadFile(filepath.Join(dir, "notifiers_meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		t.Fatal(err)
	}

	renderer := rtpl.NewSubprocessRenderer(buildReleasetrackerForTemplateTests(t))
	capSender := &captureSender{}
	deliverer := notifications.Deliverer{
		Sender:   capSender,
		Renderer: renderer,
		Sleep:    func(context.Context, time.Duration) error { return nil },
	}
	access := identity.Access{Reader: sessionQueries{q.db}, KeyFunc: q.JWTKey}
	r := gin.New()
	controller.RegisterNotifiers(r, q, access, deliverer)

	stripTimestamps := func(v any) any {
		switch x := v.(type) {
		case map[string]any:
			out := map[string]any{}
			for k, val := range x {
				if k == "created_at" || k == "updated_at" {
					continue
				}
				if k == "items" {
					if arr, ok := val.([]any); ok {
						normArr := make([]any, 0, len(arr))
						for _, item := range arr {
							if im, ok := item.(map[string]any); ok {
								cp := map[string]any{}
								for ik, iv := range im {
									if ik == "created_at" || ik == "updated_at" {
										continue
									}
									cp[ik] = iv
								}
								normArr = append(normArr, cp)
							}
						}
						out[k] = normArr
						continue
					}
				}
				out[k] = val
			}
			return out
		default:
			return v
		}
	}

	for _, c := range meta.HTTPCases {
		t.Run(c.Name, func(t *testing.T) {
			var body []byte
			if c.Req != nil {
				body, _ = json.Marshal(c.Req)
			}
			req := httptest.NewRequest(c.Method, "http://fixture"+c.Path, bytes.NewReader(body))
			if c.Req != nil {
				req.Header.Set("Content-Type", "application/json")
			}
			switch c.Auth {
			case "admin":
				req.Header.Set("Authorization", "Bearer "+meta.AdminToken)
			case "viewer":
				req.Header.Set("Authorization", "Bearer "+meta.ViewerToken)
			}
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != c.Code {
				t.Fatalf("HTTP %d want %d; got=%s want=%v", rec.Code, c.Code, rec.Body.String(), c.Body)
			}
			if c.Code >= 400 {
				var gotErr map[string]any
				if err := json.Unmarshal(rec.Body.Bytes(), &gotErr); err != nil {
					t.Fatalf("error body not json: %v", err)
				}
				if _, ok := gotErr["detail"]; !ok {
					t.Fatalf("missing detail: %s", rec.Body.String())
				}
				return
			}
			var got any
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("bad json: %v", err)
			}
			// For list-paginated where both items were created in the same millisecond, compare by name set when order ties.
			normGot := stripTimestamps(got)
			normWant := stripTimestamps(c.Body)
			if c.Name == "list-paginated" {
				gm := normGot.(map[string]any)
				wm := normWant.(map[string]any)
				if gm["total"] != wm["total"] || gm["skip"] != wm["skip"] || gm["limit"] != wm["limit"] {
					t.Fatalf("pagination meta mismatch: got=%#v want=%#v", gm, wm)
				}
				gItems := map[string]any{}
				for _, it := range gm["items"].([]any) {
					gItems[it.(map[string]any)["name"].(string)] = it
				}
				wItems := map[string]any{}
				for _, it := range wm["items"].([]any) {
					wItems[it.(map[string]any)["name"].(string)] = it
				}
				if !reflect.DeepEqual(gItems, wItems) {
					t.Fatalf("list items mismatch:\ngot:  %#v\nwant: %#v", gItems, wItems)
				}
				return
			}
			if !reflect.DeepEqual(normGot, normWant) {
				t.Fatalf("HTTP body mismatch:\ngot:  %#v\nwant: %#v", normGot, normWant)
			}
		})
	}

	builtinTpl := templates.Builtin()
	for _, wc := range meta.WireCases {
		t.Run(wc.Name, func(t *testing.T) {
			capSender.mu.Lock()
			capSender.wire = nil
			capSender.mu.Unlock()
			n := notifications.Notifier{
				ID:       1,
				Name:     "OracleChannel",
				Type:     wc.Channel,
				URL:      wc.URL,
				Events:   []string{wc.Event},
				Enabled:  true,
				Language: wc.Language,
			}
			payload := templates.SamplePayload(wc.Event, wc.Scenario)
			ok, err := deliverer.Notify(t.Context(), n, wc.Event, payload, &builtinTpl, wc.DetailURL, "Asia/Shanghai")
			if err != nil || !ok {
				t.Fatalf("deliver failed: ok=%v err=%v", ok, err)
			}
			capSender.mu.Lock()
			got := capSender.wire
			capSender.mu.Unlock()
			if !reflect.DeepEqual(got, wc.Wire) {
				gotJSON, _ := json.MarshalIndent(got, "", "  ")
				wantJSON, _ := json.MarshalIndent(wc.Wire, "", "  ")
				t.Fatalf("wire payload mismatch:\ngot:\n%s\nwant:\n%s", gotJSON, wantJSON)
			}
		})
	}
}
