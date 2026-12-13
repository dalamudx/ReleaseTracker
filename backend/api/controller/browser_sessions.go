package controller

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"github.com/gin-gonic/gin"
)

type browserStore interface {
	loginStore
	refreshStore
	Logout(context.Context, string) error
	BrowserSettings(context.Context) (baseURL, corsOrigins string, err error)
}

// Ignore the entire saved CORS list if any entry is invalid, like the released inbound policy.
func browserOriginAllowed(origin, saved string) bool {
	allowed := false
	for _, line := range strings.Split(saved, "\n") {
		s := strings.TrimSpace(line)
		if s == "" {
			continue
		}
		u, err := url.Parse(s)
		if err != nil || u.Hostname() == "" || u.User != nil || u.Scheme != "https" && u.Scheme != "http" || u.EscapedPath() != "" && u.EscapedPath() != "/" || strings.ContainsAny(s, "?#*,\\") || strings.IndexFunc(s, unicode.IsSpace) >= 0 {
			return false
		}
		if p := u.Port(); p != "" {
			if _, err := strconv.ParseUint(p, 10, 16); err != nil {
				return false
			}
		}
		allowed = allowed || origin == strings.TrimSuffix(s, "/")
	}
	return allowed
}

func browserRequest(c *gin.Context, store browserStore) (bool, bool) {
	if c.GetHeader("X-ReleaseTracker-Browser") != "1" {
		c.JSON(403, gin.H{"detail": "Browser request header required"})
		return false, false
	}
	if store == nil {
		c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
		return false, false
	}
	base, cors, err := store.BrowserSettings(c.Request.Context())
	if err != nil {
		c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
		return false, false
	}
	scheme := effectiveScheme(c)
	public := ""
	u, err := url.Parse(strings.TrimSpace(base))
	if err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && u.User == nil {
		public = u.Scheme + "://" + u.Host
	}
	origin := c.GetHeader("Origin")
	if origin != "" && origin != scheme+"://"+c.Request.Host && origin != public && !browserOriginAllowed(origin, cors) {
		c.JSON(403, gin.H{"detail": "Browser origin not allowed"})
		return false, false
	}
	return c.Request.TLS != nil || scheme == "https" || strings.HasPrefix(public, "https://"), true
}

func browserCookie(field, value string, secure bool, age int) *http.Cookie {
	name := "releasetracker-" + field
	if secure {
		name = "__Host-" + name
	}
	return &http.Cookie{Name: name, Value: value, Path: "/", HttpOnly: field != "csrf", Secure: secure, SameSite: http.SameSiteLaxMode, MaxAge: age}
}

func clearBrowserCookies(c *gin.Context, secure bool) {
	for _, hostPrefix := range []bool{true, false} {
		for _, field := range []string{"access", "refresh", "csrf"} {
			cookie := browserCookie(field, "", hostPrefix, -1)
			// On HTTPS, expire the legacy unprefixed cookies securely too.
			cookie.Secure = secure || hostPrefix
			http.SetCookie(c.Writer, cookie)
		}
	}
	c.Header("Cache-Control", "no-store")
}

func setBrowserSessionCookies(c *gin.Context, result identity.LoginResult, secure bool) {
	var buf [32]byte
	rand.Read(buf[:])
	nonce := base64.RawURLEncoding.EncodeToString(buf[:])
	clearBrowserCookies(c, secure)
	http.SetCookie(c.Writer, browserCookie("access", result.Token.Access, secure, 7*86400))
	http.SetCookie(c.Writer, browserCookie("refresh", result.Token.Refresh, secure, 7*86400))
	http.SetCookie(c.Writer, browserCookie("csrf", nonce+"."+csrfSignature(result.Token.Refresh, nonce), secure, 7*86400))
}

// Only mount on a writable instance. Browser endpoints do not accept bearer fallback.
func writeBrowserSession(c *gin.Context, result identity.LoginResult, secure bool) {
	setBrowserSessionCookies(c, result, secure)
	c.JSON(200, gin.H{"user": result.User})
}
func RegisterBrowserSessions(r gin.IRoutes, store browserStore, access identity.Access) {
	r.POST("/api/auth/browser/login", func(c *gin.Context) {
		secure, ok := browserRequest(c, store)
		if !ok {
			return
		}
		if result, ok := localLogin(c, store); ok {
			writeBrowserSession(c, result, secure)
		}
	})
	for _, action := range []string{"migrate", "refresh", "logout"} {
		r.POST("/api/auth/browser/"+action, func(c *gin.Context) {
			secure, ok := browserRequest(c, store)
			if !ok {
				return
			}
			var token string
			if action == "migrate" {
				token, ok = refreshTokenBody(c)
				if !ok {
					return
				}
			} else {
				if !validCSRF(c.Request) {
					c.JSON(403, gin.H{"detail": "CSRF validation failed"})
					return
				}
				token = sessionCookie(c.Request, "refresh")
			}
			if action == "logout" {
				if a := sessionCookie(c.Request, "access"); a != "" {
					if err := store.Logout(c.Request.Context(), a); err != nil {
						c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
						return
					}
				}
				clearBrowserCookies(c, secure)
				c.JSON(200, gin.H{"message": "Logged out successfully"})
				return
			}
			pair, ok := refreshPair(c, store, token)
			if !ok {
				return
			}
			u, err := access.Read(c.Request.Context(), pair.Access, false)
			if err != nil {
				c.JSON(503, gin.H{"detail": identity.ErrUnavailable.Error()})
				return
			}
			writeBrowserSession(c, identity.LoginResult{User: *u, Token: pair}, secure)
		})
	}
}
