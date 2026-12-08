package notifications

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/outboundhttp"
	rtpl "github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/templates"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/templates"
)

type httpTestSender struct {
	client *http.Client
}

func (s httpTestSender) PostJSON(ctx context.Context, rawURL string, body []byte) (outboundhttp.Response, error) {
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
	return outboundhttp.Response{
		Status:     resp.StatusCode,
		Body:       b,
		RetryAfter: resp.Header.Get("Retry-After"),
	}, nil
}

type directRenderer struct{}

func (directRenderer) RenderMany(_ context.Context, title, body string, contexts []map[string]any) ([]rtpl.RenderedPair, error) {
	return rtpl.RenderBatch(rtpl.RenderRequest{Title: title, Body: body, Contexts: contexts})
}

func TestAllSevenChannelPayloadsAndResponseSemantics(t *testing.T) {
	var mu sync.Mutex
	received := map[string]map[string]any{}
	rejectMode := false

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ch := strings.TrimPrefix(r.URL.Path, "/")
		raw, _ := io.ReadAll(r.Body)
		var payload map[string]any
		_ = json.Unmarshal(raw, &payload)
		mu.Lock()
		received[ch] = payload
		rej := rejectMode
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch ch {
		case "wecom":
			if rej {
				_, _ = w.Write([]byte(`{"errcode":40001,"errmsg":"invalid credential"}`))
				return
			}
			_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
		case "feishu":
			if rej {
				_, _ = w.Write([]byte(`{"code":19024,"msg":"bad card"}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"msg":"success"}`))
		case "dingtalk":
			if rej {
				_, _ = w.Write([]byte(`{"errcode":310000,"errmsg":"sign fail"}`))
				return
			}
			_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
		case "discord":
			if rej {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case "slack":
			if rej {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte("ok"))
		case "telegram":
			if rej {
				_, _ = w.Write([]byte(`{"ok":false,"error_code":400,"description":"bad chat"}`))
				return
			}
			_, _ = w.Write([]byte(`{"ok":true,"result":{}}`))
		default:
			if rej {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			_, _ = w.Write([]byte(`{"received":true}`))
		}
	}))
	defer srv.Close()

	d := Deliverer{
		Sender:   httpTestSender{client: srv.Client()},
		Renderer: directRenderer{},
		Sleep:    func(context.Context, time.Duration) error { return nil },
	}
	tpl := templates.Builtin()
	rel := templates.SamplePayload("new_release", "normal")

	channels := []string{"webhook", "wecom", "feishu", "dingtalk", "discord", "slack", "telegram"}
	for _, ch := range channels {
		url := srv.URL + "/" + ch
		if ch == "telegram" {
			url += "?chat_id=-10012345&message_thread_id=42"
		}
		n := Notifier{
			ID:       1,
			Name:     "ch-" + ch,
			Type:     ch,
			URL:      url,
			Events:   []string{"new_release"},
			Enabled:  true,
			Language: "en",
		}
		ok, err := d.Notify(t.Context(), n, "new_release", rel, &tpl, "", "UTC")
		if err != nil || !ok {
			t.Fatalf("%s notify failed: ok=%v err=%v", ch, ok, err)
		}
	}

	// Validate protocol-specific wire payloads.
	mu.Lock()
	defer mu.Unlock()
	if received["webhook"]["event"] != "new_release" || received["webhook"]["version"] != "1.3.0" {
		t.Fatalf("unexpected webhook payload: %#v", received["webhook"])
	}
	if _, leaked := received["webhook"]["_rendered_markdown"]; leaked {
		t.Fatalf("webhook payload must strip private _ fields")
	}
	if received["wecom"]["msgtype"] != "markdown" {
		t.Fatalf("unexpected wecom payload: %#v", received["wecom"])
	}
	if received["feishu"]["msg_type"] != "interactive" {
		t.Fatalf("unexpected feishu payload: %#v", received["feishu"])
	}
	feishuCard := received["feishu"]["card"].(map[string]any)
	if feishuCard["header"].(map[string]any)["template"] != "green" {
		t.Fatalf("unexpected feishu header color: %#v", feishuCard["header"])
	}
	if received["dingtalk"]["msgtype"] != "markdown" {
		t.Fatalf("unexpected dingtalk payload: %#v", received["dingtalk"])
	}
	embeds := received["discord"]["embeds"].([]any)
	if len(embeds) != 1 || embeds[0].(map[string]any)["color"].(float64) != 5763719 {
		t.Fatalf("unexpected discord embeds: %#v", received["discord"])
	}
	if !strings.Contains(received["slack"]["text"].(string), "1.3.0") {
		t.Fatalf("unexpected slack payload: %#v", received["slack"])
	}
	tg := received["telegram"]
	if tg["chat_id"] != "-10012345" || tg["message_thread_id"].(float64) != 42 || tg["parse_mode"] != "Markdown" {
		t.Fatalf("unexpected telegram payload: %#v", tg)
	}
	if strings.Contains(tg["text"].(string), "### ") {
		t.Fatalf("telegram must convert ### headings to *Heading*: %q", tg["text"])
	}

	// Verify provider-level rejections fail even on HTTP 200.
	rejectMode = true
	mu.Unlock()
	for _, ch := range channels {
		n := Notifier{
			ID:       1,
			Name:     "ch-" + ch,
			Type:     ch,
			URL:      srv.URL + "/" + ch,
			Events:   []string{"new_release"},
			Enabled:  true,
			Language: "en",
		}
		ok, err := d.Notify(t.Context(), n, "new_release", rel, &tpl, "", "UTC")
		if err != nil || ok {
			t.Fatalf("%s should reject on provider error: ok=%v err=%v", ch, ok, err)
		}
	}
	mu.Lock()
}

func TestSendPayload429RetriesCappedAndCancellation(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		switch r.URL.Path {
		case "/recover":
			if n == 1 {
				w.Header().Set("Retry-After", "2")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			if n == 2 {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"retry_after":1500}`))
				return
			}
			w.WriteHeader(http.StatusOK)
		case "/always429":
			w.Header().Set("Retry-After", "999")
			w.WriteHeader(http.StatusTooManyRequests)
		}
	}))
	defer srv.Close()

	var sleeps []time.Duration
	d := Deliverer{
		Sender: httpTestSender{client: srv.Client()},
		Sleep: func(ctx context.Context, dur time.Duration) error {
			sleeps = append(sleeps, dur)
			return ctx.Err()
		},
	}

	// 1. 429 twice (header seconds + body ms) then 200 -> succeeds.
	ok, err := d.SendPayload(t.Context(), Notifier{Type: "webhook", URL: srv.URL + "/recover"}, map[string]any{"x": 1})
	if err != nil || !ok || hits.Load() != 3 {
		t.Fatalf("expected recovery after 2x429, ok=%v err=%v hits=%d", ok, err, hits.Load())
	}
	if len(sleeps) != 2 || sleeps[0] != 2500*time.Millisecond || sleeps[1] != 2000*time.Millisecond {
		t.Fatalf("unexpected 429 waits: %v", sleeps)
	}

	// 2. Persistent 429 stops at 4 attempts and caps wait to 30s.
	hits.Store(0)
	sleeps = nil
	ok, err = d.SendPayload(t.Context(), Notifier{Type: "webhook", URL: srv.URL + "/always429"}, map[string]any{"x": 1})
	if err != nil || ok || hits.Load() != 4 {
		t.Fatalf("expected failure after 4 attempts, ok=%v err=%v hits=%d", ok, err, hits.Load())
	}
	if len(sleeps) != 3 || sleeps[0] != 30*time.Second {
		t.Fatalf("expected 3 capped 30s waits, got %v", sleeps)
	}

	// 3. Cancellation during 429 backoff stops immediately after 1st request.
	hits.Store(0)
	ctx, cancel := context.WithCancel(t.Context())
	dCancel := Deliverer{
		Sender: httpTestSender{client: srv.Client()},
		Sleep: func(ctx context.Context, _ time.Duration) error {
			cancel()
			return ctx.Err()
		},
	}
	ok, err = dCancel.SendPayload(ctx, Notifier{Type: "webhook", URL: srv.URL + "/always429"}, map[string]any{"x": 1})
	if !errors.Is(err, context.Canceled) || ok || hits.Load() != 1 {
		t.Fatalf("expected immediate cancellation after 1 attempt, ok=%v err=%v hits=%d", ok, err, hits.Load())
	}
}

type policyRejectSender struct {
	hits atomic.Int32
	err  error
}

func (s *policyRejectSender) PostJSON(context.Context, string, []byte) (outboundhttp.Response, error) {
	s.hits.Add(1)
	return outboundhttp.Response{}, s.err
}

func TestSendPayloadDoesNotRetryPolicyRejection(t *testing.T) {
	s := &policyRejectSender{err: outboundhttp.ErrDestination}
	d := Deliverer{
		Sender: s,
		Sleep:  func(context.Context, time.Duration) error { return nil },
	}
	ok, err := d.SendPayload(t.Context(), Notifier{Type: "webhook", URL: "http://127.0.0.1/bad"}, map[string]any{"x": 1})
	if err != nil || ok || s.hits.Load() != 1 {
		t.Fatalf("policy rejection must not retry: ok=%v err=%v hits=%d", ok, err, s.hits.Load())
	}
}
