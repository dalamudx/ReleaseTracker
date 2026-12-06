package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/sshruntime"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/readiness"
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
			Diff                                         fields
			CurrentHash                                  string `json:"current_hash"`
			DesiredHash                                  string `json:"desired_hash"`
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
		var baseline fields
		_, e := q.PreviewSSHSourceTask(t.Context(), c.Executor, c.Task, func(ctx context.Context, m runtimeconn.Material, j *runtimeconn.Material, ref fields, owner runtimeconn.SSHProjectOwner, key []byte, b deployplan.BoundServices) (runtimeconn.SSHSourceReview, error) {
			var err error
			baseline, err = sshruntime.CaptureOwnedBaseline(ctx, m, j, ref, owner, key, b)
			return runtimeconn.SSHSourceReview{}, err
		})
		if e != nil {
			t.Fatal("private baseline", e)
		}
		groups, ok := baseline["containers"].(map[string]any)
		if !ok || len(groups) != len(c.Images) || baseline["kind"] != "ssh_compose" {
			t.Fatal("baseline lost task scope")
		}
		for service := range groups {
			if _, ok := c.Images[service]; !ok {
				t.Fatal("baseline included unbound service")
			}
		}
		privateWire, _ := json.Marshal(baseline)
		if strings.Contains(string(privateWire), "private-") {
			t.Fatal("native output leaked into baseline")
		}
		var snapshot deploymentSnapshot
		if e = q.transaction(t.Context(), func(tx *sql.Tx) error {
			var err error
			snapshot, err = readExecutorSnapshot(t.Context(), tx, c.Executor, false, true)
			return err
		}); e != nil {
			t.Fatal(e)
		}
		confRaw, _ := json.Marshal(snapshot.Executor)
		confText := string(confRaw)
		config, e := materialJSON(&confText)
		if e != nil {
			t.Fatal(e)
		}
		expected := fields{}
		skipped := []any{}
		for service, items := range groups {
			rows, _ := items.([]any)
			if len(rows) == 0 {
				t.Fatal("missing fixture native record")
			}
			row, _ := rows[0].(fields)
			expected[service] = row["image_id"]
			skipped = append(skipped, fields{"service": service, "status": "skipped"})
		}
		verification := fields{"baseline": baseline, "target": baseline, "services": skipped, "readiness_context": fields{"targets": baseline["images"], "counts": baseline["counts"], "expected": expected}}
		observed, err := q.SSHDeploymentReadiness(sshruntime.ReadOwnedNativeState)(t.Context(), config, verification)
		if err != nil {
			t.Fatal("native observer", err)
		}
		wantObserved := readiness.SSHNativeResult(baseline, verification)
		if !sameBindingJSON(observed, wantObserved) {
			t.Fatal("native observer changed baseline semantics", observed, wantObserved)
		}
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
		if !sameBindingJSON(ev.ConfigurationDiff, c.Admission.Diff) || ev.ConfigurationHash == nil || *ev.ConfigurationHash != c.Admission.CurrentHash || ev.DesiredHash == nil || *ev.DesiredHash != c.Admission.DesiredHash {
			t.Fatal("released public diff or configuration hashes differ")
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
		testSSHSubmission(t, copy, dir, *cl, ev, w.Point)
		testSSHPoint(t, copy, *cl, c.Executor, ev, w.Point)
		var state string
		var attempts int
		if e = q.db.QueryRow(`SELECT state,attempts FROM tasks WHERE id=?`, c.Task).Scan(&state, &attempts); e != nil || state != "queued" || attempts != 0 {

			t.Fatal("read-only preview consumed task", e)
		}
	}
}
