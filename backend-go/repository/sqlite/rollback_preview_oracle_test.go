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

	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/gin-gonic/gin"
)

func checkReleasedRollbackPreviewHTTP(t *testing.T, q *Queue, dir string) {
	t.Helper()
	raw, e := os.ReadFile(filepath.Join(dir, "rollback-confirmation.json"))
	if e != nil {
		t.Fatal(e)
	}
	var v struct {
		Token   string
		Current fields
		HTTP    []struct {
			Label, Path, Fault, Auth string
			Body, Response           fields
			Status                   int
		}
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if e = d.Decode(&v); e != nil || len(v.HTTP) != 22 {
		t.Fatal("invalid preview oracle", e)
	}
	for _, c := range v.HTTP {
		t.Run(c.Label, func(t *testing.T) {
			if c.Fault == "legacy" || c.Fault == "checksum" {
				id, e := c.Body["snapshot_id"].(json.Number).Int64()
				if e != nil {
					t.Fatal(e)
				}
				var version, size int64
				var digest string
				if e = q.db.QueryRow(`SELECT snapshot_format_version,snapshot_sha256,snapshot_size_bytes FROM executor_snapshots WHERE id=?`, id).Scan(&version, &digest, &size); e != nil {
					t.Fatal(e)
				}
				defer execQueue(t, q, `UPDATE executor_snapshots SET snapshot_format_version=?,snapshot_sha256=?,snapshot_size_bytes=? WHERE id=?`, version, digest, size, id)
				if c.Fault == "legacy" {
					execQueue(t, q, `UPDATE executor_snapshots SET snapshot_format_version=NULL,snapshot_sha256=NULL,snapshot_size_bytes=NULL WHERE id=?`, id)
				} else {
					execQueue(t, q, `UPDATE executor_snapshots SET snapshot_sha256=printf('%064d',0) WHERE id=?`, id)
				}
			}
			routes := gin.New()
			calls := 0
			controller.RegisterKubeRollback(routes, q, func(_ context.Context, m runtimeconn.Material, ref, snap fields) (recovery.Comparison, error) {
				calls++
				if c.Fault == "unavailable" {
					return recovery.Comparison{}, errors.New("fixture-private-token")
				}
				return recovery.NewComparison("one", recovery.ProjectSpec(v.Current["workload"].(fields)["api_spec"].(fields)), recovery.ProjectSpec(snap["workload"].(fields)["api_spec"].(fields))), nil
			})
			var body []byte
			if c.Body != nil {
				body, _ = json.Marshal(c.Body)
			}
			req := httptest.NewRequest("POST", c.Path, bytes.NewReader(body))
			switch c.Auth {
			case "bearer":
				req.Header.Set("Authorization", "Bearer "+v.Token)
			case "cookie":
				req.Header.Set("Cookie", "releasetracker-access="+v.Token)
			}
			res := httptest.NewRecorder()
			routes.ServeHTTP(res, req)
			var got fields
			d := json.NewDecoder(res.Body)
			d.UseNumber()
			if e = d.Decode(&got); e != nil || res.Code != c.Status || !sameBindingJSON(got, c.Response) {
				t.Errorf("preview %s: status %d (want %d), got %v want %v; %v", c.Label, res.Code, c.Status, got, c.Response, e)
			}
			if c.Label == "unavailable-no-diff" && calls != 0 {
				t.Error("metadata preview contacted runtime")
			}
		})
	}
}
