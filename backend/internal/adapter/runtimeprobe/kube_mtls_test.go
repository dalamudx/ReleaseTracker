package runtimeprobe

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestKubeUsesBoundClientCertificate(t *testing.T) {
	pub, key, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "fixture-client"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, IsCA: true, BasicConstraintsValid: true}
	der, e := x509.CreateCertificate(rand.Reader, template, template, pub, key)
	if e != nil {
		t.Fatal(e)
	}
	cert, e := x509.ParseCertificate(der)
	if e != nil {
		t.Fatal(e)
	}
	roots := x509.NewCertPool()
	roots.AddCert(cert)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || !r.TLS.VerifiedChains[0][0].Equal(cert) || r.Header.Get("Authorization") != "" {
			t.Error("wrong client identity")
		}
		io.WriteString(w, `{"items":[]}`)
	}))
	srv.TLS = &tls.Config{ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: roots, MinVersion: tls.VersionTLS12}
	srv.StartTLS()
	defer srv.Close()
	m := kubeMaterial(t, srv, "a", "")
	var cfg map[string]any
	if e = json.Unmarshal([]byte(m.Secrets["kubeconfig"].(string)), &cfg); e != nil {
		t.Fatal(e)
	}
	keyDER, e := x509.MarshalPKCS8PrivateKey(key)
	if e != nil {
		t.Fatal(e)
	}
	embed := func(typ string, data []byte) string {
		return base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: data}))
	}
	cfg["users"].([]any)[0].(map[string]any)["user"] = map[string]string{"client-certificate-data": embed("CERTIFICATE", der), "client-key-data": embed("PRIVATE KEY", keyDER)}
	b, e := json.Marshal(cfg)
	if e != nil {
		t.Fatal(e)
	}
	m.Secrets["kubeconfig"] = string(b)
	c, e := NewKubernetes(m)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	items, e := c.Namespaces(t.Context())
	if e != nil || items == nil || len(items) != 0 {
		t.Fatal(e)
	}
	for _, obj := range []any{c, &Portainer{key: "fixture-secret"}} {
		s := fmt.Sprintf("%+v %#v", obj, obj)
		if strings.Contains(s, "fixture") || strings.Contains(s, srv.URL) {
			t.Fatal("private runtime diagnostic")
		}
	}
}
