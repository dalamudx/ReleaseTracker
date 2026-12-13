package controller

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"html"
	"io"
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

func openStaticFile(root, name string) (*os.File, os.FileInfo) {
	local, err := filepath.Localize(name)
	if err != nil || local == "." {
		return nil, nil
	}
	f, err := os.OpenInRoot(root, local)
	if err != nil {
		return nil, nil
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, nil
	}
	return f, info
}

func isAPIOrSystemPath(p string) bool {
	return p == "/metrics" ||
		p == "/api" || strings.HasPrefix(p, "/api/") ||
		p == "/auth/oidc" || strings.HasPrefix(p, "/auth/oidc/")
}

// RegisterStaticFrontend mounts production static assets and the SPA fallback.
func RegisterStaticFrontend(r *gin.Engine, staticDir string, baseURLFunc func(context.Context) string) {
	resolvedRoot, resolveErr := filepath.EvalSymlinks(staticDir)
	info, err := os.Stat(resolvedRoot)
	if strings.TrimSpace(staticDir) == "" || resolveErr != nil || err != nil || !info.IsDir() {
		r.GET("/", func(c *gin.Context) {
			c.JSON(http.StatusOK, gin.H{"message": "ReleaseTracker API", "docs": "/docs"})
		})
		return
	}

	var indexTemplate string
	index, indexInfo := openStaticFile(resolvedRoot, "index.html")
	if index != nil {
		defer index.Close()
		if raw, err := io.ReadAll(index); err == nil {
			indexTemplate = string(raw)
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
		name := strings.TrimPrefix(reqPath, "/")
		if name != "index.html" && (c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead) {
			if f, info := openStaticFile(resolvedRoot, name); f != nil {
				defer f.Close()
				if !os.SameFile(info, indexInfo) {
					http.ServeContent(c.Writer, c.Request, info.Name(), info.ModTime(), f)
					return
				}
			}
		}
		if strings.HasPrefix(reqPath, "/assets/") {
			c.Status(http.StatusNotFound)
			return
		}
		renderIndex(c)
	})
}
