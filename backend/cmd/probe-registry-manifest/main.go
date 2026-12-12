// Command probe-registry-manifest measures anonymous registry reads without opening an instance.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/source"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/fetch"
)

type event struct {
	Stage   string  `json:"stage"`
	Method  string  `json:"method"`
	Status  int     `json:"status,omitempty"`
	Seconds float64 `json:"seconds"`
}

type trace struct {
	wire   http.RoundTripper
	Counts map[string]int `json:"request_counts"`
	Events []event        `json:"events"`
}

func (t *trace) RoundTrip(req *http.Request) (*http.Response, error) {
	stage := "auth"
	switch {
	case strings.Contains(strings.ToLower(req.URL.Path), "/blobs/"):
		return nil, errors.New("blob requests disabled")
	case req.URL.Hostname() == "hub.docker.com", strings.HasPrefix(req.URL.Path, "/api/"):
		stage = "push_time"
	case strings.HasSuffix(req.URL.Path, "/tags/list"):
		stage = "tags"
	case strings.Contains(req.URL.Path, "/manifests/"):
		stage = "manifest"
	}
	start := time.Now()
	res, err := t.wire.RoundTrip(req)
	e := event{Stage: stage, Method: req.Method, Seconds: time.Since(start).Seconds()}
	if res != nil {
		e.Status = res.StatusCode
	}
	t.Counts[stage+":"+req.Method]++
	t.Events = append(t.Events, e)
	return res, err
}

func main() {
	var s discovery.Source
	var timeout, overall int
	flag.StringVar(&s.Registry, "registry", "", "public registry hostname")
	flag.StringVar(&s.Image, "image", "", "repository path")
	flag.IntVar(&s.Limit, "limit", 10, "number of tags to resolve")
	flag.IntVar(&timeout, "timeout", 10, "request timeout in seconds")
	flag.IntVar(&overall, "observation-timeout", 240, "total timeout in seconds")
	flag.Parse()
	if s.Registry == "" || s.Image == "" || s.Limit < 1 || timeout < 1 || overall < 1 || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	s.Kind, s.Timeout = "container", time.Duration(timeout)*time.Second
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(overall)*time.Second)
	t := &trace{wire: http.DefaultTransport, Counts: map[string]int{}}
	result, err := source.ReleaseReader(t)(ctx, fetch.Input{Source: s})
	cancel()
	digests := 0
	for _, item := range result.Batch.Items {
		if item.Commit != nil && *item.Commit != "" {
			digests++
		}
	}
	out := map[string]any{"status": "failed", "seconds": time.Since(start).Seconds(),
		"request_timeout": timeout, "observation_timeout": overall, "release_count": len(result.Batch.Items),
		"digest_count": digests, "events": t.Events, "request_counts": t.Counts}
	switch {
	case err != nil:
		out["error_type"] = "probe_failed"
	case result.Failure != nil:
		out["error_type"] = result.Failure.Code
	case digests != s.Limit:
		out["error_type"] = "incomplete_digests"
	default:
		out["status"] = "passed"
	}
	if json.NewEncoder(os.Stdout).Encode(out) != nil || out["status"] != "passed" {
		os.Exit(1)
	}
}
