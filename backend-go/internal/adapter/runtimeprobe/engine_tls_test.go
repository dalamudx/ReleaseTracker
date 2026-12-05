package runtimeprobe

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	domain "github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestEngineMTLSRequiresNamedPeer(t *testing.T) {
	issue := func(usage x509.ExtKeyUsage) (tls.Certificate, string, string) {
		t.Helper()
		pub, priv, e := ed25519.GenerateKey(rand.Reader)
		if e != nil {
			t.Fatal(e)
		}
		tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"localhost"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{usage}, IsCA: true, BasicConstraintsValid: true}
		data, e := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, priv)
		if e != nil {
			t.Fatal(e)
		}
		key, e := x509.MarshalPKCS8PrivateKey(priv)
		if e != nil {
			t.Fatal(e)
		}
		cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: data})
		k := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key})
		pair, e := tls.X509KeyPair(cert, k)
		if e != nil {
			t.Fatal(e)
		}
		return pair, string(cert), string(k)
	}
	host, ca, _ := issue(x509.ExtKeyUsageServerAuth)
	_, client, key := issue(x509.ExtKeyUsageClientAuth)
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM([]byte(client))
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.TLS.VerifiedChains) == 0 {
			t.Error("missing client identity")
		}
		w.Write([]byte(`{"Version":"fixture","APIVersion":"1.41"}`))
	}))
	server.TLS = &tls.Config{Certificates: []tls.Certificate{host}, ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert, MinVersion: tls.VersionTLS12}
	server.StartTLS()
	defer server.Close()
	ip, port, e := net.SplitHostPort(server.Listener.Addr().String())
	if e != nil {
		t.Fatal(e)
	}
	for _, kind := range []string{"docker", "podman"} {
		for _, peer := range []string{"localhost", ip} {
			m := domain.Material{Kind: kind, Config: map[string]any{"socket": "tcp://" + net.JoinHostPort(peer, port), "tls_verify": true}, Secrets: map[string]any{"ca_cert": ca, "client_cert": client, "client_key": key}}
			c, e := NewEngine(m)
			if e != nil {
				t.Fatal(e)
			}
			v, e := c.Version(t.Context())
			c.Close()
			if peer == "localhost" && (e != nil || v != "fixture") || peer == ip && (e != ErrRequest || v != "") {
				t.Fatal(kind, peer, e)
			}
		}
	}
}
