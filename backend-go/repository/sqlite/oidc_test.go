package sqlite

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"
)

type fakeOIDCIdP struct {
	server           *httptest.Server
	rsaKey           *rsa.PrivateKey
	ecKey            *ecdsa.PrivateKey
	mu               sync.Mutex
	expectedSecret   string
	expectedVerifier string
	tokenRedirect    bool
	discoveryIssuer  string
	nextSub          string
	nextNonce        string
	nextAud          string
	nextAlg          string
	nextExpOffset    time.Duration
	omitIat          bool
	lastCode         string
	lastAuthHeader   string
}

func newFakeOIDCIdP(t *testing.T, clientSecret string) *fakeOIDCIdP {
	t.Helper()
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	idp := &fakeOIDCIdP{
		rsaKey:         rsaKey,
		ecKey:          ecKey,
		expectedSecret: clientSecret,
		nextSub:        "admin-sub-001",
		nextAlg:        "RS256",
		nextExpOffset:  5 * time.Minute,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		idp.mu.Lock()
		iss := idp.discoveryIssuer
		if iss == "" {
			iss = idp.server.URL
		}
		idp.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                 iss,
			"authorization_endpoint": idp.server.URL + "/authorize",
			"token_endpoint":         idp.server.URL + "/token",
			"jwks_uri":               idp.server.URL + "/jwks",
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) {
		eBytes := big.NewInt(int64(rsaKey.PublicKey.E)).Bytes()
		xBytes := ecKey.PublicKey.X.FillBytes(make([]byte, 32))
		yBytes := ecKey.PublicKey.Y.FillBytes(make([]byte, 32))
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]any{
				{
					"kty": "RSA",
					"use": "sig",
					"alg": "RS256",
					"kid": "rsa-1",
					"n":   base64.RawURLEncoding.EncodeToString(rsaKey.PublicKey.N.Bytes()),
					"e":   base64.RawURLEncoding.EncodeToString(eBytes),
				},
				{
					"kty": "EC",
					"use": "sig",
					"alg": "ES256",
					"kid": "ec-1",
					"crv": "P-256",
					"x":   base64.RawURLEncoding.EncodeToString(xBytes),
					"y":   base64.RawURLEncoding.EncodeToString(yBytes),
				},
			},
		})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		idp.mu.Lock()
		defer idp.mu.Unlock()
		if idp.tokenRedirect {
			http.Redirect(w, r, idp.server.URL+"/other", http.StatusFound)
			return
		}
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", 400)
			return
		}
		user, pass, ok := r.BasicAuth()
		if !ok || user != "rt-client" || pass != idp.expectedSecret {
			http.Error(w, "bad client auth", 401)
			return
		}
		if idp.expectedVerifier != "" {
			sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
			if base64.RawURLEncoding.EncodeToString(sum[:]) != idp.expectedVerifier {
				http.Error(w, "pkce mismatch", 400)
				return
			}
		}
		idp.lastCode = r.PostForm.Get("code")
		idp.lastAuthHeader = r.Header.Get("Authorization")
		aud := idp.nextAud
		if aud == "" {
			aud = "rt-client"
		}
		now := time.Now()
		claims := jwt.MapClaims{
			"iss":   idp.server.URL,
			"sub":   idp.nextSub,
			"aud":   aud,
			"exp":   now.Add(idp.nextExpOffset).Unix(),
			"nonce": idp.nextNonce,
		}
		if !idp.omitIat {
			claims["iat"] = now.Unix()
		}
		var signed string
		var err error
		switch idp.nextAlg {
		case "ES256":
			tok := jwt.NewWithClaims(jwt.SigningMethodES256, claims)
			tok.Header["kid"] = "ec-1"
			signed, err = tok.SignedString(ecKey)
		case "none":
			tok := jwt.NewWithClaims(jwt.SigningMethodNone, claims)
			signed, err = tok.SignedString(jwt.UnsafeAllowNoneSignatureType)
		default:
			tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
			tok.Header["kid"] = "rsa-1"
			signed, err = tok.SignedString(rsaKey)
		}
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "idp-access", "id_token": signed})
	})
	idp.server = httptest.NewTLSServer(mux)
	t.Cleanup(idp.server.Close)
	return idp
}

func TestOIDCAdminBindLoginAndFailureBoundaries(t *testing.T) {
	q, _ := newTestQueue(t)
	ctx := t.Context()
	adminToken := fixtureApprover(t, q)
	pwHash, err := bcrypt.GenerateFromPassword([]byte("admin-pw"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	execQueue(t, q, `UPDATE users SET password_hash=? WHERE id=77`, string(pwHash))
	execQueue(t, q, `INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES('system.base_url','https://console.example:443/','2026-01-01T00:00:00')`)

	idp := newFakeOIDCIdP(t, "s3cr3t-client")
	access := identity.Access{Reader: sessionQueries{q.db}, Key: []byte(q.jwtSecret)}
	r := gin.New()
	controller.RegisterOIDC(r, q, access, &identity.OIDCClient{HTTP: idp.server.Client()})
	controller.RegisterBrowserSessions(r, q, access)
	r.GET("/api/auth/me", controller.ReadAccess(access, false), controller.Me)

	doReq := func(method, target string, body any, headers map[string]string, cookies []*http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		var rd *bytes.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			rd = bytes.NewReader(raw)
		} else {
			rd = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, "https://console.example"+target, rd)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	adminH := map[string]string{"Authorization": "Bearer " + adminToken}

	// 1. Create provider (discovery enabled against local TLS IdP)
	rec := doReq("POST", "/api/oidc-providers", fields{
		"name": "Local IdP", "slug": "local-idp", "issuer_url": idp.server.URL,
		"discovery_enabled": true, "client_id": "rt-client", "client_secret": "s3cr3t-client",
	}, adminH, nil)
	if rec.Code != 201 {
		t.Fatalf("create provider: HTTP %d body=%s", rec.Code, rec.Body.String())
	}
	var created struct {
		ID int64 `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &created)

	// Verify client_secret is Fernet-encrypted in SQLite and absent in GET response.
	var storedSecret string
	if err := q.db.QueryRowContext(ctx, `SELECT client_secret FROM oauth_providers WHERE id=?`, created.ID).Scan(&storedSecret); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(storedSecret, "gAAAAA") {
		t.Fatalf("client_secret not Fernet encrypted: %q", storedSecret)
	}
	rec = doReq("GET", "/api/oidc-providers", nil, adminH, nil)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "s3cr3t-client") {
		t.Fatalf("list leaked secret or failed: %d %s", rec.Code, rec.Body.String())
	}

	// 2. Wrong reauth password rejected
	rec = doReq("POST", "/api/oidc-providers/1/admin-binding/authorize", fields{"current_password": "wrong"}, adminH, nil)
	if rec.Code != 401 {
		t.Fatalf("expected 401 on wrong reauth password, got %d", rec.Code)
	}

	// 3. Discovery issuer mismatch fails closed
	idp.mu.Lock()
	idp.discoveryIssuer = "https://wrong.issuer.invalid"
	idp.mu.Unlock()
	rec = doReq("POST", "/api/oidc-providers/1/admin-binding/authorize", fields{"current_password": "admin-pw"}, adminH, nil)
	if rec.Code != 400 {
		t.Fatalf("expected 400 on issuer mismatch, got %d %s", rec.Code, rec.Body.String())
	}
	idp.mu.Lock()
	idp.discoveryIssuer = ""
	idp.mu.Unlock()

	// 4. Start binding flow
	startBind := func() (state, nonce, challenge string, oidcCookie *http.Cookie) {
		t.Helper()
		rec := doReq("POST", "/api/oidc-providers/1/admin-binding/authorize", fields{"current_password": "admin-pw"}, adminH, nil)
		if rec.Code != 200 {
			t.Fatalf("bind authorize: HTTP %d %s", rec.Code, rec.Body.String())
		}
		var out struct {
			URL string `json:"authorization_url"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		u, err := url.Parse(out.URL)
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		for _, c := range rec.Result().Cookies() {
			if c.Name == "__Host-releasetracker-oidc" {
				oidcCookie = c
			}
		}
		if oidcCookie == nil || !oidcCookie.Secure || !oidcCookie.HttpOnly {
			t.Fatalf("missing secure httponly oidc binding cookie")
		}
		return q.Get("state"), q.Get("nonce"), q.Get("code_challenge"), oidcCookie
	}

	state, nonce, challenge, oidcCookie := startBind()
	// Missing browser binding cookie -> 400 without consuming state
	rec = doReq("GET", "/auth/oidc/local-idp/callback?code=c1&state="+url.QueryEscape(state), nil, nil, nil)
	if rec.Code != 400 {
		t.Fatalf("expected 400 missing cookie, got %d", rec.Code)
	}
	// Wrong browser binding cookie -> 400 without consuming state
	rec = doReq("GET", "/auth/oidc/local-idp/callback?code=c1&state="+url.QueryEscape(state), nil, nil, []*http.Cookie{{Name: "__Host-releasetracker-oidc", Value: "wrong-browser"}})
	if rec.Code != 400 {
		t.Fatalf("expected 400 wrong cookie, got %d", rec.Code)
	}

	// Valid bind callback with RS256 and PKCE check
	idp.mu.Lock()
	idp.expectedVerifier = challenge
	idp.nextNonce = nonce
	idp.nextAlg = "RS256"
	idp.nextSub = "admin-sub-001"
	idp.mu.Unlock()
	rec = doReq("GET", "/auth/oidc/local-idp/callback?code=bind-code&state="+url.QueryEscape(state), nil, nil, []*http.Cookie{oidcCookie})
	if rec.Code != 307 || rec.Header().Get("Location") != "https://console.example/#oidc=success" {
		t.Fatalf("bind callback failed: HTTP %d loc=%q body=%s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	if strings.Contains(rec.Header().Get("Location"), "token") {
		t.Fatalf("token leaked in redirect URL")
	}
	// Replaying the consumed state fails closed
	rec = doReq("GET", "/auth/oidc/local-idp/callback?code=bind-code&state="+url.QueryEscape(state), nil, nil, []*http.Cookie{oidcCookie})
	if rec.Code != 400 {
		t.Fatalf("replayed state must fail with 400, got %d", rec.Code)
	}

	// 5. Reject alg=none, wrong nonce, token redirect, and unbound subject on login flow
	startLogin := func() (state, nonce, challenge string, oidcCookie *http.Cookie) {
		t.Helper()
		rec := doReq("GET", "/api/auth/oidc/local-idp/authorize", nil, nil, nil)
		if rec.Code != 307 {
			t.Fatalf("login authorize: HTTP %d %s", rec.Code, rec.Body.String())
		}
		u, err := url.Parse(rec.Header().Get("Location"))
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		for _, c := range rec.Result().Cookies() {
			if c.Name == "__Host-releasetracker-oidc" {
				oidcCookie = c
			}
		}
		return q.Get("state"), q.Get("nonce"), q.Get("code_challenge"), oidcCookie
	}

	for _, bad := range []struct {
		name string
		prep func(nonce string)
	}{
		{"alg-none", func(n string) { idp.nextAlg = "none"; idp.nextNonce = n }},
		{"wrong-nonce", func(n string) { idp.nextAlg = "ES256"; idp.nextNonce = "other-nonce" }},
		{"expired-id-token", func(n string) { idp.nextAlg = "ES256"; idp.nextNonce = n; idp.nextExpOffset = -time.Minute }},
		{"missing-iat", func(n string) { idp.nextAlg = "ES256"; idp.nextNonce = n; idp.omitIat = true }},
		{"token-redirect", func(n string) { idp.tokenRedirect = true }},
		{"wrong-subject", func(n string) { idp.nextAlg = "ES256"; idp.nextNonce = n; idp.nextSub = "intruder-sub" }},
	} {
		t.Run(bad.name, func(t *testing.T) {
			st, nn, ch, ck := startLogin()
			idp.mu.Lock()
			idp.expectedVerifier = ch
			idp.nextExpOffset = 5 * time.Minute
			idp.omitIat = false
			idp.tokenRedirect = false
			idp.nextSub = "admin-sub-001"
			bad.prep(nn)
			idp.mu.Unlock()
			res := doReq("GET", "/auth/oidc/local-idp/callback?code=c&state="+url.QueryEscape(st), nil, nil, []*http.Cookie{ck})
			if res.Code != 400 {
				t.Fatalf("%s: expected 400, got %d body=%s", bad.name, res.Code, res.Body.String())
			}
		})
	}

	// 6. Valid ES256 login flow issues working browser session cookies
	st, nn, ch, ck := startLogin()
	idp.mu.Lock()
	idp.expectedVerifier = ch
	idp.nextAlg = "ES256"
	idp.nextNonce = nn
	idp.nextExpOffset = 5 * time.Minute
	idp.omitIat = false
	idp.tokenRedirect = false
	idp.nextSub = "admin-sub-001"
	idp.mu.Unlock()
	rec = doReq("GET", "/auth/oidc/local-idp/callback?code=login-ok&state="+url.QueryEscape(st), nil, nil, []*http.Cookie{ck})
	if rec.Code != 307 || rec.Header().Get("Location") != "https://console.example/#oidc=success" {
		t.Fatalf("login callback failed: HTTP %d loc=%q body=%s", rec.Code, rec.Header().Get("Location"), rec.Body.String())
	}
	var sessCookies []*http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.MaxAge > 0 && strings.HasPrefix(c.Name, "__Host-releasetracker-") {
			sessCookies = append(sessCookies, c)
		}
	}
	if len(sessCookies) != 3 {
		t.Fatalf("expected 3 session cookies, got %d", len(sessCookies))
	}
	meRec := doReq("GET", "/api/auth/me", nil, nil, sessCookies)
	if meRec.Code != 200 || !strings.Contains(meRec.Body.String(), "fixture-admin") {
		t.Fatalf("/api/auth/me with OIDC cookies failed: %d %s", meRec.Code, meRec.Body.String())
	}

	// 7. Reset-required marker blocks OIDC authorize
	execQueue(t, q, `INSERT INTO settings(key,value,updated_at) VALUES('system.admin_password_reset_required','true','2026-01-01T00:00:00')`)
	rec = doReq("GET", "/api/auth/oidc/local-idp/authorize", nil, nil, nil)
	if rec.Code != 400 {
		t.Fatalf("expected 400 when reset required, got %d", rec.Code)
	}
}

func TestReleasedOIDC(t *testing.T) {
	dir := os.Getenv("RT_OIDC_DB")
	if dir == "" {
		t.Skip("requires released OIDC oracle")
	}
	q, err := OpenQueue(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	read := func(name string, v any) {
		t.Helper()
		b, e := os.ReadFile(filepath.Join(dir, name))
		if e != nil {
			t.Fatal(e)
		}
		if e = json.Unmarshal(b, v); e != nil {
			t.Fatal(e)
		}
	}
	var creds struct {
		AdminToken   string `json:"admin_token"`
		AdminSecret  string `json:"admin_secret"`
		ClientSecret string `json:"client_secret"`
	}
	read("oidc_creds.json", &creds)
	var cases []struct {
		Name   string `json:"name"`
		Method string `json:"method"`
		Path   string `json:"path"`
		Code   int    `json:"code"`
		Body   any    `json:"body"`
	}
	read("oidc_cases.json", &cases)

	access := identity.Access{Reader: sessionQueries{q.db}, Key: []byte(q.jwtSecret)}
	r := gin.New()
	controller.RegisterOIDC(r, q, access, nil)

	providerPayload := fields{
		"name": "Corp SSO", "slug": "corp-sso",
		"issuer_url": "https://idp.example.test/realms/main", "discovery_enabled": false,
		"client_id": "rt-client", "client_secret": creds.ClientSecret,
		"authorization_url": "https://idp.example.test/auth", "token_url": "https://idp.example.test/token",
		"jwks_uri": "https://idp.example.test/jwks", "scopes": "openid email profile",
		"enabled": true, "description": "Primary IdP",
	}

	for _, c := range cases {
		var body any
		headers := map[string]string{"Authorization": "Bearer " + creds.AdminToken}
		switch c.Name {
		case "list-unauth", "public-unbound", "authorize-unbound", "public-bound":
			headers = nil
		case "create-http-rejected":
			bad := fields{}
			for k, v := range providerPayload {
				bad[k] = v
			}
			bad["issuer_url"] = "http://idp.example.test"
			body = bad
		case "create-ok":
			body = providerPayload
		case "create-second-409":
			dup := fields{}
			for k, v := range providerPayload {
				dup[k] = v
			}
			dup["slug"] = "second"
			body = dup
		case "update-unbound-keep-secret":
			body = fields{"name": "Corp SSO v2"}
		case "binding-status-bound":
			// Mirror the oracle binding write before checking bound status
			nowStr := time.Now().Local().Format("2006-01-02T15:04:05.000000")
			execQueue(t, q, `INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES('system.admin_oidc_issuer','https://idp.example.test/realms/main',?),('system.admin_oidc_subject','admin-sub-1',?)`, nowStr, nowStr)
		case "update-bound-409":
			body = fields{"name": "Blocked"}
		case "unbind-wrong-pw":
			body = fields{"current_password": "wrong"}
		case "unbind-ok":
			body = fields{"current_password": creds.AdminSecret}
		}

		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		req := httptest.NewRequest(c.Method, "https://console.example"+c.Path, bytes.NewReader(raw))
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != c.Code {
			t.Fatalf("case %s (%s %s): HTTP %d want %d body=%s", c.Name, c.Method, c.Path, rec.Code, c.Code, rec.Body.String())
		}
		if c.Code == 422 {
			continue
		}
		var got any
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("case %s: bad json: %v", c.Name, err)
		}
		if c.Name == "list-admin" {
			for _, item := range got.([]any) {
				m := item.(map[string]any)
				delete(m, "created_at")
				delete(m, "updated_at")
			}
		} else if c.Name == "get-admin" {
			m := got.(map[string]any)
			delete(m, "created_at")
			delete(m, "updated_at")
		}
		if !reflect.DeepEqual(got, c.Body) {
			t.Fatalf("case %s: body mismatch got=%#v want=%#v", c.Name, got, c.Body)
		}
	}

	// Write a fresh Go-encrypted provider, admin binding, and OIDC session for 1.1.19 readback.
	goSecret := "go-oidc-secret-123"
	iss := "https://idp.example.test/realms/go"
	authU, tokU, jwksU := "https://idp.example.test/auth", "https://idp.example.test/token", "https://idp.example.test/jwks"
	if _, err := q.CreateOIDCProvider(t.Context(), identity.OIDCProvider{
		Name: "Go IdP", Slug: "go-idp", IssuerURL: &iss, DiscoveryEnabled: false,
		ClientID: "go-client", ClientSecret: &goSecret,
		AuthorizationURL: &authU, TokenURL: &tokU, JWKSURI: &jwksU,
		Scopes: "openid email profile", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	adminID := int64(1)
	res, err := q.CompleteOIDCCallback(t.Context(), identity.OAuthState{
		FlowType: "bind", InitiatingAdminUserID: &adminID,
	}, identity.OIDCIdentity{Issuer: iss, Subject: "go-admin-sub"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	outBytes, _ := json.Marshal(fields{
		"slug": "go-idp", "client_secret": goSecret, "issuer": iss,
		"subject": "go-admin-sub", "access_token": res.Token.Access,
	})
	if err := os.WriteFile(filepath.Join(dir, "oidc_out.json"), outBytes, 0600); err != nil {
		t.Fatal(err)
	}
}
