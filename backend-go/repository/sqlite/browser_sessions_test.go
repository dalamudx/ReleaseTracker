package sqlite

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/gin-gonic/gin"
)

func TestReleasedBrowserSession(t *testing.T) {
	dir := os.Getenv("RT_BROWSER_DB")
	if dir == "" {
		t.Skip("requires released browser oracle")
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
	var cases []struct {
		Action, Origin, Mode, Cache string
		Code                        int
		Body                        fields
		Cookies                     [][]any
	}
	read("browser.json", &cases)
	if len(cases) != 9 {
		t.Fatal("missing browser cases")
	}
	var issued identity.TokenPair
	read("issued.json", &issued)
	r := gin.New()
	controller.RegisterBrowserSessions(r, q, identity.Access{Reader: sessionQueries{q.db}, Key: []byte(q.jwtSecret)})
	current, previous := map[string]string{}, map[string]string{}
	for i, c := range cases {
		var body []byte
		if c.Action == "migrate" {
			body, _ = json.Marshal(fields{"refresh_token": issued.Refresh})
		}
		req := httptest.NewRequest("POST", "https://fixture/api/auth/browser/"+c.Action, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", c.Origin)
		if c.Mode != "no-header" {
			req.Header.Set("X-ReleaseTracker-Browser", "1")
		}
		jar := current
		if c.Mode == "stale" {
			jar = previous
		}
		for k, v := range jar {
			req.AddCookie(&http.Cookie{Name: k, Value: v})
		}
		if c.Mode != "no-csrf" {
			req.Header.Set("X-CSRF-Token", jar["__Host-releasetracker-csrf"])
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		res := rec.Result()
		res.Body.Close()
		var got fields
		if json.Unmarshal(rec.Body.Bytes(), &got) != nil || !reflect.DeepEqual(got, c.Body) || rec.Code != c.Code || res.Header.Get("Cache-Control") != c.Cache {
			t.Fatalf("browser case %d %s: HTTP %d want %d", i, c.Action, rec.Code, c.Code)
		}
		fresh := map[string]string{}
		attrs := [][]any{}
		for _, cookie := range res.Cookies() {
			age := cookie.MaxAge
			if age < 0 {
				age = 0
			}
			if cookie.SameSite != http.SameSiteLaxMode {
				t.Fatal("cookie missing lax mode")
			}
			attrs = append(attrs, []any{cookie.Name, float64(age), cookie.Secure, cookie.HttpOnly, "lax", cookie.Path, cookie.Domain})
			if age > 0 {
				fresh[cookie.Name] = cookie.Value
			}
		}
		if !reflect.DeepEqual(attrs, c.Cookies) {
			t.Fatalf("browser cookie attributes differ at case %d", i)
		}
		if rec.Code == 200 {
			previous, current = current, fresh
		}
	}
	eqQuery(t, q, "1", `SELECT count(*) FROM sessions`)
}
