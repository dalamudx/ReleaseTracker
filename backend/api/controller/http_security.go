package controller

import (
	"context"
	"math"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/usecase/policy"
	"github.com/gin-gonic/gin"
)

const (
	ctxInboundPolicyKey   = "rt_inbound_policy"
	ctxEffectiveSchemeKey = "rt_effective_scheme"
	ctxEffectivePeerKey   = "rt_effective_peer"
)

type inboundPolicyLoader interface {
	LoadInboundPolicy(context.Context) (policy.InboundPolicy, error)
}

func effectiveScheme(c *gin.Context) string {
	if v, ok := c.Get(ctxEffectiveSchemeKey); ok {
		if s, ok := v.(string); ok && (s == "http" || s == "https") {
			return s
		}
	}
	if c.Request.TLS != nil {
		return "https"
	}
	return "http"
}

func effectivePeer(c *gin.Context) string {
	if v, ok := c.Get(ctxEffectivePeerKey); ok {
		if s, ok := v.(string); ok && s != "" {
			return s
		}
	}
	if host, _, err := net.SplitHostPort(c.Request.RemoteAddr); err == nil && host != "" {
		return host
	}
	if c.Request.RemoteAddr != "" {
		return c.Request.RemoteAddr
	}
	return "unknown"
}

// SecurityHeadersMiddleware adds baseline hardening headers without overriding route-specific values.
func SecurityHeadersMiddleware() gin.HandlerFunc {
	defaults := [][2]string{
		{"X-Content-Type-Options", "nosniff"},
		{"X-Frame-Options", "DENY"},
		{"Referrer-Policy", "strict-origin-when-cross-origin"},
		{"Content-Security-Policy", "frame-ancestors 'none'; base-uri 'self'; object-src 'none'"},
	}
	return func(c *gin.Context) {
		for _, kv := range defaults {
			if c.Writer.Header().Get(kv[0]) == "" {
				c.Writer.Header().Set(kv[0], kv[1])
			}
		}
		c.Next()
	}
}

// TrustedProxyMiddleware honors X-Forwarded-For / X-Forwarded-Proto only when the direct peer
// matches system.forwarded_allow_ips. Untrusted peers never influence peer IP or scheme.
func TrustedProxyMiddleware(loader inboundPolicyLoader) gin.HandlerFunc {
	return func(c *gin.Context) {
		pol := policy.BuildInboundPolicy(nil, nil)
		if loader != nil {
			if loaded, err := loader.LoadInboundPolicy(c.Request.Context()); err == nil {
				pol = loaded
			}
		}
		c.Set(ctxInboundPolicyKey, pol)

		rawPeer := c.Request.RemoteAddr
		if host, _, err := net.SplitHostPort(rawPeer); err == nil {
			rawPeer = host
		}
		peerAddr, addrErr := netip.ParseAddr(strings.Trim(rawPeer, "[]"))
		scheme := "http"
		if c.Request.TLS != nil {
			scheme = "https"
		}
		clientIP := rawPeer
		if addrErr == nil && pol.IsTrustedProxy(peerAddr) {
			if xfp := strings.ToLower(strings.TrimSpace(c.GetHeader("X-Forwarded-Proto"))); xfp == "http" || xfp == "https" {
				scheme = xfp
			}
			if xff := c.GetHeader("X-Forwarded-For"); xff != "" {
				parts := strings.Split(xff, ",")
				// Walk right-to-left skipping trusted hops, matching Uvicorn ProxyHeadersMiddleware.
				chosen := ""
				for i := len(parts) - 1; i >= 0; i-- {
					hop := strings.TrimSpace(parts[i])
					if hop == "" {
						continue
					}
					chosen = hop
					hopAddr, err := netip.ParseAddr(strings.Trim(hop, "[]"))
					if err != nil || !pol.IsTrustedProxy(hopAddr) {
						break
					}
				}
				if chosen != "" {
					clientIP = chosen
				}
			}
		}
		c.Set(ctxEffectiveSchemeKey, scheme)
		if clientIP != "" {
			c.Set(ctxEffectivePeerKey, clientIP)
		}
		c.Next()
	}
}

// PolicyCORSMiddleware enforces saved system.cors_origins consistently with browser sessions.
func PolicyCORSMiddleware() gin.HandlerFunc {
	const (
		allowMethods = "GET, POST, PUT, PATCH, DELETE, OPTIONS"
		allowHeaders = "Authorization, Content-Type, X-CSRF-Token, X-ReleaseTracker-Browser"
	)
	return func(c *gin.Context) {
		origin := c.GetHeader("Origin")
		if origin == "" {
			c.Next()
			return
		}
		var pol policy.InboundPolicy
		if v, ok := c.Get(ctxInboundPolicyKey); ok {
			pol, _ = v.(policy.InboundPolicy)
		}
		c.Writer.Header().Add("Vary", "Origin")
		allowed := pol.AllowsOrigin(origin)
		if c.Request.Method == http.MethodOptions && c.GetHeader("Access-Control-Request-Method") != "" {
			if allowed {
				c.Writer.Header().Set("Access-Control-Allow-Origin", origin)
				c.Writer.Header().Set("Access-Control-Allow-Credentials", "true")
				c.Writer.Header().Set("Access-Control-Allow-Methods", allowMethods)
				c.Writer.Header().Set("Access-Control-Allow-Headers", allowHeaders)
				c.Writer.Header().Set("Access-Control-Max-Age", "600")
				c.Status(http.StatusOK)
				c.Abort()
				return
			}
			c.String(http.StatusBadRequest, "Disallowed CORS origin")
			c.Abort()
			return
		}
		if allowed {
			c.Writer.Header().Set("Access-Control-Allow-Origin", origin)
			c.Writer.Header().Set("Access-Control-Allow-Credentials", "true")
			c.Writer.Header().Set("Access-Control-Expose-Headers", "X-Total-Count")
		}
		c.Next()
	}
}

type loginAttempt struct {
	at   time.Time
	peer string
}

type LoginRateLimiter struct {
	mu       sync.Mutex
	clock    func() time.Time
	perPeer  int
	total    int
	window   time.Duration
	attempts []loginAttempt
}

func NewLoginRateLimiter(perPeer, total int, window time.Duration, clock func() time.Time) *LoginRateLimiter {
	if perPeer <= 0 {
		perPeer = 10
	}
	if total <= 0 {
		total = 100
	}
	if window <= 0 {
		window = 60 * time.Second
	}
	if clock == nil {
		clock = time.Now
	}
	return &LoginRateLimiter{clock: clock, perPeer: perPeer, total: total, window: window}
}

func (l *LoginRateLimiter) RetryAfter(peer string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.clock()
	cutoff := now.Add(-l.window)
	keep := 0
	for keep < len(l.attempts) && !l.attempts[keep].at.After(cutoff) {
		keep++
	}
	if keep > 0 {
		l.attempts = l.attempts[keep:]
	}
	var peerFirst time.Time
	peerCount := 0
	for _, a := range l.attempts {
		if a.peer == peer {
			if peerCount == 0 {
				peerFirst = a.at
			}
			peerCount++
		}
	}
	var maxDeadline time.Time
	if len(l.attempts) >= l.total {
		maxDeadline = l.attempts[0].at.Add(l.window)
	}
	if peerCount >= l.perPeer {
		d := peerFirst.Add(l.window)
		if d.After(maxDeadline) {
			maxDeadline = d
		}
	}
	if !maxDeadline.IsZero() {
		secs := int(math.Ceil(maxDeadline.Sub(now).Seconds()))
		if secs < 1 {
			secs = 1
		}
		return secs
	}
	l.attempts = append(l.attempts, loginAttempt{at: now, peer: peer})
	return 0
}

func (l *LoginRateLimiter) RecordSuccess(peer string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := len(l.attempts) - 1; i >= 0; i-- {
		if l.attempts[i].peer == peer {
			l.attempts = append(l.attempts[:i], l.attempts[i+1:]...)
			return
		}
	}
}

func LoginRateLimitMiddleware(limiter *LoginRateLimiter) gin.HandlerFunc {
	if limiter == nil {
		limiter = NewLoginRateLimiter(10, 100, 60*time.Second, nil)
	}
	return func(c *gin.Context) {
		path := strings.TrimRight(c.Request.URL.Path, "/")
		if c.Request.Method == http.MethodPost && (path == "/api/auth/login" || path == "/api/auth/token" || path == "/api/auth/browser/login" || path == "/api/auth/setup") {
			peer := effectivePeer(c)
			if retry := limiter.RetryAfter(peer); retry > 0 {
				c.Header("Retry-After", strconv.Itoa(retry))
				c.Header("Cache-Control", "no-store")
				c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{"detail": "Too many login attempts; try again later"})
				return
			}
			c.Next()
			if c.Writer.Status() == http.StatusOK {
				limiter.RecordSuccess(peer)
			}
			return
		}
		c.Next()
	}
}

// ConfigureHTTPSecurity applies the exact outer-to-inner middleware chain used by 1.1.19.
func ConfigureHTTPSecurity(r gin.IRoutes, loader inboundPolicyLoader, limiter *LoginRateLimiter) {
	r.Use(
		SecurityHeadersMiddleware(),
		TrustedProxyMiddleware(loader),
		PolicyCORSMiddleware(),
		LoginRateLimitMiddleware(limiter),
	)
}
