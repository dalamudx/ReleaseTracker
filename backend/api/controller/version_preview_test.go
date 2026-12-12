package controller_test

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend/api/controller"
	"github.com/gin-gonic/gin"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestReleasedVersionPreview(t *testing.T) {
	raw, err := os.ReadFile("../../../compat/candidates/version_preview.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name    string
		Payload json.RawMessage
		Result  any
		Status  int
	}
	if err = json.Unmarshal(raw, &cases); err != nil || len(cases) != 12 {
		t.Fatal(err)
	}
	r := gin.New()
	r.POST("/", controller.VersionPreview)
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest("POST", "/", bytes.NewReader(c.Payload)))
			if w.Code != c.Status {
				t.Fatalf("%d: %s", w.Code, w.Body)
			}
			if w.Code == 422 {
				field := "exclude_pattern"
				if c.Name == "limit" {
					field = "include_pattern"
				}
				if !strings.Contains(w.Body.String(), field) {
					t.Fatal(w.Body)
				}
				return
			}
			var got any
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || !reflect.DeepEqual(got, c.Result) {
				t.Fatalf("got %v want %v, %v", got, c.Result, err)
			}
		})
	}
	for _, body := range []string{`{}`, `{"channel":{"name":"bad"},"tags":[]}`, `{"channel":{"name":"stable"},"tags":[null]}`, `{"channel":{"name":"stable"},"tags":["` + strings.Repeat("é", 257) + `"]}`, `{"channel":{"name":"stable"},"tags":[]} {}`} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("POST", "/", strings.NewReader(body)))
		if w.Code != 422 {
			t.Fatal(w.Code)
		}
	}
}
func testPreviewAuth(t *testing.T, r http.Handler, tok string) {
	t.Helper()
	mac := hmac.New(sha256.New, []byte("synthetic-refresh"))
	mac.Write([]byte("nonce"))
	csrf := "nonce." + hex.EncodeToString(mac.Sum(nil))
	for _, x := range []struct {
		bearer, access, refresh, cookie, header string
		code                                    int
	}{{"", "", "", "", "", 401}, {tok, "", "", "", "", 200}, {"", tok, "synthetic-refresh", csrf, "", 403}, {"", tok, "wrong-refresh", csrf, csrf, 403}, {"", tok, "synthetic-refresh", csrf, csrf, 200}, {"invalid", tok, "synthetic-refresh", csrf, csrf, 401}} {
		req := httptest.NewRequest("POST", "/preview", strings.NewReader(`{"channel":{"name":"stable"},"tags":[]}`))
		if x.bearer != "" {
			req.Header.Set("Authorization", "Bearer "+x.bearer)
		}
		for k, v := range map[string]string{"access": x.access, "refresh": x.refresh, "csrf": x.cookie} {
			if v != "" {
				req.AddCookie(&http.Cookie{Name: "__Host-releasetracker-" + k, Value: v})
			}
		}
		req.Header.Set("X-CSRF-Token", x.header)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != x.code {
			t.Fatalf("expected %d got %d", x.code, w.Code)
		}
	}
}
