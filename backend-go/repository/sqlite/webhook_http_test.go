package sqlite_test

import (
	"database/sql"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend-go/repository/sqlite"
	uc "github.com/dalamudx/ReleaseTracker/backend-go/usecase/webhook"
	"github.com/gin-gonic/gin"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestReleasedFetchHTTP(t *testing.T) {
	base := os.Getenv("RT_FETCH_DB")
	if base == "" {
		t.Skip("requires released HTTP receipt oracle")
	}
	dir := filepath.Join(base, "http")
	raw, e := os.ReadFile(filepath.Join(dir, "cases.json"))
	if e != nil {
		t.Fatal(e)
	}
	type request struct {
		Delivery   int64  `json:"delivery_id"`
		Source     int64  `json:"tracker_source_id"`
		Generation int    `json:"webhook_generation"`
		Hash       string `json:"source_identity"`
	}
	var oracle struct {
		Cases []struct {
			Label, URL, Body, Retry string
			Headers                 map[string]string
			Status                  int
			Response                map[string]any
		}
		Requests []request
	}
	if e = json.Unmarshal(raw, &oracle); e != nil || len(oracle.Cases) != 41 {
		t.Fatal(e, len(oracle.Cases))
	}
	ctx := t.Context()
	q, e := sqlite.OpenQueue(ctx, dir)
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	r := gin.New()
	r.POST("/api/webhooks/repository/:hook_id", controller.RepositoryWebhook(&uc.Receiver{Store: q}))
	for _, s := range oracle.Cases {
		req := httptest.NewRequest("POST", s.URL, strings.NewReader(s.Body))
		for k, v := range s.Headers {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var body map[string]any
		if e = json.Unmarshal(w.Body.Bytes(), &body); e != nil || w.Code != s.Status || !reflect.DeepEqual(body, s.Response) || w.Header().Get("Retry-After") != s.Retry {
			t.Fatalf("%s: %d %v want %d %v", s.Label, w.Code, body, s.Status, s.Response)
		}
	}
	db, e := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(dir, "releases.db"), RawQuery: "mode=ro"}).String())
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	rows, e := db.Query(`SELECT delivery_id,tracker_source_id,webhook_generation,source_identity FROM source_refresh_requests ORDER BY id`)
	if e != nil {
		t.Fatal(e)
	}
	defer rows.Close()
	var got []request
	for rows.Next() {
		var x request
		if e = rows.Scan(&x.Delivery, &x.Source, &x.Generation, &x.Hash); e != nil {
			t.Fatal(e)
		}
		got = append(got, x)
	}
	if e = rows.Err(); e != nil || !reflect.DeepEqual(got, oracle.Requests) {
		t.Fatal("receipt target/identity mismatch", e)
	}
	for range 5 {
		id, e := q.DispatchWebhookFetch(ctx, time.Now().Add(6*time.Second))
		if e != nil || id == 0 {
			t.Fatal(id, e)
		}
	}
	if id, e := q.DispatchWebhookFetch(ctx, time.Now().Add(time.Minute)); e != nil || id != 0 {
		t.Fatal(id, e)
	}
	// Unknown-length bodies still hit the streaming cap. Invalid signatures consume per-hook capacity.
	limited := gin.New()
	limited.POST("/api/webhooks/repository/:hook_id", controller.RepositoryWebhook(&uc.Receiver{Store: q}))
	send := func(body string) (int, string) {
		req := httptest.NewRequest("POST", oracle.Cases[0].URL, strings.NewReader(body))
		req.ContentLength = -1
		out := httptest.NewRecorder()
		limited.ServeHTTP(out, req)
		return out.Code, out.Header().Get("Retry-After")
	}
	if code, _ := send(strings.Repeat("x", 1<<20+1)); code != 413 {
		t.Fatal(code)
	}
	for range 120 {
		if code, _ := send("{}"); code != 401 {
			t.Fatal(code)
		}
	}
	if code, wait := send("{}"); code != 429 || wait != "60" {
		t.Fatal(code, wait)
	}
	var count int
	if e = db.QueryRow(`SELECT count(*) FROM source_refresh_requests`).Scan(&count); e != nil || count != len(got) {
		t.Fatal(count, e)
	}
}
