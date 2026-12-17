package outboundhttp

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/idna"
)

// Transport protects source and OIDC requests without imposing probe-specific
// port, header or response limits. Each redirect is a new RoundTrip.
type Transport struct {
	Client
	mu      sync.Mutex
	answers []netip.Addr
	wire    *http.Transport
}

func (t *Transport) RoundTrip(req *http.Request) (*http.Response, error) {
	wire, err := t.transport(req)
	if err != nil {
		if req.Body != nil {
			req.Body.Close()
		}
		return nil, err
	}
	return wire.RoundTrip(req)
}

func (t *Transport) transport(req *http.Request) (*http.Transport, error) {
	u := req.URL
	if u.User != nil || u.Opaque != "" || u.Scheme != "https" && u.Scheme != "http" {
		return nil, ErrDestination
	}
	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return nil, ErrDestination
		}
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if _, err := netip.ParseAddr(host); err != nil {
		host, err = idna.Lookup.ToASCII(host)
		if err != nil {
			return nil, ErrDestination
		}
	}
	lookup := t.Lookup
	if lookup == nil {
		lookup = net.DefaultResolver.LookupNetIP
	}
	answers, err := resolveAddresses(req.Context(), u.Scheme, host, true, t.Setting, lookup)
	if err != nil {
		return nil, err
	}

	// Recheck policy and DNS even on a pool hit. Only the current validated
	// answer set can supply sockets for pagination or successive manifests.
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.wire != nil {
		if slices.Equal(t.answers, answers) {
			return t.wire, nil
		}
		t.wire.CloseIdleConnections()
	}
	answers = slices.Clone(answers)
	t.answers = answers
	dial := t.Dial
	if dial == nil {
		dial = (&net.Dialer{Timeout: 5 * time.Second}).DialContext
	}
	t.wire = &http.Transport{
		IdleConnTimeout:     30 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
		TLSClientConfig:     &tls.Config{RootCAs: t.RootCAs},
		ForceAttemptHTTP2:   true,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			_, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			for _, ip := range answers {
				conn, e := dial(ctx, network, net.JoinHostPort(ip.String(), port))
				if e == nil || ctx.Err() != nil {
					return conn, e
				}
				err = e
			}
			return nil, err
		},
	}
	return t.wire, nil
}

func (t *Transport) CloseIdleConnections() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.wire != nil {
		t.wire.CloseIdleConnections()
	}
}
