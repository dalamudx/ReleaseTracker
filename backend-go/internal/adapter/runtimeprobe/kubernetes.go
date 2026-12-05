package runtimeprobe

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	domain "github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"io"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
)

// Kubernetes owns its transport. Never change client-go globals or use the process's default kubeconfig.
type Kubernetes struct {
	mounted    func() (*Kubernetes, error)
	client     *http.Client
	wire       *http.Transport
	base       string
	namespaces []string
}

func (*Kubernetes) String() string {
	return "Kubernetes runtime client (private configuration omitted)"
}
func (p *Kubernetes) GoString() string { return p.String() }
func NewKubernetes(m domain.Material) (*Kubernetes, error) {
	cfg, e := kubeConfig(m, rest.InClusterConfig)
	if e != nil {
		return nil, e
	}
	if cfg.CAFile != "" && m.Config["in_cluster"] != true && len(cfg.CAData) == 0 {
		root, name := os.Getenv(kubeCADirEnv), cfg.CAFile
		// Reload on every operation: pooled TLS connections must not outlive changes to mounted trust.
		return &Kubernetes{namespaces: domain.ConfiguredNamespaces(m.Config), mounted: func() (*Kubernetes, error) {
			b, err := readMountedCA(root, name)
			if err != nil {
				return nil, err
			}
			c := *cfg
			c.CAFile = ""
			c.CAData = b
			return kubeClient(&c)
		}}, nil
	}
	if len(cfg.CAData) > 0 {
		cfg.CAFile = ""
	}
	k, e := kubeClient(cfg)
	if e == nil {
		k.namespaces = domain.ConfiguredNamespaces(m.Config)
	}
	return k, e
}
func kubeConfig(m domain.Material, inCluster func() (*rest.Config, error)) (*rest.Config, error) {
	if m.Kind != "kubernetes" {
		return nil, domain.ErrMaterial
	}
	if flag, ok := m.Config["in_cluster"]; ok {
		b, ok := flag.(bool)
		if !ok {
			return nil, domain.ErrMaterial
		}
		if b {
			c, e := inCluster()
			if e != nil || c == nil || c.CAFile == "" && len(c.CAData) == 0 {
				return nil, ErrAuth
			}
			return c, nil
		}
	}
	raw, _ := m.Secrets["kubeconfig"].(string)
	if strings.TrimSpace(raw) == "" {
		return nil, ErrAuth
	}
	config, e := clientcmd.Load([]byte(raw))
	if e != nil {
		return nil, domain.ErrMaterial
	}
	name := config.CurrentContext
	if x, ok := m.Config["context"]; ok {
		v, ok := x.(string)
		if !ok || strings.TrimSpace(v) == "" {
			return nil, domain.ErrMaterial
		}
		name = v
	}
	ctx := config.Contexts[name]
	if ctx == nil {
		return nil, domain.ErrMaterial
	}
	cluster, user := config.Clusters[ctx.Cluster], config.AuthInfos[ctx.AuthInfo]
	if cluster == nil || user == nil {
		return nil, ErrAuth
	}
	if cluster.ProxyURL != "" || user.ClientCertificate != "" || user.ClientKey != "" || user.TokenFile != "" || user.Exec != nil || user.AuthProvider != nil || user.Impersonate != "" || user.ImpersonateUID != "" || len(user.ImpersonateGroups) > 0 || len(user.ImpersonateUserExtra) > 0 {
		return nil, ErrUnsupportedKubeAuth
	}
	if cluster.InsecureSkipTLSVerify {
		return nil, ErrUnsupportedKubeAuth
	}
	if user.Token == "" && user.Username == "" && len(user.ClientCertificateData) == 0 {
		return nil, ErrAuth
	}
	if (len(user.ClientCertificateData) == 0) != (len(user.ClientKeyData) == 0) || (user.Username == "") != (user.Password == "") {
		return nil, ErrAuth
	}
	return &rest.Config{Host: cluster.Server, BearerToken: user.Token, Username: user.Username, Password: user.Password, TLSClientConfig: rest.TLSClientConfig{ServerName: cluster.TLSServerName, CAFile: cluster.CertificateAuthority, CAData: cluster.CertificateAuthorityData, CertData: user.ClientCertificateData, KeyData: user.ClientKeyData}}, nil
}

var ErrUnsupportedKubeAuth = errors.New("unsupported_kubernetes_authentication")

func kubeClient(c *rest.Config) (*Kubernetes, error) {
	u, e := url.Parse(c.Host)
	if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" {
		return nil, domain.ErrMaterial
	}
	tls, e := rest.TLSConfigFor(c)
	if e != nil {
		return nil, ErrAuth
	}
	wire := http.DefaultTransport.(*http.Transport).Clone()
	wire.TLSClientConfig = tls
	rt, e := rest.HTTPWrappersForConfig(c, wire)
	if e != nil {
		wire.CloseIdleConnections()
		return nil, ErrAuth
	}
	return &Kubernetes{client: &http.Client{Transport: rt, Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, wire: wire, base: strings.TrimRight(u.String(), "/")}, nil
}
func (k *Kubernetes) Close() error {
	if k.wire != nil {
		k.wire.CloseIdleConnections()
	}
	return nil
}

// getJSON is only called with paths built from validated Kubernetes resource coordinates.
func (k *Kubernetes) getJSON(ctx context.Context, path string, out any) error {
	return k.getAs(ctx, path, "application/json", out)
}
func (k *Kubernetes) getAs(ctx context.Context, path, media string, out any) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	if k.mounted != nil {
		client, e := k.mounted()
		if e != nil {
			return e
		}
		defer client.Close()
		return client.getAs(ctx, path, media, out)
	}
	r, e := http.NewRequestWithContext(ctx, http.MethodGet, k.base+path, nil)
	if e != nil {
		return domain.ErrMaterial
	}
	r.Header.Set("Accept", media)
	res, e := k.client.Do(r)
	if e != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrRequest
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 401, 403:
		return ErrAuth
	case 404:
		return ErrMissing
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return ErrRequest
	}
	const max = 8 << 20
	b, e := io.ReadAll(io.LimitReader(res.Body, max+1))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if e != nil || len(b) > max || json.Unmarshal(bytes.TrimSpace(b), out) != nil {
		return ErrResponse
	}
	return nil
}
func (k *Kubernetes) Namespaces(ctx context.Context) ([]string, error) {
	var list struct {
		Items []struct{ Metadata struct{ Name string } }
	}
	if e := k.getJSON(ctx, "/api/v1/namespaces", &list); e != nil {
		return nil, e
	}
	if list.Items == nil {
		return nil, ErrResponse
	}
	names := []string{}
	for _, item := range list.Items {
		if item.Metadata.Name != "" {
			names = append(names, item.Metadata.Name)
		}
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}
