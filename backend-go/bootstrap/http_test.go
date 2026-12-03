package bootstrap_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/bootstrap"
)

func TestPreview(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	dir := t.TempDir()
	go func() { done <- bootstrap.Serve(ctx, listener, dir) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(6 * time.Second):
			t.Error("shutdown timed out")
		}
	})
	client := http.Client{Timeout: 2 * time.Second}
	for _, tc := range []struct {
		method, path string
		status       int
		body         string
	}{{"GET", "/api/health/live", 200, `{"status":"ok"}`}, {"GET", "/api/health/ready", 503, `{"status":"unavailable"}`}, {"GET", "/api/tasks", 401, `{"detail":"Not authenticated"}`}, {"POST", "/api/tasks", 404, "404 page not found"}} {
		req, err := http.NewRequest(tc.method, "http://"+listener.Addr().String()+tc.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != tc.status || string(body) != tc.body {
			t.Fatalf("%s %s: %d %q (%v)", tc.method, tc.path, resp.StatusCode, body, err)
		}
	}
}
