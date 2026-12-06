package sqlite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/gin-gonic/gin"
)

func TestReleasedDeploymentPlanHTTP(t *testing.T) {
	root := os.Getenv("RT_PLAN_HTTP_DB")
	if root == "" {
		t.Skip("requires released plan HTTP oracle")
	}
	raw, e := os.ReadFile(filepath.Join(root, "cases.json"))
	if e != nil {
		t.Fatal(e)
	}
	var labels []string
	if e = json.Unmarshal(raw, &labels); e != nil || len(labels) != 41 {
		t.Fatal(e, len(labels))
	}
	token, e := os.ReadFile(filepath.Join(root, "access"))
	if e != nil {
		t.Fatal(e)
	}
	for _, label := range labels {
		t.Run(label, func(t *testing.T) {
			dir := filepath.Join(root, label)
			raw, e := os.ReadFile(filepath.Join(dir, "check.json"))
			if e != nil {
				t.Fatal(e)
			}
			var v struct {
				URL          string
				Method, Mode string
				RequestBody  json.RawMessage `json:"request_body"`
				Code, Reads  int
				Body         json.RawMessage
				Evidence     deployplan.Evidence
				Snapshot     map[string]struct {
					Query string
					Rows  []fields
				}
			}
			if e = json.Unmarshal(raw, &v); e != nil {
				t.Fatal(e)
			}
			q, e := OpenQueue(t.Context(), dir)
			if e != nil {
				t.Fatal(e)
			}
			defer q.Close()
			q.now = func() time.Time { return time.Unix(103, 0) }
			calls := 0
			r := gin.New()
			read := func(_ context.Context, executor, task int64) (deployplan.Evidence, error) {
				calls++
				if executor != 1 || task != 100 {
					t.Fatal(executor, task)
				}
				if v.Mode == "unavailable" {
					return deployplan.Evidence{}, errors.New("private-runtime-token")
				}
				return v.Evidence, nil
			}
			controller.RegisterDeploymentPlans(r, q, read)
			controller.RegisterDeploymentApproval(r, q, read)
			req := httptest.NewRequest(v.Method, v.URL, bytes.NewReader(v.RequestBody))
			req.Header.Set("Content-Type", "application/json")
			if v.Mode == "cookie" || v.Mode == "no-csrf" {
				req.Header.Set("Cookie", "releasetracker-access="+string(token))
			} else if v.Mode != "unauthenticated" {
				req.Header.Set("Authorization", "Bearer "+string(token))
			}
			res := httptest.NewRecorder()
			r.ServeHTTP(res, req)
			if res.Code != v.Code || calls != v.Reads {
				t.Fatalf("got %d %s reads=%d want %d %s reads=%d", res.Code, res.Body.String(), calls, v.Code, v.Body, v.Reads)
			}
			assertStageJSON(t, "http", json.RawMessage(res.Body.Bytes()), v.Body)
			for table, s := range v.Snapshot {
				assertStageJSON(t, table, stageSnapshot(t, q, s.Query), s.Rows)
			}
		})
	}
}
