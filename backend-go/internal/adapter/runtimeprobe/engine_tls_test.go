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

func issueEngineTestCert(t *testing.T, usage x509.ExtKeyUsage, ips ...net.IP) (tls.Certificate, string, string) {
	t.Helper()
	pub, priv, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"localhost", "127.0.0.1"}, IPAddresses: ips, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{usage}, IsCA: true, BasicConstraintsValid: true}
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

func TestEngineMTLSRequiresNamedPeer(t *testing.T) {
	_, client, key := issueEngineTestCert(t, x509.ExtKeyUsageClientAuth)
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM([]byte(client))
	for _, name := range []string{"matching-IP", "different-IP", "DNS-only"} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if len(r.TLS.VerifiedChains) == 0 {
					t.Error("missing client identity")
				}
				w.Write([]byte(`{"Version":"fixture","APIVersion":"1.41"}`))
			}))
			defer server.Close()
			addr := server.Listener.Addr().(*net.TCPAddr)
			var ips []net.IP
			switch name {
			case "matching-IP":
				ips = []net.IP{addr.IP}
			case "different-IP":
				ips = []net.IP{net.ParseIP("192.0.2.1")}
			}
			host, ca, _ := issueEngineTestCert(t, x509.ExtKeyUsageServerAuth, ips...)
			server.TLS = &tls.Config{Certificates: []tls.Certificate{host}, ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert, MinVersion: tls.VersionTLS12}
			server.StartTLS()
			ip, port, e := net.SplitHostPort(addr.String())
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
					ok := peer == "localhost" || name == "matching-IP"
					if ok && (e != nil || v != "fixture") || !ok && (e != ErrRequest || v != "") {
						t.Fatal(kind, peer, e)
					}
				}
			}
		})
	}
}
