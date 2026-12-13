package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

type browserSettingsStub struct {
	browserStore
	base string
}

func (s browserSettingsStub) BrowserSettings(context.Context) (string, string, error) {
	return s.base, "", nil
}

func TestBrowserCookieTransport(t *testing.T) {
	for _, tc := range []struct {
		url, scheme, base string
		secure            bool
	}{
		{"http://localhost", "http", "", false},
		{"https://example.org", "http", "", true},
		{"http://localhost", "https", "", true},
		{"http://localhost", "http", "https://example.org/app", true},
	} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, tc.url, nil)
		c.Request.Header.Set("X-ReleaseTracker-Browser", "1")
		c.Set(ctxEffectiveSchemeKey, tc.scheme)
		secure, ok := browserRequest(c, browserSettingsStub{base: tc.base})
		if !ok || secure != tc.secure {
			t.Fatalf("unexpected cookie policy for %+v", tc)
		}
		clearBrowserCookies(c, secure)
		http.SetCookie(c.Writer, browserCookie("access", "test", secure, 60))
		cookies := w.Result().Cookies()
		if len(cookies) != 7 {
			t.Fatal("expected six expired cookies and one active cookie")
		}
		for _, cookie := range cookies {
			host := strings.HasPrefix(cookie.Name, "__Host-")
			if cookie.Secure != (tc.secure || host) || cookie.MaxAge > 0 && (!cookie.HttpOnly || host != tc.secure) {
				t.Fatalf("unexpected cookie attributes for %s on %+v", cookie.Name, tc)
			}
		}
	}
}

func TestBrowserOriginRequiresExplicitValidList(t *testing.T) {
	const wanted = "https://console.example:9443"
	for _, tc := range []struct {
		list    string
		allowed bool
	}{
		{"\n https://other.example \n" + wanted + "/\n", true}, {"https://console.example", false}, {wanted + "\nhttps://*.example", false}, {wanted + "\nhttps://other.example:70000", false}, {wanted + "\nhttps://other.example/nested", false}, {wanted + "\nhttps://user@other.example", false}, {wanted + "\nhttps://other.example?", false},
	} {
		if got := browserOriginAllowed(wanted, tc.list); got != tc.allowed {
			t.Errorf("list %q: got %v", tc.list, got)
		}
	}
}
