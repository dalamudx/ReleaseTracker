package sqlite

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	"github.com/gin-gonic/gin"
)

func TestReleasedLogout(t *testing.T) {
	dir := os.Getenv("RT_LOGOUT_DB")
	if dir == "" {
		t.Skip("requires release logout oracle")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "logout.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Headers map[string]string
		Code    int
		Body    fields
		Pairs   [][2]string
	}
	if err = json.Unmarshal(raw, &cases); err != nil || len(cases) != 6 {
		t.Fatal("invalid logout cases", err)
	}
	q, err := OpenQueue(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	r := gin.New()
	controller.RegisterLogout(r, q)
	for i, c := range cases {
		req := httptest.NewRequest("POST", "/api/auth/logout", nil)
		for k, v := range c.Headers {
			req.Header.Set(k, v)
		}
		res := httptest.NewRecorder()
		r.ServeHTTP(res, req)
		var body fields
		if json.Unmarshal(res.Body.Bytes(), &body) != nil || res.Code != c.Code || !reflect.DeepEqual(body, c.Body) {
			t.Fatalf("response mismatch at case %d: %d", i, res.Code)
		}
		rows, err := q.db.QueryContext(t.Context(), `SELECT token_hash,refresh_token_hash FROM sessions ORDER BY token_hash`)
		if err != nil {
			t.Fatal(err)
		}
		pairs := [][2]string{}
		for rows.Next() {
			var p [2]string
			if err = rows.Scan(&p[0], &p[1]); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			pairs = append(pairs, p)
		}
		err = rows.Err()
		rows.Close()
		if err != nil || !reflect.DeepEqual(c.Pairs, pairs) {
			t.Fatalf("remaining session pairs differ at case %d", i)
		}
	}
}
