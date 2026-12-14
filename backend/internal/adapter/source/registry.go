package source

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
)

const hubRegistry = "registry-1.docker.io"
const manifestAccept = "application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json, application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json"

var registryTag = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
var sha256Digest = regexp.MustCompile(`(?i)^sha256:[0-9a-f]{64}$`)
var blobPath = regexp.MustCompile(`(?i)/blobs/[^/]+:`)
var errRegistryURL = errors.New("registry_url_rejected")
var errRegistryTransport = errors.New("registry_request_failed")
var errRegistryPayload = errors.New("registry_invalid_response")

func registryToken(c *discovery.Credential) string {
	if c == nil {
		return ""
	}
	password := strings.TrimSpace(c.Password)
	if password == "" {
		password = strings.TrimSpace(c.Token)
	}
	if user := strings.TrimSpace(c.Username); user != "" && password != "" {
		return user + ":" + password
	}
	return c.Token
}

// RegistryScan holds exchanged credentials only for one source in one scan. Do not share it across workers.
type RegistryScan struct {
	origin                              *url.URL
	image, configured, bearer, provider string
	named, redirects, authReady         bool
	client                              http.Client
}

func OpenRegistry(c discovery.Source, transport http.RoundTripper) (*RegistryScan, error) {
	if c.Kind != "container" {
		return nil, errors.New("wrong_source_type")
	}
	if c.CredentialName != "" && c.Credential == nil {
		return nil, errors.New("registry_authentication_failed")
	}
	strip := func(s string) string {
		return strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(s), "https://"), "http://"), "/")
	}
	host := strip(c.Registry)
	if host == "docker.io" || host == "" {
		host = hubRegistry
	}
	origin, err := url.Parse("https://" + host)
	if err != nil || origin.Hostname() == "" || origin.User != nil || origin.Path != "" || origin.RawQuery != "" || origin.Fragment != "" || origin.ForceQuery {
		return nil, errRegistryURL
	}
	image := strings.Trim(strip(c.Image), "/")
	image = strings.TrimPrefix(image, host+"/")
	if host == hubRegistry {
		image = strings.TrimPrefix(image, "docker.io/")
	}
	for _, s := range strings.Split(image, "/") {
		if !repoPart(s) {
			return nil, errRegistryURL
		}
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	r := &RegistryScan{origin: origin, image: image, configured: registryToken(c.Credential), named: c.CredentialName != "", redirects: c.AllowRedirects, client: http.Client{Transport: transport, Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	switch host {
	case hubRegistry:
		r.provider = "hub"
	case "quay.io":
		r.provider = "quay"
	case "ghcr.io":
		r.provider = "github"
	}
	return r, nil
}
func sameRegistryOrigin(a, b *url.URL) bool {
	port := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		return "443"
	}
	return a != nil && b != nil && a.Scheme == "https" && b.Scheme == "https" && b.User == nil && a.User == nil && b.Hostname() != "" && strings.EqualFold(a.Hostname(), b.Hostname()) && port(a) == port(b)
}
func registryHeader(token string) string {
	if token == "" {
		return ""
	}
	if strings.Contains(token, ":") {
		return "Basic " + base64.StdEncoding.EncodeToString([]byte(token))
	}
	return "Bearer " + token
}
func (r *RegistryScan) auth() string {
	if r.bearer != "" {
		return "Bearer " + r.bearer
	}
	return registryHeader(r.configured)
}
func (r *RegistryScan) request(ctx context.Context, origin *url.URL, method, endpoint string, headers http.Header, budget *int) (*http.Response, error) {
	visited := map[string]bool{}
	for {
		u, err := url.Parse(endpoint)
		if err != nil || !sameRegistryOrigin(origin, u) || u.Fragment != "" || blobPath.MatchString(u.Path) {
			return nil, errRegistryURL
		}
		if visited[u.String()] || len(visited) > 5 {
			return nil, errors.New("registry_redirect_limit")
		}
		visited[u.String()] = true
		req, err := http.NewRequestWithContext(ctx, method, u.String(), nil)
		if err != nil {
			return nil, errRegistryURL
		}
		req.Header = headers.Clone()
		if budget != nil {
			if *budget <= 0 {
				return nil, errors.New("registry_metadata_budget")
			}
			(*budget)--
		}
		res, err := r.client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if cause := transportFailure(err); cause != errProviderRequest {
				return nil, cause
			}
			return nil, errRegistryTransport
		}
		if res.StatusCode < 300 || res.StatusCode >= 400 {
			res.Request = req
			return res, nil
		}
		res.Body.Close()
		if !r.redirects || res.Header.Get("Location") == "" {
			return nil, errors.New("registry_redirect_rejected")
		}
		u, err = u.Parse(res.Header.Get("Location"))
		if err != nil {
			return nil, errRegistryURL
		}
		endpoint = u.String()
	}
}
func readRegistryJSON(res *http.Response, out any) error {
	defer res.Body.Close()
	const maxBody = 8 << 20
	data, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if err != nil || len(data) > maxBody || json.Unmarshal(data, out) != nil {
		return errRegistryPayload
	}
	return nil
}
func authorization(value string) http.Header {
	h := http.Header{}
	if value != "" {
		h.Set("Authorization", value)
	}
	return h
}
func (r *RegistryScan) exchange(ctx context.Context) error {
	var realm, service string
	switch r.origin.Host {
	case hubRegistry:
		realm, service = "https://auth.docker.io/token", "registry.docker.io"
	case "ghcr.io":
		realm, service = "https://ghcr.io/token", "ghcr.io"
	default:
		res, err := r.request(ctx, r.origin, "GET", r.origin.String()+"/v2/", nil, nil)
		if err != nil {
			return err
		}
		if res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500 {
			return r.responseFailure(res, false)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusUnauthorized {
			return nil
		}
		scheme, params, _ := strings.Cut(res.Header.Get("WWW-Authenticate"), " ")
		if !strings.EqualFold(scheme, "Bearer") {
			return nil
		}
		for _, part := range strings.Split(params, ",") {
			k, v, _ := strings.Cut(strings.TrimSpace(part), "=")
			v = strings.Trim(strings.TrimSpace(v), `"`)
			switch k {
			case "realm":
				realm = v
			case "service":
				service = v
			}
		}
	}
	if realm == "" {
		return errRegistryPayload
	}
	u, err := url.Parse(realm)
	if err != nil || !sameRegistryOrigin(u, u) {
		return errRegistryURL
	}
	h := http.Header{}
	if sameRegistryOrigin(r.origin, u) {
		h = authorization(registryHeader(r.configured))
		if r.provider == "" {
			switch u.Path {
			case "/service/token":
				r.provider = "harbor"
			case "/v2/auth":
				r.provider = "quay"
			}
		}
	}
	q := u.Query()
	q.Set("scope", "repository:"+r.image+":pull")
	q.Set("service", service)
	u.RawQuery = q.Encode()
	res, err := r.request(ctx, u, "GET", u.String(), h, nil)
	if err != nil {
		return err
	}
	if res.StatusCode != 200 {
		return r.responseFailure(res, r.credentialError(res.StatusCode))
	}
	var token struct {
		Token  string
		Access string `json:"access_token"`
	}
	if err := readRegistryJSON(res, &token); err != nil {
		return err
	}
	if token.Token == "" {
		token.Token = token.Access
	}
	if strings.TrimSpace(token.Token) == "" {
		return errRegistryPayload
	}
	r.bearer = token.Token
	return ctx.Err()
}
func (r *RegistryScan) credentialError(status int) bool {
	return (r.named || r.configured != "") && (status == 401 || status == 403)
}

func (r *RegistryScan) responseFailure(res *http.Response, classify bool) error {
	defer res.Body.Close()
	_, password, _ := strings.Cut(r.configured, ":")
	f := httpFailure(res, time.Now(), r.configured, password, r.bearer, base64.StdEncoding.EncodeToString([]byte(r.configured)))
	if classify {
		f.kind = RegistryTagListFailure(res.StatusCode)
	}
	return f
}

// Tags returns a complete inventory or an error, never the prefix of a failed scan.
func (r *RegistryScan) Tags(ctx context.Context) ([]string, error) {
	endpoint := r.origin.String() + "/v2/" + r.image + "/tags/list?n=1000"
	visited := map[string]bool{}
	tags := []string{}
	for endpoint != "" {
		if visited[endpoint] || len(visited) >= 1000 {
			return nil, errors.New("registry_pagination_limit")
		}
		visited[endpoint] = true
		res, err := r.pull(ctx, "GET", endpoint, "")
		if err != nil {
			return nil, err
		}
		if res.StatusCode < 200 || res.StatusCode >= 300 {
			return nil, r.responseFailure(res, res.StatusCode == 401 || res.StatusCode == 403 || res.StatusCode == 404)
		}
		var page struct{ Tags []string }
		if err := readRegistryJSON(res, &page); err != nil {
			return nil, err
		}
		tags = append(tags, page.Tags...)
		endpoint = ""
		for _, link := range strings.Split(strings.Join(res.Header.Values("Link"), ","), ",") {
			part, rel, ok := strings.Cut(link, ";")
			if !ok || !strings.Contains(rel, `rel="next"`) {
				continue
			}
			next := strings.Trim(strings.TrimSpace(part), "<>")
			if next == "" {
				break
			}
			u, err := res.Request.URL.Parse(next)
			if err != nil || !sameRegistryOrigin(r.origin, u) {
				return nil, errRegistryURL
			}
			endpoint = u.String()
			break
		}
	}
	return tags, nil
}

type RegistryObservation struct {
	Tag, Digest, MediaType       string
	Modified, Pushed, Registered *time.Time
}

func registryDate(s string) *time.Time {
	if d := sourceDate(s); d != nil {
		return d
	}
	if d, err := http.ParseTime(s); err == nil {
		d = d.UTC()
		return &d
	}
	return nil
}

// Tags and manifests share one authorization per scan, including anonymous and Basic registries.
func (r *RegistryScan) pull(ctx context.Context, method, endpoint, accept string) (*http.Response, error) {
	for retry := false; ; retry = true {
		if !r.authReady {
			if err := r.exchange(ctx); err != nil {
				return nil, err
			}
			if retry && r.bearer == "" {
				return nil, errRegistryPayload
			}
			r.authReady = true
		}
		h := authorization(r.auth())
		if accept != "" {
			h.Set("Accept", accept)
		}
		res, err := r.request(ctx, r.origin, method, endpoint, h, nil)
		if err != nil {
			return nil, err
		}
		if !retry && res.StatusCode == http.StatusUnauthorized && r.bearer != "" {
			res.Body.Close()
			r.bearer, r.authReady = "", false
			continue
		}
		if r.credentialError(res.StatusCode) {
			return nil, r.responseFailure(res, true)
		}
		return res, nil
	}
}

func (r *RegistryScan) Resolve(ctx context.Context, tag string) (RegistryObservation, error) {
	if !registryTag.MatchString(tag) {
		return RegistryObservation{}, errRegistryURL
	}
	endpoint := r.origin.String() + "/v2/" + r.image + "/manifests/" + tag
	var failure error
	for attempt := 0; attempt < 3; attempt++ {
		for _, method := range []string{"HEAD", "GET"} {
			res, err := r.pull(ctx, method, endpoint, manifestAccept)
			if err != nil {
				if !errors.Is(err, errRegistryTransport) {
					return RegistryObservation{}, err
				}
				failure = err
				break
			}
			res.Body.Close()
			status := res.StatusCode
			if status == 404 {
				return RegistryObservation{}, errors.New("manifest_not_found")
			}
			if status == 401 {
				return RegistryObservation{}, errors.New("manifest_unauthorized")
			}
			if status < 200 || status >= 300 {
				failure = errors.New("manifest_" + strings.ToLower(method) + "_http_" + strconv.Itoa(status))
				if status != 429 && status < 500 {
					return RegistryObservation{}, failure
				}
				break
			}
			digest := res.Header.Get("Docker-Content-Digest")
			if digest != "" {
				observation := RegistryObservation{Tag: tag, Digest: digest, MediaType: res.Header.Get("Content-Type")}
				if sha256Digest.MatchString(digest) {
					observation.Modified = registryDate(res.Header.Get("Last-Modified"))
				}
				return observation, nil
			}
			if method == "GET" {
				return RegistryObservation{}, errors.New("manifest_digest_header_missing")
			}
		}
		if attempt < 2 {
			delay := time.Duration(1+attempt*2) * (100*time.Millisecond + time.Duration(rand.IntN(200))*time.Millisecond)
			select {
			case <-ctx.Done():
				return RegistryObservation{}, ctx.Err()
			case <-time.After(delay):
			}
		}
	}
	return RegistryObservation{}, failure
}
