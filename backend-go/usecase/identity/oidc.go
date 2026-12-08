package identity

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

var (
	ErrOIDCNotFound   = errors.New("OIDC provider not found")
	ErrOIDCConflict   = errors.New("OIDC conflict")
	ErrOIDCBadRequest = errors.New("OIDC bad request")
	ErrOIDCForbidden  = errors.New("OIDC forbidden")
	ErrOIDCReauth     = errors.New("Current password is invalid")
)

type OIDCError struct {
	Kind   error
	Detail string
}

func (e *OIDCError) Error() string { return e.Detail }
func (e *OIDCError) Unwrap() error { return e.Kind }

func oidcErr(kind error, detail string) error {
	return &OIDCError{Kind: kind, Detail: detail}
}

type OIDCProvider struct {
	ID               int64   `json:"id"`
	Name             string  `json:"name"`
	Slug             string  `json:"slug"`
	IssuerURL        *string `json:"issuer_url"`
	DiscoveryEnabled bool    `json:"discovery_enabled"`
	ClientID         string  `json:"client_id"`
	ClientSecret     *string `json:"-"`
	AuthorizationURL *string `json:"authorization_url"`
	TokenURL         *string `json:"token_url"`
	UserInfoURL      *string `json:"userinfo_url"`
	JWKSURI          *string `json:"jwks_uri"`
	Scopes           string  `json:"scopes"`
	Enabled          bool    `json:"enabled"`
	IconURL          *string `json:"icon_url"`
	Description      *string `json:"description"`
	CreatedAt        *string `json:"created_at"`
	UpdatedAt        *string `json:"updated_at"`
}

type PublicOIDCProvider struct {
	Slug        string  `json:"slug"`
	Name        string  `json:"name"`
	IconURL     *string `json:"icon_url"`
	Description *string `json:"description"`
}

type AdminBindingStatus struct {
	Bound        bool    `json:"bound"`
	Issuer       *string `json:"issuer"`
	Subject      *string `json:"subject"`
	ProviderID   *int64  `json:"provider_id"`
	ProviderSlug *string `json:"provider_slug"`
}

type OIDCIdentity struct {
	Issuer  string
	Subject string
}

type OIDCProviderPatch struct {
	Name             *string
	IssuerURL        *string
	DiscoveryEnabled *bool
	ClientID         *string
	ClientSecret     *string
	AuthorizationURL *string
	TokenURL         *string
	UserInfoURL      *string
	JWKSURI          *string
	Scopes           *string
	Enabled          *bool
	IconURL          *string
	Description      *string
}
type OAuthState struct {
	State                 string
	ProviderSlug          string
	CodeVerifier          string
	Nonce                 string
	FlowType              string
	InitiatingAdminUserID *int64
	BrowserBindingHash    string
	ExpiresAt             time.Time
}

var encodedPathDelimiterRE = regexp.MustCompile(`(?i)%(?:2e|2f|5c)`)

func parseHTTPSURL(raw, field string) (string, *url.URL, error) {
	normalized := strings.TrimSpace(raw)
	if normalized == "" {
		return "", nil, oidcErr(ErrOIDCBadRequest, field+" is required")
	}
	if strings.Contains(normalized, "\\") {
		return "", nil, oidcErr(ErrOIDCBadRequest, field+" must be a valid absolute HTTPS URL")
	}
	for i := 0; i < len(normalized); i++ {
		if normalized[i] < 0x20 || normalized[i] == 0x7f {
			return "", nil, oidcErr(ErrOIDCBadRequest, field+" must be a valid absolute HTTPS URL")
		}
	}
	u, err := url.Parse(normalized)
	if err != nil {
		return "", nil, oidcErr(ErrOIDCBadRequest, field+" must be a valid absolute HTTPS URL")
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || n > 65535 {
			return "", nil, oidcErr(ErrOIDCBadRequest, field+" must be a valid absolute HTTPS URL")
		}
	}
	if u.Scheme != "https" || u.Host == "" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || strings.Contains(normalized, "#") {
		return "", nil, oidcErr(ErrOIDCBadRequest, field+" must be a valid absolute HTTPS URL")
	}
	return normalized, u, nil
}

func RequireHTTPSURL(raw, field string) (string, error) {
	norm, _, err := parseHTTPSURL(raw, field)
	return norm, err
}

func RequireCanonicalHTTPSBaseURL(raw string) (string, error) {
	_, u, err := parseHTTPSURL(raw, "System BASE URL")
	if err != nil {
		return "", err
	}
	if u.RawQuery != "" || strings.Contains(strings.TrimSpace(raw), "?") {
		return "", oidcErr(ErrOIDCBadRequest, "System BASE URL must not contain a query or fragment")
	}
	escPath := strings.TrimRight(u.EscapedPath(), "/")
	rawPath := strings.TrimRight(u.Path, "/")
	if strings.Contains(rawPath, "//") || strings.Contains(escPath, "//") || encodedPathDelimiterRE.MatchString(escPath) {
		return "", oidcErr(ErrOIDCBadRequest, "System BASE URL path must be canonical")
	}
	for _, seg := range strings.Split(rawPath, "/") {
		if seg == "." || seg == ".." {
			return "", oidcErr(ErrOIDCBadRequest, "System BASE URL path must be canonical")
		}
	}
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	netloc := host
	if p := u.Port(); p != "" && p != "443" {
		netloc = host + ":" + p
	}
	return "https://" + netloc + rawPath, nil
}

func GeneratePKCEPair() (verifier, challenge string, err error) {
	var raw [32]byte
	if _, err = rand.Read(raw[:]); err != nil {
		return "", "", err
	}
	verifier = base64.RawURLEncoding.EncodeToString(raw[:])
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}

func RandomTokenURLSafe(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func HashBrowserBinding(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

var allowedIDTokenAlgs = []string{
	"RS256", "RS384", "RS512",
	"PS256", "PS384", "PS512",
	"ES256", "ES384", "ES512",
}

type OIDCClient struct {
	HTTP *http.Client
}

func (c *OIDCClient) httpClient(timeout time.Duration) *http.Client {
	if c != nil && c.HTTP != nil {
		cp := *c.HTTP
		cp.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		if cp.Timeout == 0 {
			cp.Timeout = timeout
		}
		return &cp
	}
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func (c *OIDCClient) ResolveEndpoints(ctx context.Context, p OIDCProvider) (OIDCProvider, error) {
	if p.IssuerURL == nil || strings.TrimSpace(*p.IssuerURL) == "" {
		return OIDCProvider{}, oidcErr(ErrOIDCBadRequest, "OIDC provider issuer URL is required")
	}
	issuerURL, err := RequireHTTPSURL(*p.IssuerURL, "OIDC issuer URL")
	if err != nil {
		return OIDCProvider{}, err
	}
	p.IssuerURL = &issuerURL
	if p.DiscoveryEnabled {
		discURL := strings.TrimRight(issuerURL, "/") + "/.well-known/openid-configuration"
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, discURL, nil)
		if err != nil {
			return OIDCProvider{}, oidcErr(ErrOIDCBadRequest, "OIDC discovery failed")
		}
		resp, err := c.httpClient(10 * time.Second).Do(req)
		if err != nil {
			return OIDCProvider{}, oidcErr(ErrOIDCBadRequest, "OIDC discovery failed")
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if readErr != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return OIDCProvider{}, oidcErr(ErrOIDCBadRequest, "OIDC discovery failed")
		}
		var doc map[string]any
		if err := json.Unmarshal(body, &doc); err != nil {
			return OIDCProvider{}, oidcErr(ErrOIDCBadRequest, "OIDC discovery failed")
		}
		gotIssuer, _ := doc["issuer"].(string)
		if gotIssuer != issuerURL {
			return OIDCProvider{}, oidcErr(ErrOIDCBadRequest, "OIDC discovery issuer does not match configured issuer")
		}
		optStr := func(k string) (*string, error) {
			v, exists := doc[k]
			if !exists || v == nil {
				return nil, nil
			}
			s, ok := v.(string)
			if !ok {
				return nil, oidcErr(ErrOIDCBadRequest, "OIDC discovery returned an insecure or invalid endpoint")
			}
			norm, err := RequireHTTPSURL(s, "OIDC "+k)
			if err != nil {
				return nil, oidcErr(ErrOIDCBadRequest, "OIDC discovery returned an insecure or invalid endpoint")
			}
			return &norm, nil
		}
		if p.AuthorizationURL, err = optStr("authorization_endpoint"); err != nil {
			return OIDCProvider{}, err
		}
		if p.TokenURL, err = optStr("token_endpoint"); err != nil {
			return OIDCProvider{}, err
		}
		if p.JWKSURI, err = optStr("jwks_uri"); err != nil {
			return OIDCProvider{}, err
		}
		if p.UserInfoURL, err = optStr("userinfo_endpoint"); err != nil {
			return OIDCProvider{}, err
		}
	}
	if p.AuthorizationURL == nil || *p.AuthorizationURL == "" || p.TokenURL == nil || *p.TokenURL == "" || p.JWKSURI == nil || *p.JWKSURI == "" {
		return OIDCProvider{}, oidcErr(ErrOIDCBadRequest, "OIDC authorization, token, and JWKS endpoints are required")
	}
	if _, err := RequireHTTPSURL(*p.AuthorizationURL, "OIDC authorization URL"); err != nil {
		return OIDCProvider{}, err
	}
	if _, err := RequireHTTPSURL(*p.TokenURL, "OIDC token URL"); err != nil {
		return OIDCProvider{}, err
	}
	if _, err := RequireHTTPSURL(*p.JWKSURI, "OIDC JWKS URL"); err != nil {
		return OIDCProvider{}, err
	}
	if p.UserInfoURL != nil && *p.UserInfoURL != "" {
		if _, err := RequireHTTPSURL(*p.UserInfoURL, "OIDC UserInfo URL"); err != nil {
			return OIDCProvider{}, err
		}
	}
	return p, nil
}

func (c *OIDCClient) BuildAuthorizationURL(ctx context.Context, p OIDCProvider, redirectURI, state, codeChallenge, nonce string) (string, error) {
	resolved, err := c.ResolveEndpoints(ctx, p)
	if err != nil {
		return "", err
	}
	scopes := resolved.Scopes
	if scopes == "" {
		scopes = "openid email profile"
	}
	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", resolved.ClientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("scope", scopes)
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", codeChallenge)
	q.Set("code_challenge_method", "S256")
	return *resolved.AuthorizationURL + "?" + q.Encode(), nil
}

func (c *OIDCClient) ExchangeAndValidateIDToken(ctx context.Context, p OIDCProvider, code, redirectURI, codeVerifier, expectedNonce string) (OIDCIdentity, error) {
	resolved, err := c.ResolveEndpoints(ctx, p)
	if err != nil {
		return OIDCIdentity{}, err
	}
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", redirectURI)
	form.Set("client_id", resolved.ClientID)
	form.Set("code_verifier", codeVerifier)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, *resolved.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return OIDCIdentity{}, oidcErr(ErrOIDCBadRequest, "OIDC token exchange failed")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if resolved.ClientSecret != nil && *resolved.ClientSecret != "" {
		req.SetBasicAuth(resolved.ClientID, *resolved.ClientSecret)
	}
	resp, err := c.httpClient(15 * time.Second).Do(req)
	if err != nil {
		return OIDCIdentity{}, oidcErr(ErrOIDCBadRequest, "OIDC token exchange failed")
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	if readErr != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return OIDCIdentity{}, oidcErr(ErrOIDCBadRequest, "OIDC token exchange failed")
	}
	var tokenResp map[string]any
	if err := json.Unmarshal(body, &tokenResp); err != nil {
		return OIDCIdentity{}, oidcErr(ErrOIDCBadRequest, "OIDC token exchange failed")
	}
	idToken, _ := tokenResp["id_token"].(string)
	if idToken == "" {
		return OIDCIdentity{}, oidcErr(ErrOIDCBadRequest, "OIDC ID token is required")
	}
	return c.validateIDToken(ctx, idToken, resolved, expectedNonce)
}

type jwkEntry struct {
	Kty string `json:"kty"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

func (k jwkEntry) publicKey() (crypto.PublicKey, error) {
	switch k.Kty {
	case "RSA":
		nb, err := base64.RawURLEncoding.DecodeString(k.N)
		if err != nil || len(nb) == 0 {
			return nil, errors.New("invalid rsa n")
		}
		eb, err := base64.RawURLEncoding.DecodeString(k.E)
		if err != nil || len(eb) == 0 || len(eb) > 8 {
			return nil, errors.New("invalid rsa e")
		}
		var e int
		for _, b := range eb {
			e = (e << 8) | int(b)
		}
		if e < 3 {
			return nil, errors.New("invalid rsa exponent")
		}
		return &rsa.PublicKey{N: new(big.Int).SetBytes(nb), E: e}, nil
	case "EC":
		var curve elliptic.Curve
		switch k.Crv {
		case "P-256":
			curve = elliptic.P256()
		case "P-384":
			curve = elliptic.P384()
		case "P-521":
			curve = elliptic.P521()
		default:
			return nil, errors.New("unsupported curve")
		}
		xb, err := base64.RawURLEncoding.DecodeString(k.X)
		if err != nil || len(xb) == 0 {
			return nil, errors.New("invalid ec x")
		}
		yb, err := base64.RawURLEncoding.DecodeString(k.Y)
		if err != nil || len(yb) == 0 {
			return nil, errors.New("invalid ec y")
		}
		x := new(big.Int).SetBytes(xb)
		y := new(big.Int).SetBytes(yb)
		if !curve.IsOnCurve(x, y) {
			return nil, errors.New("point not on curve")
		}
		return &ecdsa.PublicKey{Curve: curve, X: x, Y: y}, nil
	default:
		return nil, fmt.Errorf("unsupported kty %q", k.Kty)
	}
}

func (c *OIDCClient) fetchJWKS(ctx context.Context, jwksURI string) ([]jwkEntry, error) {
	secureURI, err := RequireHTTPSURL(jwksURI, "OIDC JWKS URL")
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, secureURI, nil)
	if err != nil {
		return nil, oidcErr(ErrOIDCBadRequest, "Unable to retrieve OIDC signing keys")
	}
	resp, err := c.httpClient(10 * time.Second).Do(req)
	if err != nil {
		return nil, oidcErr(ErrOIDCBadRequest, "Unable to retrieve OIDC signing keys")
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	resp.Body.Close()
	if readErr != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, oidcErr(ErrOIDCBadRequest, "Unable to retrieve OIDC signing keys")
	}
	var doc struct {
		Keys []jwkEntry `json:"keys"`
	}
	if err := json.Unmarshal(body, &doc); err != nil || doc.Keys == nil {
		return nil, oidcErr(ErrOIDCBadRequest, "OIDC JWKS is invalid")
	}
	return doc.Keys, nil
}

func (c *OIDCClient) validateIDToken(ctx context.Context, idToken string, p OIDCProvider, expectedNonce string) (OIDCIdentity, error) {
	if p.IssuerURL == nil || *p.IssuerURL == "" || p.JWKSURI == nil || *p.JWKSURI == "" {
		return OIDCIdentity{}, oidcErr(ErrOIDCBadRequest, "OIDC issuer and JWKS endpoint are required")
	}
	keys, err := c.fetchJWKS(ctx, *p.JWKSURI)
	if err != nil {
		return OIDCIdentity{}, err
	}
	parser := jwt.NewParser(
		jwt.WithValidMethods(allowedIDTokenAlgs),
		jwt.WithIssuer(*p.IssuerURL),
		jwt.WithAudience(p.ClientID),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
	)
	var verifiedClaims jwt.MapClaims
	var lastErr error
	for _, k := range keys {
		if k.Use != "" && k.Use != "sig" {
			continue
		}
		pub, err := k.publicKey()
		if err != nil {
			continue
		}
		claims := jwt.MapClaims{}
		tok, err := parser.ParseWithClaims(idToken, claims, func(t *jwt.Token) (any, error) {
			alg, _ := t.Header["alg"].(string)
			if k.Alg != "" && k.Alg != alg {
				return nil, errors.New("alg mismatch")
			}
			if kid, ok := t.Header["kid"].(string); ok && kid != "" && k.Kid != "" && k.Kid != kid {
				return nil, errors.New("kid mismatch")
			}
			return pub, nil
		})
		if err == nil && tok != nil && tok.Valid {
			verifiedClaims = claims
			break
		}
		lastErr = err
	}
	if verifiedClaims == nil {
		_ = lastErr
		return OIDCIdentity{}, oidcErr(ErrOIDCBadRequest, "OIDC ID token validation failed")
	}
	if _, hasIat := verifiedClaims["iat"]; !hasIat {
		return OIDCIdentity{}, oidcErr(ErrOIDCBadRequest, "OIDC ID token validation failed")
	}
	nonceVal, ok := verifiedClaims["nonce"].(string)
	if !ok || subtle.ConstantTimeCompare([]byte(nonceVal), []byte(expectedNonce)) != 1 {
		return OIDCIdentity{}, oidcErr(ErrOIDCBadRequest, "OIDC ID token validation failed")
	}
	sub, ok := verifiedClaims["sub"].(string)
	if !ok || strings.TrimSpace(sub) == "" {
		return OIDCIdentity{}, oidcErr(ErrOIDCBadRequest, "OIDC subject must be non-empty")
	}
	return OIDCIdentity{Issuer: *p.IssuerURL, Subject: strings.TrimSpace(sub)}, nil
}
