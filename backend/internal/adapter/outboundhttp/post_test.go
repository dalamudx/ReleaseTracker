package outboundhttp

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"
)

func newDomainTLSServer(t *testing.T, dnsName string, h http.Handler) (*httptest.Server, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: dnsName},
		DNSNames:     []string{dnsName},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	srv := httptest.NewUnstartedServer(h)
	srv.TLS = &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}},
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv, pool
}

func TestPostJSONSharedPolicyFakeIPAndRedirects(t *testing.T) {
	var gotBody []byte
	var gotCT string
	srv, pool := newDomainTLSServer(t, "hooks.example.test", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "https://hooks.example.test/ok", http.StatusFound)
			return
		}
		if r.URL.Path == "/429" {
			w.Header().Set("Retry-After", "3")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"retry_after":3}`))
			return
		}
		gotCT = r.Header.Get("Content-Type")
		gotBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))

	fakeCIDR := ""
	c := Client{
		Setting: func(_ context.Context, key string) (string, error) {
			if key == "system.webhook_fake_ip_cidrs" {
				return fakeCIDR, nil
			}
			return "", nil
		},
		Lookup: func(_ context.Context, _, host string) ([]netip.Addr, error) {
			if host == "hooks.example.test" {
				return []netip.Addr{netip.MustParseAddr("198.18.0.42")}, nil
			}
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		},
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, network, srv.Listener.Addr().String())
		},
		RootCAs: pool,
	}

	// Default (fake-IP empty) rejects benchmark/fake-IP destination.
	if _, err := c.PostJSON(t.Context(), "https://hooks.example.test/ok", []byte(`{"a":1}`)); !errors.Is(err, ErrDestination) {
		t.Fatalf("expected ErrDestination by default, got %v", err)
	}

	// Enabling system.webhook_fake_ip_cidrs permits matching HTTPS hostname with valid TLS cert.
	fakeCIDR = "198.18.0.0/15"
	resp, err := c.PostJSON(t.Context(), "https://hooks.example.test/ok", []byte(`{"hello":"world"}`))
	if err != nil || resp.Status != 200 || gotCT != "application/json" || string(gotBody) != `{"hello":"world"}` {
		t.Fatalf("PostJSON failed: resp=%+v err=%v ct=%q body=%q", resp, err, gotCT, gotBody)
	}

	// Preserves Retry-After header on 429.
	resp429, err := c.PostJSON(t.Context(), "https://hooks.example.test/429", []byte(`{}`))
	if err != nil || resp429.Status != 429 || resp429.RetryAfter != "3" {
		t.Fatalf("expected 429 + Retry-After=3, got resp=%+v err=%v", resp429, err)
	}

	// Redirects are rejected fail-closed.
	if _, err := c.PostJSON(t.Context(), "https://hooks.example.test/redirect", []byte(`{}`)); !errors.Is(err, ErrRedirect) {
		t.Fatalf("expected ErrRedirect, got %v", err)
	}

	// Loopback remains blocked even with fake-IP CIDR configured.
	if _, err := c.PostJSON(t.Context(), "https://local.example.test/ok", []byte(`{}`)); !errors.Is(err, ErrDestination) {
		t.Fatalf("expected loopback ErrDestination, got %v", err)
	}
}
