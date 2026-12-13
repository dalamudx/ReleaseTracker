package middleware

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend/internal/diagnostic"
	"github.com/gin-gonic/gin"
)

func TestRequestCorrelationAndRedaction(t *testing.T) {
	var out bytes.Buffer
	var level slog.LevelVar
	level.Set(slog.LevelDebug)
	log := diagnostic.New(&out, &level)
	r := gin.New()
	r.Use(Requests(log))
	inner := gin.New()
	inner.Use(RecordRoute)
	inner.GET("/private/:id", func(c *gin.Context) { c.AbortWithStatus(401) })
	r.NoRoute(func(c *gin.Context) { inner.ServeHTTP(c.Writer, c.Request) })
	const secret = "private-fixture-token"
	r.GET("/items/:id", func(c *gin.Context) {
		ctx := c.Request.Context()
		diagnostic.TaskAttempt(ctx, 23, 7).InfoContext(ctx, "task.test")
		c.Status(200)
	})
	r.GET("/failure", func(c *gin.Context) { panic(secret) })
	ids := map[string]bool{}
	for _, tc := range []struct {
		path, route string
		status      int
	}{
		{"/items/" + secret, "/items/:id", 200},
		{"/private/" + secret, "/private/:id", 401},
		{"/" + secret, "", 404},
		{"/failure", "/failure", 500},
	} {
		out.Reset()
		req := httptest.NewRequest("GET", tc.path+"?code="+secret, strings.NewReader(secret))
		for _, name := range []string{"Authorization", "Cookie", "X-Request-ID", "User-Agent"} {
			req.Header.Set(name, secret)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		id := w.Header().Get("X-Request-ID")
		if id == "" || ids[id] || w.Code != tc.status || strings.Contains(out.String()+w.Body.String()+id, secret) {
			t.Fatal("status, privacy or ID failure", tc.status)
		}
		ids[id] = true
		dec := json.NewDecoder(&out)
		var event struct {
			Message  string `json:"msg"`
			ID       string `json:"request_id"`
			Route    string
			Method   string
			Duration *float64 `json:"duration_ms"`
			Task     int      `json:"task_id"`
			Attempt  int      `json:"attempt_id"`
		}
		if tc.status == 200 {
			if dec.Decode(&event) != nil || event.ID != id || event.Task != 23 || event.Attempt != 7 {
				t.Fatal("task context lost")
			}
		}
		if dec.Decode(&event) != nil || event.ID != id || event.Route != tc.route {
			t.Fatal("request correlation lost")
		}
		if event.Method != "GET" || event.Duration == nil || *event.Duration < 0 || dec.More() {
			t.Fatal("missing request metadata or duplicate event")
		}
	}
}
