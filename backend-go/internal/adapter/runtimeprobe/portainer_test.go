package runtimeprobe

import (
	"context"
	"encoding/json"
	"errors"
	domain "github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	uc "github.com/dalamudx/ReleaseTracker/backend-go/usecase/runtimeconn"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestReleasedPortainer(t *testing.T) {
	dir := os.Getenv("RT_PORTAINER_PROBE")
	if dir == "" {
		t.Skip("requires released Portainer oracle")
	}
	var cases []struct {
		Label string
		Steps [][2]json.RawMessage
		Calls []string
		Items any
	}
	b, e := os.ReadFile(filepath.Join(dir, "portainer.json"))
	if e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal(b, &cases); e != nil || len(cases) != 14 {
		t.Fatal(e, len(cases))
	}
	for _, s := range cases {
		t.Run(s.Label, func(t *testing.T) {
			n := 0
			c, e := newPortainer(domain.Material{Kind: "portainer", Config: map[string]any{"base_url": "https://fixture.invalid/prefix/", "endpoint_id": 1}, Secrets: map[string]any{"api_key": " fixture-key "}}, transport(func(r *http.Request) (*http.Response, error) {
				if n >= len(s.Calls) || r.URL.String() != s.Calls[n] || r.Method != "GET" || r.Header.Get("X-API-Key") != "fixture-key" {
					t.Fatal("request differs", n)
				}
				v := s.Steps[n]
				n++
				if string(v[0]) == `"timeout"` {
					return nil, context.DeadlineExceeded
				}
				if string(v[0]) == `"connect"` {
					return nil, &net.OpError{Op: "dial", Err: errors.New("fixture-transport")}
				}
				var status int
				if e := json.Unmarshal(v[0], &status); e != nil {
					t.Fatal(e)
				}
				return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(string(v[1]))), Header: http.Header{}}, nil
			}))
			if e != nil {
				t.Fatal(e)
			}
			defer c.Close()
			var out any
			if strings.HasPrefix(s.Label, "targets-") {
				out, e = c.StackTargets(t.Context())
			} else {
				out, e = c.Endpoints(t.Context())
			}
			wire, err := json.Marshal(out)
			if err != nil || json.Unmarshal(wire, &out) != nil {
				t.Fatal("invalid public result")
			}
			if (s.Items == nil) != (e != nil) || !reflect.DeepEqual(s.Items, out) || n != len(s.Steps) {
				t.Fatal(s.Label, n, e, out, s.Items)
			}
			if e != nil && strings.Contains(e.Error(), "fixture") {
				t.Fatal("upstream diagnostic exposed")
			}
		})
	}
}

type fixed struct{ m domain.Material }

func (s *fixed) RuntimeMaterial(context.Context, int64) (domain.Material, error) { return s.m, nil }
func TestPortainerRotationDoesNotForwardOrAbandonRequests(t *testing.T) {
	started, finish := make(chan struct{}), make(chan struct{})
	var foreign atomic.Int32
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { foreign.Add(1) }))
	defer redirect.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/prefix/api/endpoints" {
			t.Error(r.URL.Path)
		}
		switch r.Header.Get("X-API-Key") {
		case "old":
			close(started)
			<-finish
			io.WriteString(w, `[{"Id":1,"Name":"old"}]`)
		case "new":
			http.Redirect(w, r, redirect.URL, 302)
		default:
			t.Error("unexpected credential")
		}
	}))
	defer srv.Close()
	store := &fixed{domain.Material{ID: 2, Kind: "portainer", Config: map[string]any{"base_url": srv.URL + "/prefix"}, Secrets: map[string]any{"api_key": "old"}}}
	pool := uc.New(store, NewPortainer)
	done := make(chan error, 1)
	go func() {
		done <- pool.Use(t.Context(), 1, 2, func(ctx context.Context, c *Portainer) error {
			v, e := c.Endpoints(ctx)
			if e == nil && (len(v) != 1 || v[0].Name != "old") {
				t.Error(v)
			}
			return e
		})
	}()
	<-started
	store.m.Secrets = map[string]any{"api_key": "new"}
	err := pool.Use(t.Context(), 1, 2, func(ctx context.Context, c *Portainer) error { _, e := c.Endpoints(ctx); return e })
	close(finish)
	if err != ErrRequest || <-done != nil || foreign.Load() != 0 {
		t.Fatal(err, foreign.Load())
	}
	if e := pool.Shutdown(t.Context()); e != nil {
		t.Fatal(e)
	}
}
