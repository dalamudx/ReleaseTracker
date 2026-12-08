package controller

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"html"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"
)

var scriptTagRe = regexp.MustCompile(`(?i)<script\b`)

func frontendBasePath(baseURL string) string {
	configured := ""
	if strings.TrimSpace(baseURL) != "" {
		if u, err := url.Parse(strings.TrimSpace(baseURL)); err == nil {
			configured = u.Path
		}
	}
	norm := strings.TrimRight(configured, "/")
	if norm == "" {
		return "/"
	}
	return norm + "/"
}

func generateCSPNonce() string {
	var b [24]byte
	_, _ = rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

func resolveStaticFile(resolvedRoot, requestPath string) string {
	trimmed := strings.TrimLeft(requestPath, "/")
	if trimmed == "" {
		return ""
	}
	candidate := filepath.Join(resolvedRoot, filepath.FromSlash(trimmed))
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return ""
	}
	rel, err := filepath.Rel(resolvedRoot, resolved)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return ""
	}
	info, err := os.Stat(resolved)
	if err != nil || info.IsDir() {
		return ""
	}
	return resolved
}

func isAPIOrSystemPath(p string) bool {
	return p == "/metrics" ||
		p == "/api" || strings.HasPrefix(p, "/api/") ||
		p == "/auth/oidc" || strings.HasPrefix(p, "/auth/oidc/")
}

// RegisterStaticFrontend mounts production static assets and SPA fallback matching main.py.
func RegisterStaticFrontend(r *gin.Engine, staticDir string, baseURLFunc func(context.Context) string) {
	if strings.TrimSpace(staticDir) == "" {
		r.GET("/", func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"message": "ReleaseTracker API", "docs": "/docs"})
		})
		return
	}
	resolvedRoot, err := filepath.EvalSymlinks(staticDir)
	if err != nil {
		r.GET("/", func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"message": "ReleaseTracker API", "docs": "/docs"})
		})
		return
	}
	info, err := os.Stat(resolvedRoot)
	if err != nil || !info.IsDir() {
		r.GET("/", func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"message": "ReleaseTracker API", "docs": "/docs"})
		})
		return
	}

	assetsDir := filepath.Join(resolvedRoot, "assets")
	if ai, err := os.Stat(assetsDir); err == nil && ai.IsDir() {
		r.Static("/assets", assetsDir)
	}

	indexPath := filepath.Join(resolvedRoot, "index.html")
	var indexTemplate string
	var resolvedIndex string
	if raw, err := os.ReadFile(indexPath); err == nil {
		indexTemplate = string(raw)
		if ri, err := filepath.EvalSymlinks(indexPath); err == nil {
			resolvedIndex = ri
		}
	}

	renderIndex := func(c *gin.Context) {
		if indexTemplate == "" {
			c.JSON(http.StatusNotFound, gin.H{"detail": "Not found"})
			return
		}
		var baseURL string
		if baseURLFunc != nil {
			baseURL = baseURLFunc(c.Request.Context())
		}
		basePath := frontendBasePath(baseURL)
		baseTag := `<base href="` + html.EscapeString(basePath) + `">`
		nonce := generateCSPNonce()
		body := strings.Replace(indexTemplate, "<!-- APP_BASE_HREF -->", baseTag, -1)
		body = scriptTagRe.ReplaceAllString(body, `<script nonce="`+nonce+`"`)
		policy := "default-src 'self'; " +
			"script-src 'self' 'nonce-" + nonce + "'; " +
			"style-src 'self' 'unsafe-inline' https://fonts.googleapis.com; " +
			"font-src 'self' data: https://fonts.gstatic.com; " +
			"img-src 'self' data: https: http:; " +
			"connect-src 'self'; frame-ancestors 'none'; base-uri 'self'; " +
			"object-src 'none'; form-action 'self'"
		c.Header("Content-Security-Policy", policy)
		c.Header("Cache-Control", "no-store")
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(body))
	}

	r.GET("/", renderIndex)
	r.NoRoute(func(c *gin.Context) {
		reqPath := c.Request.URL.Path
		if isAPIOrSystemPath(reqPath) {
			c.JSON(http.StatusNotFound, gin.H{"detail": "Not found"})
			return
		}
		if f := resolveStaticFile(resolvedRoot, reqPath); f != "" && f != resolvedIndex {
			c.File(f)
			return
		}
		renderIndex(c)
	})
}
