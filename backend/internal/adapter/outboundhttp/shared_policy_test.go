package outboundhttp

import (
	"context"
	"crypto/x509"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

func TestSharedFakeIPPolicyRequiresExplicitConfigAndPreservesTLSAndProtectedChecks(t *testing.T) {
	// Real TLS server whose certificate is valid for 127.0.0.1 / example.com? httptest.NewTLSServer
	// generates a cert valid for 127.0.0.1 and example.com (Go standard httptest cert SAN includes "example.com").
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	srvAddr := srv.Listener.Addr().String()

	savedCIDRs := ""
	settingFn := func(ctx context.Context, key string) (string, error) {
		if key != FakeIPSetting {
			t.Fatalf("unexpected setting key %q", key)
		}
		return savedCIDRs, nil
	}
	dialToTestTLS := func(ctx context.Context, network, addr string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", srvAddr)
	}

	c := Client{
		Setting: settingFn,
		lookup: func(ctx context.Context, netw, host string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("198.18.0.42")}, nil
		},
		dial:  dialToTestTLS,
		roots: pool,
	}

	// 1. Default empty setting: fake-IP 198.18.0.42 is rejected (default closed).
	if _, err := c.Probe(t.Context(), "GET", "https://example.com/", nil, true); err != ErrDestination {
		t.Fatalf("default empty fake-IP setting must reject 198.18.0.42, got %v", err)
	}

	// 2. Enable 198.18.0.0/15: verified HTTPS to matching cert SAN ("example.com") succeeds.
	savedCIDRs = "198.18.0.0/15"
	res, err := c.Probe(t.Context(), "GET", "https://example.com/", nil, true)
	if err != nil || res.Status != http.StatusNoContent {
		t.Fatalf("verified HTTPS with configured fake-IP CIDR failed: status=%d err=%v", res.Status, err)
	}

	// 3. Certificate verification is NEVER bypassed under fake-IP exception: wrong hostname fails TLS.
	if _, err := c.Probe(t.Context(), "GET", "https://wrong-host.example/", nil, true); err != ErrTLS {
		t.Fatalf("wrong cert hostname under fake-IP must fail ErrTLS, got %v", err)
	}

	// 4. Plain HTTP, verify=false HTTPS, and literal IP are NEVER exempted by fake-IP CIDRs.
	for _, tc := range []struct {
		name   string
		url    string
		verify bool
	}{
		{"plain-http", "http://example.com/", true},
		{"https-unverified", "https://example.com/", false},
		{"literal-ip", "https://198.18.0.42/", true},
	} {
		if _, err := c.Probe(t.Context(), "GET", tc.url, nil, tc.verify); err != ErrDestination {
			t.Fatalf("%s must still fail ErrDestination, got %v", tc.name, err)
		}
	}

	// 5. Mixed DNS answers containing any protected address (127.0.0.1 or metadata IP) are rejected.
	cMixed := c
	cMixed.lookup = func(ctx context.Context, netw, host string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("198.18.0.42"), netip.MustParseAddr("169.254.169.254")}, nil
	}
	if _, err := cMixed.Probe(t.Context(), "GET", "https://example.com/", nil, true); err != ErrDestination {
		t.Fatalf("mixed fake-IP + protected address must fail ErrDestination, got %v", err)
	}

	// 6. Protected CIDR configured in setting is rejected fail-closed.
	savedCIDRs = strings.Join([]string{"198.18.0.0/15", "127.0.0.0/8"}, "\n")
	if _, err := c.Probe(t.Context(), "GET", "https://example.com/", nil, true); err != ErrDestination {
		t.Fatalf("protected CIDR in fake-IP setting must fail closed, got %v", err)
	}
}
