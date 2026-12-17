package outboundhttp

import (
	"context"
	"crypto/x509"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestTLSRequestUsesPinnedAddressAndOriginalHostname(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.TLS.ServerName != "example.com" || r.Host != "example.com:8443" || r.Header.Get("Accept-Encoding") != "identity" {
			t.Errorf("unexpected TLS authority or headers: %s %s", r.TLS.ServerName, r.Host)
		}
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/unexpected", 302)
		case "/body":
			w.Write([]byte(strings.Repeat("x", 70000)))
		default:
			w.WriteHeader(204)
		}
	}))
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	raw := "198.18.0.0/24"
	reads := 0
	var dials atomic.Int32
	c := Client{RootCAs: roots, Setting: func(context.Context, string) (string, error) { reads++; return raw, nil }, Lookup: func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("198.18.0.9")}, nil
	}, Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
		dials.Add(1)
		if addr != "198.18.0.9:8443" {
			t.Errorf("not pinned: %s", addr)
		}
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req := func(host, path string) (Response, error) {
		return c.Probe(ctx, "GET", "https://"+host+":8443"+path, nil, true)
	}
	r, e := req("example.com", "/ok")
	if e != nil || r.Status != 204 {
		t.Fatal(r, e)
	}
	r, e = req("example.com", "/body")
	if e != nil || len(r.Body) != 65536 || !r.Truncated {
		t.Fatal(len(r.Body), r.Truncated, e)
	}
	if _, e = req("example.com", "/redirect"); !errors.Is(e, ErrRedirect) || hits.Load() != 3 {
		t.Fatal(hits.Load(), e)
	}
	if _, e = req("other.invalid", "/ok"); !errors.Is(e, ErrTLS) || hits.Load() != 3 {
		t.Fatal(hits.Load(), e)
	}
	if _, e = c.Probe(ctx, "GET", "https://example.com:8443/ok", nil, false); !errors.Is(e, ErrDestination) {
		t.Fatal(e)
	}
	raw = ""
	if _, e = req("example.com", "/ok"); !errors.Is(e, ErrDestination) || dials.Load() != 4 || reads != 5 {
		t.Fatal(dials.Load(), reads, e)
	}
}
