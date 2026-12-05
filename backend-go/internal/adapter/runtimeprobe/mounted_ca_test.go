package runtimeprobe

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestMountedCAChangesBetweenReads(t *testing.T) {
	var requests atomic.Int32
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); w.Write([]byte(`{"items":[]}`)) }))
	defer s.Close()
	m := kubeMaterial(t, s, "", "mounted-ca")
	c, e := NewKubernetes(m)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	p := filepath.Join(os.Getenv(kubeCADirEnv), "ca.pem")
	check := func(want error, count int32) {
		t.Helper()
		_, e := c.Namespaces(t.Context())
		if e != want || requests.Load() != count {
			t.Fatal("unexpected TLS result", e, requests.Load())
		}
	}
	check(nil, 1)
	pub, priv, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(2), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, e := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, priv)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600); e != nil {
		t.Fatal(e)
	}
	check(ErrRequest, 1)
	if e = os.Remove(p); e != nil {
		t.Fatal(e)
	}
	check(ErrAuth, 1)
	if e = os.WriteFile(p, []byte("not a certificate"), 0600); e != nil {
		t.Fatal(e)
	}
	check(ErrAuth, 1)
	if e = os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw}), 0600); e != nil {
		t.Fatal(e)
	}
	check(nil, 2)
}
func TestMountedCADirectory(t *testing.T) {
	dir, other := t.TempDir(), t.TempDir()
	if e := os.WriteFile(filepath.Join(dir, "ca"), []byte("inside"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink("ca", filepath.Join(dir, "projected")); e != nil {
		t.Fatal(e)
	}
	if b, e := readMountedCA(dir, "projected"); e != nil || string(b) != "inside" {
		t.Fatal(e)
	}
	out := filepath.Join(other, "outside")
	if e := os.WriteFile(out, []byte("other"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(out, filepath.Join(dir, "outside")); e != nil {
		t.Fatal(e)
	}
	for _, pair := range [][2]string{{dir, "outside"}, {dir, out}, {dir, ".."}, {dir, "."}, {"", out}, {"/", out}} {
		if b, e := readMountedCA(pair[0], pair[1]); e == nil || b != nil {
			t.Fatal("unexpected file access")
		}
	}
}
