package sqlite

import (
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/sshruntime"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLiveReleasedSSHTaskPreview(t *testing.T) {
	dir := os.Getenv("RT_WORKLOAD_DB")
	if os.Getenv("RT_SSH_QUEUE_PEER") == "" || dir == "" {
		t.Skip("requires live fixture and release database")
	}
	var cases []struct {
		Task, Executor int64
		Images         map[string]string
	}
	b, e := os.ReadFile(filepath.Join(dir, "ssh-queue.json"))
	if e != nil || json.Unmarshal(b, &cases) != nil || len(cases) != 2 {
		t.Fatal("missing release task")
	}
	q, e := OpenQueue(t.Context(), dir)
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	for _, c := range cases {
		v, e := q.PreviewSSHSourceTask(t.Context(), c.Executor, c.Task, sshruntime.PreviewOwnedSource)
		if e != nil {
			t.Fatal(e)
		}
		rows, ok := v.Summary["services"].([]any)
		if !ok || len(rows) != 2 {
			t.Fatal("unexpected scope")
		}
		got := map[string]string{}
		for _, s := range rows {
			m := s.(fields)
			got[str(m["service"])] = str(m["target_image"])
		}
		if !sameBindingJSON(got, c.Images) || !configDigest.MatchString(v.Evidence.Current) || v.Evidence.Current == v.Evidence.Desired {
			t.Fatal("released targets or runtime evidence mismatch")
		}
		wire, _ := json.Marshal(v)
		if strings.Contains(string(wire), "private-render-value") || strings.Contains(string(wire), "unbound") {
			t.Fatal("private configuration disclosure")
		}
		var state string
		var attempts int
		if e = q.db.QueryRow(`SELECT state,attempts FROM tasks WHERE id=?`, c.Task).Scan(&state, &attempts); e != nil || state != "queued" || attempts != 0 {

			t.Fatal("read-only preview consumed task", e)
		}
	}
}
