package source

import (
	"net/http"
	"net/url"
	"strings"
)

const maxSourceRedirects = 5

func sameHTTPSOrigin(a, b *url.URL) bool {
	port := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		return "443"
	}
	return a != nil && b != nil && a.Scheme == "https" && b.Scheme == "https" && b.User == nil && a.User == nil && b.Hostname() != "" && strings.EqualFold(a.Hostname(), b.Hostname()) && port(a) == port(b)
}

func sourceRedirects(enabled bool) func(*http.Request, []*http.Request) error {
	return func(next *http.Request, via []*http.Request) error {
		if !enabled || len(via) > maxSourceRedirects || next.URL.Fragment != "" {
			return http.ErrUseLastResponse
		}
		for _, prev := range via {
			if prev.URL.String() == next.URL.String() {
				return http.ErrUseLastResponse
			}
		}
		prev := via[len(via)-1]
		if sameHTTPSOrigin(prev.URL, next.URL) {
			return nil
		}
		// Public GitHub release downloads move to a signed asset URL. Never forward credentials or referrers.
		if prev.Method != http.MethodGet || prev.URL.Scheme != "https" || prev.URL.User != nil ||
			!strings.EqualFold(prev.URL.Host, "github.com") || !strings.Contains(prev.URL.Path, "/releases/download/") ||
			next.URL.Scheme != "https" || next.URL.User != nil || !strings.EqualFold(next.URL.Host, "release-assets.githubusercontent.com") ||
			prev.Header.Get("Authorization") != "" || prev.Header.Get("Private-Token") != "" {
			return http.ErrUseLastResponse
		}
		next.Header = make(http.Header)
		return nil
	}
}
