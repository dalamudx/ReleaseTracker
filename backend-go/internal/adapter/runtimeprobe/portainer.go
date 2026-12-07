// Package runtimeprobe contains read-only runtime discovery. A listed endpoint is not deployment authority.
package runtimeprobe

import (
	"context"
	"encoding/json"
	"errors"
	domain "github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

var ErrAuth = errors.New("runtime_authentication_failed")
var ErrResponse = errors.New("invalid_runtime_response")
var ErrRequest = errors.New("runtime_request_failed")
var ErrMissing = errors.New("runtime_resource_not_found")

type Endpoint struct {
	ID     int64   `json:"id"`
	Name   string  `json:"name"`
	Type   *string `json:"type"`
	Status *string `json:"status"`
}
type Portainer struct {
	endpointID   int64
	client       *http.Client
	target       string
	key          string
	timeout      time.Duration
	writeTimeout time.Duration
	retries      int
}

func (*Portainer) String() string     { return "Portainer runtime client (private configuration omitted)" }
func (p *Portainer) GoString() string { return p.String() }
func NewPortainer(m domain.Material) (*Portainer, error) {
	c, e := newPortainer(m, nil)
	if e != nil {
		return nil, e
	}
	c.client.Transport = http.DefaultTransport.(*http.Transport).Clone()
	return c, nil
}
func newPortainer(m domain.Material, wire http.RoundTripper) (*Portainer, error) {
	base, _ := m.Config["base_url"].(string)
	key, _ := m.Secrets["api_key"].(string)
	u, e := url.Parse(strings.TrimSpace(base))
	if m.Kind != "portainer" || e != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Scheme != "https" && u.Scheme != "http" {
		return nil, domain.ErrMaterial
	}
	key = strings.TrimSpace(key)
	if key == "" || strings.ContainsAny(key, "\r\n") {
		return nil, ErrAuth
	}
	policy, _ := m.Config["operation_policy"].(map[string]any)
	bounded := func(k string, def, min, max int) int {
		var n int
		switch v := policy[k].(type) {
		case json.Number:
			i, e := strconv.Atoi(string(v))
			if e != nil {
				return def
			}
			n = i
		case int:
			n = v
		default:
			return def
		}
		if n < min || n > max {
			return def
		}
		return n
	}
	return &Portainer{endpointID: portainerID(m.Config["endpoint_id"]), client: &http.Client{Transport: wire, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, target: strings.TrimRight(u.String(), "/") + "/api/endpoints", key: key, timeout: time.Duration(bounded("read_timeout_seconds", 20, 1, 600)) * time.Second, writeTimeout: time.Duration(bounded("write_timeout_seconds", 90, 1, 600)) * time.Second, retries: bounded("read_retries", 1, 0, 3)}, nil
}
func (p *Portainer) Close() error { p.client.CloseIdleConnections(); return nil }
func (p *Portainer) get(ctx context.Context, target string) ([]byte, error) {
	for attempt := 0; ; attempt++ {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		call, cancel := context.WithTimeout(ctx, p.timeout)
		out, transient, e := p.read(call, target)
		cancel()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !transient || attempt >= p.retries {
			return out, e
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond << attempt):
		}
	}
}
func (p *Portainer) read(ctx context.Context, target string) ([]byte, bool, error) {
	req, e := http.NewRequestWithContext(ctx, "GET", target, nil)
	if e != nil {
		return nil, false, domain.ErrMaterial
	}
	req.Header.Set("X-API-Key", p.key)
	res, e := p.client.Do(req)
	if e != nil {
		var transport net.Error
		return nil, errors.As(e, &transport) && transport.Timeout(), ErrRequest
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 401, 403:
		return nil, false, ErrAuth
	case 404:
		return nil, false, ErrMissing
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, false, ErrRequest
	}
	const limit = 8 << 20
	b, e := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if e != nil {
		return nil, true, ErrRequest
	}
	if len(b) > limit {
		return nil, false, ErrResponse
	}
	return b, false, nil
}
func (p *Portainer) Endpoints(ctx context.Context) ([]Endpoint, error) {
	b, e := p.get(ctx, p.target)
	if e != nil {
		return nil, e
	}
	entries, e := portainerList(b)
	if e != nil {
		return nil, e
	}
	out := []Endpoint{}
	for _, item := range entries {
		v, ok := item.(map[string]any)
		if !ok {
			continue
		}
		id := portainerID(portainerOr(v["Id"], v["id"]))
		name := portainerText(portainerOr(v["Name"], v["name"]), false)
		if id <= 0 || name == nil {
			continue
		}
		typ := v["Type"]
		if typ == nil {
			typ = v["type"]
		}
		if typ == nil {
			typ = portainerOr(v["GroupName"], v["groupName"])
		}
		status := v["Status"]
		if status == nil {
			status = v["status"]
		}
		out = append(out, Endpoint{id, *name, portainerText(typ, true), portainerText(status, true)})
	}
	slices.SortStableFunc(out, func(a, b Endpoint) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return out, nil
}
func portainerList(b []byte) ([]any, error) {
	var entries []any
	d := json.NewDecoder(strings.NewReader(string(b)))
	d.UseNumber()
	if d.Decode(&entries) != nil || entries == nil || d.Decode(new(any)) != io.EOF {
		return nil, ErrResponse
	}
	return entries, nil
}
func portainerOr(a, b any) any {
	switch v := a.(type) {
	case nil:
		return b
	case string:
		if v == "" {
			return b
		}
	case json.Number:
		if v == "0" {
			return b
		}
	case bool:
		if !v {
			return b
		}
	}
	return a
}
func portainerText(v any, ints bool) *string {
	var s string
	switch x := v.(type) {
	case string:
		s = strings.TrimSpace(x)
	case json.Number:
		if _, e := x.Int64(); ints && e == nil {
			s = x.String()
		}
	}
	if s == "" {
		return nil
	}
	return &s
}
func portainerID(v any) int64 {
	switch n := v.(type) {
	case int:
		if n > 0 {
			return int64(n)
		}
	case int64:
		if n > 0 {
			return n
		}
	}
	s := portainerText(v, true)
	if s == nil || strings.Trim(*s, "0123456789") != "" {
		return 0
	}
	i, err := strconv.ParseInt(*s, 10, 64)
	if err != nil {
		return 0
	}
	return i
}
