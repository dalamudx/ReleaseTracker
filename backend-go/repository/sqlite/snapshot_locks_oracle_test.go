package sqlite

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	"github.com/gin-gonic/gin"
)

func TestReleasedSnapshotLocks(t *testing.T) {
	root := os.Getenv("RT_SNAPSHOT_LOCK_DB")
	if root == "" {
		t.Skip("requires snapshot-locks oracle")
	}
	q, e := OpenQueue(t.Context(), root)
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	// The oracle corrupts this ciphertext only after creating its valid startup copy.
	execQueue(t, q, `UPDATE executor_snapshots SET snapshot_data='{"kind":"executor_encrypted_v1","secret":"private-bad-ciphertext"}' WHERE id=35`)
	var cases []struct {
		URL, Mode, Method string
		Code              int
		Body              fields
		Input             json.RawMessage
		Locks             [][]int64
	}
	raw, e := os.ReadFile(filepath.Join(root, "snapshot-locks.json"))
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if e != nil || decoder.Decode(&cases) != nil || len(cases) != 54 {
		t.Fatal("invalid lock oracle", e)
	}
	token, e := os.ReadFile(filepath.Join(root, "access"))
	if e != nil {
		t.Fatal(e)
	}
	r := gin.New()
	controller.RegisterExecutorRuns(r, q)
	controller.RegisterSnapshotLocks(r, q)
	controller.RegisterSnapshotReads(r, q)
	controller.RegisterKubeRollback(r, q, nil)
	for _, c := range cases {
		if c.Mode == "revoked" {
			execQueue(t, q, `DELETE FROM sessions`)
		}
		req := httptest.NewRequest(c.Method, c.URL, bytes.NewReader(c.Input))
		switch c.Mode {
		case "anonymous":
		case "no-csrf", "cookie":
			req.Header.Set("Cookie", "releasetracker-access="+string(token))
		default:
			req.Header.Set("Authorization", "Bearer "+string(token))
		}
		res := httptest.NewRecorder()
		r.ServeHTTP(res, req)
		var got fields
		decoder := json.NewDecoder(bytes.NewReader(res.Body.Bytes()))
		decoder.UseNumber()
		if e = decoder.Decode(&got); e != nil || res.Code != c.Code || !reflect.DeepEqual(got, c.Body) {
			t.Fatal(c.URL, res.Code, res.Body.String(), c.Body)
		}
		for _, row := range c.Locks {
			eqQuery(t, q, strconv.FormatInt(row[1], 10), `SELECT locked FROM executor_snapshots WHERE id=?`, row[0])
		}
		eqQuery(t, q, "0", `SELECT count(*) FROM tasks`)
	}
}
