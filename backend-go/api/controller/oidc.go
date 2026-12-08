package controller

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	domain "github.com/dalamudx/ReleaseTracker/backend-go/domain/identity"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/gin-gonic/gin"
)

const (
	oidcBrowserCookieName   = "__Host-releasetracker-oidc"
	oidcBrowserCookieMaxAge = 600
)

type oidcStore interface {
	SystemBaseURL(context.Context) (string, error)
	PasswordResetRequired(context.Context) (bool, error)
	GetAdminOIDCBinding(context.Context) (*identity.OIDCIdentity, error)
	UnbindAdminOIDCIdentity(context.Context) error
	VerifyAdminPasswordForReauth(context.Context, int64, string) (bool, error)
	ListOIDCProviders(context.Context, bool) ([]identity.OIDCProvider, error)
	GetOIDCProviderBySlug(context.Context, string, bool) (*identity.OIDCProvider, error)
	GetOIDCProviderByID(context.Context, int64, bool) (*identity.OIDCProvider, error)
	CreateOIDCProvider(context.Context, identity.OIDCProvider) (int64, error)
	UpdateOIDCProvider(context.Context, int64, identity.OIDCProviderPatch) error
	DeleteOIDCProvider(context.Context, int64) error
	SaveOAuthState(context.Context, identity.OAuthState) error
	CleanupExpiredOAuthStates(context.Context) error
	ConsumeOAuthState(context.Context, string, string, string) (*identity.OAuthState, error)
	CompleteOIDCCallback(context.Context, identity.OAuthState, identity.OIDCIdentity, *string, *string) (identity.LoginResult, error)
}

func setOIDCBrowserCookie(c *gin.Context, token string) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     oidcBrowserCookieName,
		Value:    token,
		MaxAge:   oidcBrowserCookieMaxAge,
		Path:     "/",
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

func clearOIDCBrowserCookie(c *gin.Context) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     oidcBrowserCookieName,
		Value:    "",
		MaxAge:   -1,
		Path:     "/",
		Secure:   true,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

func writeOIDCError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, identity.ErrOIDCNotFound):
		c.JSON(404, gin.H{"detail": err.Error()})
	case errors.Is(err, identity.ErrOIDCConflict):
		c.JSON(409, gin.H{"detail": err.Error()})
	case errors.Is(err, identity.ErrOIDCForbidden):
		c.JSON(403, gin.H{"detail": err.Error()})
	case errors.Is(err, identity.ErrOIDCBadRequest), errors.Is(err, identity.ErrReset):
		c.JSON(400, gin.H{"detail": err.Error()})
	default:
		c.JSON(500, gin.H{"detail": "OIDC authentication failed"})
	}
}

func requireAdminForOIDC(c *gin.Context, access identity.Access, unsafe bool) (*domain.User, bool) {
	token, ok := sessionToken(c, unsafe)
	if !ok {
		return nil, false
	}
	u, err := access.Read(c.Request.Context(), token, true)
	if err != nil {
		code := http.StatusUnauthorized
		switch err {
		case identity.ErrForbidden:
			code = http.StatusForbidden
		case identity.ErrUnavailable:
			code = http.StatusServiceUnavailable
		default:
			c.Header("WWW-Authenticate", "Bearer")
		}
		c.JSON(code, gin.H{"detail": err.Error()})
		return nil, false
	}
	return u, true
}

func validateOptOIDCURL(v *string, field string) (*string, error) {
	if v == nil {
		return nil, nil
	}
	norm, err := identity.RequireHTTPSURL(*v, "OIDC "+field)
	if err != nil {
		return nil, err
	}
	return &norm, nil
}

func decodeStrictJSON(c *gin.Context, dst any) bool {
	d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 32768))
	d.DisallowUnknownFields()
	err := d.Decode(dst)
	var large *http.MaxBytesError
	if errors.As(err, &large) {
		c.JSON(413, gin.H{"detail": "Request body too large"})
		return false
	}
	if err != nil || d.Decode(new(any)) != io.EOF {
		c.JSON(422, gin.H{"detail": "Invalid request body"})
		return false
	}
	return true
}

func RegisterOIDC(r gin.IRoutes, store oidcStore, access identity.Access, client *identity.OIDCClient) {
	if client == nil {
		client = &identity.OIDCClient{}
	}
	publicBase := func(ctx context.Context) (string, error) {
		raw, err := store.SystemBaseURL(ctx)
		if err != nil {
			return "", err
		}
		return identity.RequireCanonicalHTTPSBaseURL(raw)
	}

	r.GET("/api/auth/oidc/providers", func(c *gin.Context) {
		binding, err := store.GetAdminOIDCBinding(c.Request.Context())
		if err != nil {
			c.JSON(500, gin.H{"detail": err.Error()})
			return
		}
		if binding == nil {
			c.JSON(200, []identity.PublicOIDCProvider{})
			return
		}
		all, err := store.ListOIDCProviders(c.Request.Context(), true)
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		out := []identity.PublicOIDCProvider{}
		for _, p := range all {
			if p.IssuerURL != nil && *p.IssuerURL == binding.Issuer {
				out = append(out, identity.PublicOIDCProvider{
					Slug:        p.Slug,
					Name:        p.Name,
					IconURL:     p.IconURL,
					Description: p.Description,
				})
			}
		}
		c.JSON(200, out)
	})

	r.GET("/api/auth/oidc/:provider_slug/authorize", func(c *gin.Context) {
		slug := c.Param("provider_slug")
		base, err := publicBase(c.Request.Context())
		if err != nil {
			writeOIDCError(c, err)
			return
		}
		reset, err := store.PasswordResetRequired(c.Request.Context())
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		if reset {
			c.JSON(400, gin.H{"detail": identity.ErrReset.Error()})
			return
		}
		provider, err := store.GetOIDCProviderBySlug(c.Request.Context(), slug, false)
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		if provider == nil || !provider.Enabled {
			c.JSON(404, gin.H{"detail": "OIDC provider does not exist or is disabled"})
			return
		}
		binding, err := store.GetAdminOIDCBinding(c.Request.Context())
		if err != nil {
			c.JSON(500, gin.H{"detail": err.Error()})
			return
		}
		if binding == nil || provider.IssuerURL == nil || *provider.IssuerURL != binding.Issuer {
			c.JSON(403, gin.H{"detail": "OIDC provider is not bound to the administrator"})
			return
		}
		state, err := identity.RandomTokenURLSafe(32)
		if err != nil {
			c.JSON(500, gin.H{"detail": "OIDC authentication failed"})
			return
		}
		nonce, err := identity.RandomTokenURLSafe(32)
		if err != nil {
			c.JSON(500, gin.H{"detail": "OIDC authentication failed"})
			return
		}
		browserToken, err := identity.RandomTokenURLSafe(32)
		if err != nil {
			c.JSON(500, gin.H{"detail": "OIDC authentication failed"})
			return
		}
		verifier, challenge, err := identity.GeneratePKCEPair()
		if err != nil {
			c.JSON(500, gin.H{"detail": "OIDC authentication failed"})
			return
		}
		redirectURI := base + "/auth/oidc/" + slug + "/callback"
		authURL, err := client.BuildAuthorizationURL(c.Request.Context(), *provider, redirectURI, state, challenge, nonce)
		if err != nil {
			writeOIDCError(c, err)
			return
		}
		if err := store.SaveOAuthState(c.Request.Context(), identity.OAuthState{
			State:              state,
			ProviderSlug:       slug,
			CodeVerifier:       verifier,
			Nonce:              nonce,
			FlowType:           "login",
			BrowserBindingHash: identity.HashBrowserBinding(browserToken),
		}); err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		setOIDCBrowserCookie(c, browserToken)
		c.Redirect(http.StatusTemporaryRedirect, authURL)
	})

	r.GET("/auth/oidc/:provider_slug/callback", func(c *gin.Context) {
		slug := c.Param("provider_slug")
		code := c.Query("code")
		stateParam := c.Query("state")
		if code == "" || stateParam == "" {
			c.JSON(422, gin.H{"detail": "Missing code or state parameter"})
			return
		}
		base, err := publicBase(c.Request.Context())
		if err != nil {
			writeOIDCError(c, err)
			return
		}
		_ = store.CleanupExpiredOAuthStates(c.Request.Context())
		cookie, err := c.Request.Cookie(oidcBrowserCookieName)
		if err != nil || cookie.Value == "" {
			c.JSON(400, gin.H{"detail": "Missing OIDC browser binding cookie"})
			return
		}
		oauthState, err := store.ConsumeOAuthState(c.Request.Context(), stateParam, slug, identity.HashBrowserBinding(cookie.Value))
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		if oauthState == nil {
			c.JSON(400, gin.H{"detail": "Invalid or expired OAuth state"})
			return
		}
		reset, err := store.PasswordResetRequired(c.Request.Context())
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		if reset {
			c.JSON(400, gin.H{"detail": identity.ErrReset.Error()})
			return
		}
		provider, err := store.GetOIDCProviderBySlug(c.Request.Context(), slug, true)
		if err != nil {
			c.JSON(500, gin.H{"detail": "OIDC authentication failed"})
			return
		}
		if provider == nil || !provider.Enabled {
			c.JSON(400, gin.H{"detail": "Provider " + slug + " does not exist or is disabled"})
			return
		}
		redirectURI := base + "/auth/oidc/" + slug + "/callback"
		verifiedID, err := client.ExchangeAndValidateIDToken(c.Request.Context(), *provider, code, redirectURI, oauthState.CodeVerifier, oauthState.Nonce)
		if err != nil {
			writeOIDCError(c, err)
			return
		}
		agent, peer := requestLoginAudit(c)
		result, err := store.CompleteOIDCCallback(c.Request.Context(), *oauthState, verifiedID, agent, peer)
		if err != nil {
			writeOIDCError(c, err)
			return
		}
		secure := c.Request.TLS != nil || strings.HasPrefix(base, "https://")
		var buf [32]byte
		_, _ = rand.Read(buf[:])
		nonce := base64.RawURLEncoding.EncodeToString(buf[:])
		clearBrowserCookies(c)
		browserCookie(c, "access", result.Token.Access, secure, 7*86400)
		browserCookie(c, "refresh", result.Token.Refresh, secure, 7*86400)
		browserCookie(c, "csrf", nonce+"."+csrfSignature(result.Token.Refresh, nonce), secure, 7*86400)
		clearOIDCBrowserCookie(c)
		c.Redirect(http.StatusTemporaryRedirect, base+"/#oidc=success")
	})

	// Admin OIDC provider & binding routes
	r.POST("/api/oidc-providers", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		var in struct {
			Name             *string `json:"name"`
			Slug             *string `json:"slug"`
			IssuerURL        *string `json:"issuer_url"`
			DiscoveryEnabled *bool   `json:"discovery_enabled"`
			ClientID         *string `json:"client_id"`
			ClientSecret     *string `json:"client_secret"`
			AuthorizationURL *string `json:"authorization_url"`
			TokenURL         *string `json:"token_url"`
			UserInfoURL      *string `json:"userinfo_url"`
			JWKSURI          *string `json:"jwks_uri"`
			Scopes           *string `json:"scopes"`
			Enabled          *bool   `json:"enabled"`
			IconURL          *string `json:"icon_url"`
			Description      *string `json:"description"`
		}
		if !decodeStrictJSON(c, &in) || in.Name == nil || in.Slug == nil || in.ClientID == nil || in.ClientSecret == nil {
			if !c.Writer.Written() {
				c.JSON(422, gin.H{"detail": "Invalid OIDC provider request"})
			}
			return
		}
		var err error
		if in.IssuerURL, err = validateOptOIDCURL(in.IssuerURL, "issuer_url"); err != nil {
			c.JSON(422, gin.H{"detail": err.Error()})
			return
		}
		if in.AuthorizationURL, err = validateOptOIDCURL(in.AuthorizationURL, "authorization_url"); err != nil {
			c.JSON(422, gin.H{"detail": err.Error()})
			return
		}
		if in.TokenURL, err = validateOptOIDCURL(in.TokenURL, "token_url"); err != nil {
			c.JSON(422, gin.H{"detail": err.Error()})
			return
		}
		if in.UserInfoURL, err = validateOptOIDCURL(in.UserInfoURL, "userinfo_url"); err != nil {
			c.JSON(422, gin.H{"detail": err.Error()})
			return
		}
		if in.JWKSURI, err = validateOptOIDCURL(in.JWKSURI, "jwks_uri"); err != nil {
			c.JSON(422, gin.H{"detail": err.Error()})
			return
		}
		disc, en, scopes := true, true, "openid email profile"
		if in.DiscoveryEnabled != nil {
			disc = *in.DiscoveryEnabled
		}
		if in.Enabled != nil {
			en = *in.Enabled
		}
		if in.Scopes != nil {
			scopes = *in.Scopes
		}
		id, err := store.CreateOIDCProvider(c.Request.Context(), identity.OIDCProvider{
			Name:             *in.Name,
			Slug:             *in.Slug,
			IssuerURL:        in.IssuerURL,
			DiscoveryEnabled: disc,
			ClientID:         *in.ClientID,
			ClientSecret:     in.ClientSecret,
			AuthorizationURL: in.AuthorizationURL,
			TokenURL:         in.TokenURL,
			UserInfoURL:      in.UserInfoURL,
			JWKSURI:          in.JWKSURI,
			Scopes:           scopes,
			Enabled:          en,
			IconURL:          in.IconURL,
			Description:      in.Description,
		})
		if err != nil {
			writeOIDCError(c, err)
			return
		}
		c.JSON(201, gin.H{"message": "OIDC provider created", "id": id})
	})

	r.GET("/api/oidc-providers", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, false); !ok {
			return
		}
		list, err := store.ListOIDCProviders(c.Request.Context(), false)
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		c.JSON(200, list)
	})

	r.GET("/api/oidc-providers/admin-binding", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, false); !ok {
			return
		}
		binding, err := store.GetAdminOIDCBinding(c.Request.Context())
		if err != nil {
			c.JSON(500, gin.H{"detail": err.Error()})
			return
		}
		if binding == nil {
			c.JSON(200, identity.AdminBindingStatus{Bound: false})
			return
		}
		all, err := store.ListOIDCProviders(c.Request.Context(), false)
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		iss, sub := binding.Issuer, binding.Subject
		out := identity.AdminBindingStatus{Bound: true, Issuer: &iss, Subject: &sub}
		for _, p := range all {
			if p.IssuerURL != nil && *p.IssuerURL == binding.Issuer {
				pid, pslug := p.ID, p.Slug
				out.ProviderID = &pid
				out.ProviderSlug = &pslug
				break
			}
		}
		c.JSON(200, out)
	})

	r.POST("/api/oidc-providers/admin-binding/unbind", func(c *gin.Context) {
		u, ok := requireAdminForOIDC(c, access, true)
		if !ok {
			return
		}
		var in struct {
			CurrentPassword *string `json:"current_password"`
		}
		if !decodeStrictJSON(c, &in) || in.CurrentPassword == nil {
			if !c.Writer.Written() {
				c.JSON(422, gin.H{"detail": "Invalid unbind request"})
			}
			return
		}
		valid, err := store.VerifyAdminPasswordForReauth(c.Request.Context(), u.ID, *in.CurrentPassword)
		if err != nil {
			if errors.Is(err, identity.ErrReset) {
				c.JSON(401, gin.H{"detail": err.Error()})
				return
			}
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		if !valid {
			c.JSON(401, gin.H{"detail": "Current password is invalid"})
			return
		}
		if err := store.UnbindAdminOIDCIdentity(c.Request.Context()); err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		c.JSON(200, gin.H{"message": "OIDC administrator identity unbound"})
	})

	r.POST("/api/oidc-providers/:provider_id/admin-binding/authorize", func(c *gin.Context) {
		u, ok := requireAdminForOIDC(c, access, true)
		if !ok {
			return
		}
		pid, err := strconv.ParseInt(c.Param("provider_id"), 10, 64)
		if err != nil {
			c.JSON(422, gin.H{"detail": "Invalid provider_id"})
			return
		}
		var in struct {
			CurrentPassword *string `json:"current_password"`
		}
		if !decodeStrictJSON(c, &in) || in.CurrentPassword == nil {
			if !c.Writer.Written() {
				c.JSON(422, gin.H{"detail": "Invalid binding authorize request"})
			}
			return
		}
		valid, err := store.VerifyAdminPasswordForReauth(c.Request.Context(), u.ID, *in.CurrentPassword)
		if err != nil {
			if errors.Is(err, identity.ErrReset) {
				c.JSON(401, gin.H{"detail": err.Error()})
				return
			}
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		if !valid {
			c.JSON(401, gin.H{"detail": "Current password is invalid"})
			return
		}
		provider, err := store.GetOIDCProviderByID(c.Request.Context(), pid, false)
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		if provider == nil || !provider.Enabled {
			c.JSON(404, gin.H{"detail": "OIDC provider not found or disabled"})
			return
		}
		if provider.IssuerURL == nil || *provider.IssuerURL == "" {
			c.JSON(400, gin.H{"detail": "OIDC provider issuer URL is required"})
			return
		}
		existingBinding, err := store.GetAdminOIDCBinding(c.Request.Context())
		if err != nil {
			c.JSON(500, gin.H{"detail": err.Error()})
			return
		}
		if existingBinding != nil && existingBinding.Issuer != *provider.IssuerURL {
			c.JSON(409, gin.H{"detail": "Unbind the current OIDC administrator identity before binding another issuer"})
			return
		}
		base, err := publicBase(c.Request.Context())
		if err != nil {
			writeOIDCError(c, err)
			return
		}
		state, err := identity.RandomTokenURLSafe(32)
		if err != nil {
			c.JSON(500, gin.H{"detail": "OIDC authentication failed"})
			return
		}
		nonce, err := identity.RandomTokenURLSafe(32)
		if err != nil {
			c.JSON(500, gin.H{"detail": "OIDC authentication failed"})
			return
		}
		browserToken, err := identity.RandomTokenURLSafe(32)
		if err != nil {
			c.JSON(500, gin.H{"detail": "OIDC authentication failed"})
			return
		}
		verifier, challenge, err := identity.GeneratePKCEPair()
		if err != nil {
			c.JSON(500, gin.H{"detail": "OIDC authentication failed"})
			return
		}
		redirectURI := base + "/auth/oidc/" + provider.Slug + "/callback"
		authURL, err := client.BuildAuthorizationURL(c.Request.Context(), *provider, redirectURI, state, challenge, nonce)
		if err != nil {
			writeOIDCError(c, err)
			return
		}
		adminID := u.ID
		if err := store.SaveOAuthState(c.Request.Context(), identity.OAuthState{
			State:                 state,
			ProviderSlug:          provider.Slug,
			CodeVerifier:          verifier,
			Nonce:                 nonce,
			FlowType:              "bind",
			InitiatingAdminUserID: &adminID,
			BrowserBindingHash:    identity.HashBrowserBinding(browserToken),
		}); err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		setOIDCBrowserCookie(c, browserToken)
		c.JSON(200, gin.H{"authorization_url": authURL})
	})

	r.GET("/api/oidc-providers/:provider_id", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, false); !ok {
			return
		}
		pid, err := strconv.ParseInt(c.Param("provider_id"), 10, 64)
		if err != nil {
			c.JSON(422, gin.H{"detail": "Invalid provider_id"})
			return
		}
		p, err := store.GetOIDCProviderByID(c.Request.Context(), pid, false)
		if err != nil {
			c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
			return
		}
		if p == nil {
			c.JSON(404, gin.H{"detail": "OIDC provider not found"})
			return
		}
		c.JSON(200, p)
	})

	r.PUT("/api/oidc-providers/:provider_id", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		pid, err := strconv.ParseInt(c.Param("provider_id"), 10, 64)
		if err != nil {
			c.JSON(422, gin.H{"detail": "Invalid provider_id"})
			return
		}
		var in struct {
			Name             *string `json:"name"`
			IssuerURL        *string `json:"issuer_url"`
			DiscoveryEnabled *bool   `json:"discovery_enabled"`
			ClientID         *string `json:"client_id"`
			ClientSecret     *string `json:"client_secret"`
			AuthorizationURL *string `json:"authorization_url"`
			TokenURL         *string `json:"token_url"`
			UserInfoURL      *string `json:"userinfo_url"`
			JWKSURI          *string `json:"jwks_uri"`
			Scopes           *string `json:"scopes"`
			Enabled          *bool   `json:"enabled"`
			IconURL          *string `json:"icon_url"`
			Description      *string `json:"description"`
		}
		if !decodeStrictJSON(c, &in) {
			return
		}
		if in.IssuerURL, err = validateOptOIDCURL(in.IssuerURL, "issuer_url"); err != nil {
			c.JSON(422, gin.H{"detail": err.Error()})
			return
		}
		if in.AuthorizationURL, err = validateOptOIDCURL(in.AuthorizationURL, "authorization_url"); err != nil {
			c.JSON(422, gin.H{"detail": err.Error()})
			return
		}
		if in.TokenURL, err = validateOptOIDCURL(in.TokenURL, "token_url"); err != nil {
			c.JSON(422, gin.H{"detail": err.Error()})
			return
		}
		if in.UserInfoURL, err = validateOptOIDCURL(in.UserInfoURL, "userinfo_url"); err != nil {
			c.JSON(422, gin.H{"detail": err.Error()})
			return
		}
		if in.JWKSURI, err = validateOptOIDCURL(in.JWKSURI, "jwks_uri"); err != nil {
			c.JSON(422, gin.H{"detail": err.Error()})
			return
		}
		if err := store.UpdateOIDCProvider(c.Request.Context(), pid, identity.OIDCProviderPatch{
			Name:             in.Name,
			IssuerURL:        in.IssuerURL,
			DiscoveryEnabled: in.DiscoveryEnabled,
			ClientID:         in.ClientID,
			ClientSecret:     in.ClientSecret,
			AuthorizationURL: in.AuthorizationURL,
			TokenURL:         in.TokenURL,
			UserInfoURL:      in.UserInfoURL,
			JWKSURI:          in.JWKSURI,
			Scopes:           in.Scopes,
			Enabled:          in.Enabled,
			IconURL:          in.IconURL,
			Description:      in.Description,
		}); err != nil {
			writeOIDCError(c, err)
			return
		}
		c.JSON(200, gin.H{"message": "OIDC provider updated"})
	})

	r.DELETE("/api/oidc-providers/:provider_id", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, true); !ok {
			return
		}
		pid, err := strconv.ParseInt(c.Param("provider_id"), 10, 64)
		if err != nil {
			c.JSON(422, gin.H{"detail": "Invalid provider_id"})
			return
		}
		if err := store.DeleteOIDCProvider(c.Request.Context(), pid); err != nil {
			writeOIDCError(c, err)
			return
		}
		c.JSON(200, gin.H{"message": "OIDC provider deleted"})
	})
}
