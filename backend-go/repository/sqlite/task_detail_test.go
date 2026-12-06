package sqlite

import (
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend-go/api/route"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestReleasedTaskDetail(t *testing.T) {
	q, root, _ := mutationFixture(t, "RT_TASK_COMMANDS_DB")
	p := &Preview{db: q.db}
	r := route.New(controller.Health{}, identity.Access{Reader: sessionQueries{q.db}, Key: []byte(q.jwtSecret)}, p, p, p, p, slog.New(slog.NewTextHandler(io.Discard, nil)))
	token, err := os.ReadFile(filepath.Join(root, "access"))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(root, "task-detail.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		URL  string
		Code int
		Body fields
	}
	if err = json.Unmarshal(raw, &cases); err != nil || len(cases) != 9 {
		t.Fatal(err, len(cases))
	}
	for _, c := range cases {
		req := httptest.NewRequest("GET", c.URL, nil)
		req.Header.Set("Authorization", "Bearer "+string(token))
		res := httptest.NewRecorder()
		r.ServeHTTP(res, req)
		var got fields
		if err = json.Unmarshal(res.Body.Bytes(), &got); err != nil || res.Code != c.Code || !reflect.DeepEqual(got, c.Body) {
			t.Fatalf("%s: %d %s want %d %v: %v", c.URL, res.Code, res.Body, c.Code, c.Body, err)
		}
	}
}
