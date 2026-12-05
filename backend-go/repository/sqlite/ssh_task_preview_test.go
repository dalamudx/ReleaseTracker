package sqlite

import (
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/sshruntime"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLiveReleasedSSHTaskPreview(t *testing.T) {
	dir := os.Getenv("RT_WORKLOAD_DB")
	if os.Getenv("RT_SSH_QUEUE_PEER") == "" || dir == "" {
		t.Skip("requires live fixture and release database")
	}
	var cases []struct {
		Task, Executor int64
		Images         map[string]string
		Admission      struct {
			Plan                                         int64
			Runtime, Target, Identity, Hash, Fingerprint string
			Proofs                                       []fields
			Point                                        fields
		}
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
		ev, e := q.ReviewSSHDeploymentTask(t.Context(), c.Executor, c.Task, sshruntime.ReadOwnedAdmission)
		if e != nil {
			t.Fatal("admission", e)
		}
		var raw string
		if e = q.db.QueryRow(`SELECT payload FROM tasks WHERE id=?`, c.Task).Scan(&raw); e != nil {
			t.Fatal(e)
		}
		payload, e := materialJSON(&raw)
		if e != nil {
			t.Fatal(e)
		}
		r, e := deployplan.ReviewTask(c.Task, payload, ev)
		w := c.Admission
		if e != nil || r.Fingerprint != w.Fingerprint || r.IdentityKey != w.Identity || r.EvidenceHash != w.Hash || ev.Runtime != w.Runtime || ev.Target != w.Target || !sameBindingJSON(ev.VersionEvidence, w.Proofs) {
			t.Fatalf("released admission differences: runtime=%t target=%t identity=%t config=%t proofs=%t fingerprint=%t", ev.Runtime == w.Runtime, ev.Target == w.Target, r.IdentityKey == w.Identity, r.EvidenceHash == w.Hash, sameBindingJSON(ev.VersionEvidence, w.Proofs), r.Fingerprint == w.Fingerprint)
		}
		copy, e := OpenQueue(t.Context(), cloneFetchSnapshot(t, q, dir))
		if e != nil {
			t.Fatal(e)
		}
		defer copy.Close()
		execQueue(t, copy, `UPDATE tasks SET due_at=-1 WHERE id=?`, c.Task)
		// The seed advances its clock while retrying fetches. Claim and observe on that same timeline.
		var due float64
		if e = copy.db.QueryRow(`SELECT due_at FROM deployment_observations WHERE state='waiting'`).Scan(&due); e != nil {
			t.Fatal(e)
		}
		at := time.Now()
		if epoch(at) < due {
			at = time.Unix(int64(due)+1, 0)
		}
		copy.now = func() time.Time { return at }
		cl := take(t, copy, "deploy", 1, c.Task)
		id, e := copy.VerifyDeploymentApproval(t.Context(), *cl, ev)
		if e != nil || id != w.Plan || len(ev.VersionEvidence) == 0 {
			t.Fatal("release-approved plan not usable under current lease", id, e)
		}
		oldIDs := ev.VersionEvidence[0]["image_ids"]
		ev.VersionEvidence[0]["image_ids"] = []any{"changed-fixture-image"}
		if _, e = copy.VerifyDeploymentApproval(t.Context(), *cl, ev); e == nil {
			t.Fatal("changed running artifact accepted under old approval")
		}
		eqQuery(t, copy, "0", `SELECT attempts FROM tasks WHERE id=?`, c.Task)
		ev.VersionEvidence[0]["image_ids"] = oldIDs
		testSSHPoint(t, copy, *cl, c.Executor, ev, w.Point)
		var state string
		var attempts int
		if e = q.db.QueryRow(`SELECT state,attempts FROM tasks WHERE id=?`, c.Task).Scan(&state, &attempts); e != nil || state != "queued" || attempts != 0 {

			t.Fatal("read-only preview consumed task", e)
		}
	}
}
