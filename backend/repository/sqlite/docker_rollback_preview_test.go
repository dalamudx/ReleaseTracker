package sqlite

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend/domain/legacyjson"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/runtimeprobe"
)

func TestDockerRollbackPreviewReadsSelectedContainer(t *testing.T) {
	q, token, _ := runExecutorFixture(t)
	id := strings.Repeat("a", 64)
	image := "sha256:" + strings.Repeat("b", 64)
	snap := fields{"container_id": id, "container_name": "nginx", "image": "nginx:1", "deployment_environment_type": "docker", "create_config": fields{"image": "nginx:1", "name": "nginx", "environment": []any{"PART=private-saved"}}, "engine_identity": fields{"schema": 1, "kind": "docker", "daemon_id": "fixture-daemon"}}
	raw, err := legacyjson.SnapshotBytes(snap)
	if err != nil {
		t.Fatal(err)
	}
	execQueue(t, q, `INSERT INTO executor_snapshots(id,executor_id,snapshot_data,trigger,snapshot_format_version,snapshot_sha256,snapshot_size_bytes,created_at,updated_at) VALUES(1,1,?,'pre_update',1,?,?,'now','now')`, string(raw), fmt.Sprintf("%x", sha256.Sum256(raw)), len(raw))
	execQueue(t, q, `UPDATE executors SET target_ref=json_set(target_ref,'$.container_id',?)`, id)
	socket := filepath.Join(t.TempDir(), "s")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	var reads atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		if r.Method != "GET" {
			t.Error("unexpected mutation")
		}
		switch r.URL.Path {
		case "/info":
			fmt.Fprint(w, `{"ID":"fixture-daemon"}`)
		case "/containers/" + id + "/json":
			json.NewEncoder(w).Encode(fields{"Id": id, "Name": "/nginx", "Config": fields{"Image": "nginx:2", "Env": []string{"PART=private-current"}}, "Image": image, "HostConfig": fields{}})
		default:
			t.Error("unexpected route", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	srv.Listener.Close()
	srv.Listener = l
	srv.Start()
	defer srv.Close()
	execQueue(t, q, `UPDATE deployment_environments SET config=json_object('socket',?)`, "unix://"+socket)
	p, err := q.PreviewKubeSnapshot(t.Context(), token, 1, nil, false, runtimeprobe.ReadKubeRecovery)
	if err != nil || !p.Valid || reads.Load() != 0 || p.Diff != nil {
		t.Fatal("metadata triggered live review", err)
	}
	p, err = q.PreviewKubeSnapshot(t.Context(), token, 1, nil, true, runtimeprobe.ReadKubeRecovery)
	if err != nil || !p.Valid || p.Diff == nil || p.Diff.Fingerprint == nil || reads.Load() != 3 {
		t.Fatal("live preview unavailable", p.Validation, err, reads.Load())
	}
	public, _ := json.Marshal(p)
	if strings.Contains(string(public), "private-") || !strings.Contains(string(public), "***REDACTED***") {
		t.Fatal("unsafe review")
	}
	if _, err = q.SubmitKubeRollback(t.Context(), token, 1, 1, *p.Diff.Fingerprint, runtimeprobe.ReadKubeRecovery); err == nil || reads.Load() != 3 {
		t.Fatal("snapshot without immutable image evidence authorized recovery")
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM tasks`)
}
