package runtimeprobe

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	domain "github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Engine performs read-only Docker/Podman probes; responses never authorize mutations.
type Engine struct {
	client      *http.Client
	target      string
	dockerRoute map[string]any
}

func (*Engine) String() string     { return "engine runtime client (private configuration omitted)" }
func (c *Engine) GoString() string { return c.String() }

var apiVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+(?:\.[0-9]+)?$`)

func NewEngine(m domain.Material) (*Engine, error) {
	if m.Kind != "docker" && m.Kind != "podman" {
		return nil, domain.ErrMaterial
	}
	raw, _ := m.Config["socket"].(string)
	u, e := url.Parse(raw)
	if e != nil || u.User != nil || u.Fragment != "" || u.RawQuery != "" {
		return nil, domain.ErrMaterial
	}
	verify := false
	if v, ok := m.Config["tls_verify"]; ok {
		verify, ok = v.(bool)
		if !ok {
			return nil, domain.ErrMaterial
		}
	}
	wire := http.DefaultTransport.(*http.Transport).Clone()
	wire.Proxy = nil
	var base string
	switch u.Scheme {
	case "unix":
		if u.Host != "" || !filepath.IsAbs(u.Path) || verify {
			return nil, domain.ErrMaterial
		}
		socket := u.Path
		wire.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		}
		base = "http://localhost"
	case "tcp":
		if u.Hostname() == "" || u.Port() == "" || u.Path != "" && u.Path != "/" {
			return nil, domain.ErrMaterial
		}
		if _, err := netip.ParseAddr(u.Hostname()); err == nil && !verify {
			return nil, ErrAuth
		}
		base = "http://" + u.Host
		if verify {
			cfg := &tls.Config{MinVersion: tls.VersionTLS12}
			secret := func(k string) (string, bool) {
				v := m.Secrets[k]
				if v == nil {
					return "", true
				}
				s, ok := v.(string)
				return s, ok
			}
			ca, ok := secret("ca_cert")
			if !ok {
				return nil, ErrAuth
			}
			if ca != "" {
				cfg.RootCAs = x509.NewCertPool()
				if !cfg.RootCAs.AppendCertsFromPEM([]byte(ca)) {
					return nil, ErrAuth
				}
			}
			cert, ok := secret("client_cert")
			key, ok2 := secret("client_key")
			if !ok || !ok2 || (cert == "") != (key == "") {
				return nil, ErrAuth
			}
			if cert != "" {
				pair, e := tls.X509KeyPair([]byte(cert), []byte(key))
				if e != nil {
					return nil, ErrAuth
				}
				cfg.Certificates = []tls.Certificate{pair}
			}
			wire.TLSClientConfig = cfg
			base = "https://" + u.Host
		}
	default:
		return nil, domain.ErrMaterial
	}
	path := "/version"
	if m.Kind == "podman" {
		ver := "4.0.0"
		if raw := m.Config["api_version"]; raw != nil {
			var ok bool
			ver, ok = raw.(string)
			ver = strings.TrimPrefix(ver, "v")
			if !ok || !apiVersion.MatchString(ver) {
				return nil, domain.ErrMaterial
			}
		}
		path = "/v" + ver + "/libpod/version"
	}
	var route map[string]any
	if m.Kind == "docker" {
		route = dockerIdentityRoute(m, raw, verify)
	}
	return &Engine{client: &http.Client{Transport: wire, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Timeout: 20 * time.Second}, target: base + path, dockerRoute: route}, nil
}
func (e *Engine) Close() error { e.client.CloseIdleConnections(); return nil }
func (e *Engine) Version(ctx context.Context) (string, error) {
	var doc struct{ Version, APIVersion string }
	if err := e.getJSON(ctx, e.target, &doc); err != nil {
		return "", err
	}
	if doc.Version == "" || !apiVersion.MatchString(doc.APIVersion) {
		return "", ErrResponse
	}
	return doc.Version, nil
}

func (e *Engine) getJSON(ctx context.Context, target string, out any) error {
	req, err := http.NewRequestWithContext(ctx, "GET", target, nil)
	if err != nil {
		return domain.ErrMaterial
	}
	resp, err := e.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrRequest
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 401, 403:
		return ErrAuth
	case 404:
		return ErrMissing
	}
	if resp.StatusCode != 200 {
		return ErrRequest
	}
	const max = 1 << 20
	b, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil || len(b) > max || json.Unmarshal(b, out) != nil {
		return ErrResponse
	}
	return nil
}
