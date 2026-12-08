package sqlite

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/recovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/runtimeprobe"
)

type editedPodmanBinding struct{ editedDockerBinding }

func (o editedPodmanBinding) ReplicaCandidate() (int, string) { return 1, o.RestoredContainerID() }
func TestPodmanLiveRecoveryReview(t *testing.T) {
	q, root, _ := mutationFixture(t, "RT_PODMAN_REVIEW_DB")
	router, _ := managementSPARouter(q)
	controller.RegisterSnapshotReads(router, q)
	controller.RegisterKubeRollback(router, q, runtimeprobe.ReadKubeRecovery)
	b, err := os.ReadFile(filepath.Join(root, "review.json"))
	if err != nil {
		t.Fatal(err)
	}
	var want struct {
		ID   int64
		Diff recovery.Diff
	}
	if err = json.Unmarshal(b, &want); err != nil {
		t.Fatal(err)
	}
	auth, err := os.ReadFile(filepath.Join(root, "access"))
	if err != nil {
		t.Fatal(err)
	}
	read := runtimeprobe.ReadKubeRecovery
	p, err := q.PreviewKubeSnapshot(t.Context(), string(auth), 4, &want.ID, true, read)
	if err != nil || !p.Valid || p.Diff == nil || p.Diff.Fingerprint == nil || want.Diff.Fingerprint == nil || *p.Diff.Fingerprint != *want.Diff.Fingerprint || p.Diff.Scope != want.Diff.Scope || len(p.Diff.Lines) != len(want.Diff.Lines) {
		t.Fatal("native preview differs from released review", err)
	}
	for i, line := range p.Diff.Lines {
		released := want.Diff.Lines[i]
		if line.Path != released.Path || line.Operation != released.Operation || (line != released && !line.Redacted) {
			t.Fatal("unexpected public diff")
		}
	}
	out, _ := json.Marshal(p)
	if strings.Contains(string(out), "private-") {
		t.Fatal("exposed private environment")
	}
	execQueue(t, q, `UPDATE podman_target_lineages SET members=json_set(members,'$[0].container_id',?) WHERE executor_id=4`, strings.Repeat("f", 64))
	p, err = q.PreviewKubeSnapshot(t.Context(), string(auth), 4, &want.ID, true, read)
	if err != nil || p.Valid || p.Diff != nil {
		t.Fatal("same name authorized unrecorded member", err)
	}
	execQueue(t, q, `UPDATE podman_target_lineages SET members=json_set(members,'$[0].container_id',(SELECT json_extract(target_ref,'$.container_id') FROM executors WHERE id=4)) WHERE executor_id=4`)
	p, err = q.PreviewKubeSnapshot(t.Context(), string(auth), 4, &want.ID, true, func(ctx context.Context, m runtimeconn.Material, ref, snap fields) (recovery.Comparison, error) {
		c, e := read(ctx, m, ref, snap)
		if e == nil {
			execQueue(t, q, `UPDATE podman_target_lineages SET generation=generation+1 WHERE executor_id=4`)
		}
		return c, e
	})
	if err != recovery.ErrReview || p.Diff != nil {
		t.Fatal("generation change returned stale evidence", err)
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM tasks`)
	execQueue(t, q, `UPDATE podman_target_lineages SET generation=generation-1 WHERE executor_id=4`)
	runManagementSPA(t, root, router, "podman-review")
	eqQuery(t, q, "1", `SELECT count(*) FROM tasks WHERE kind='recover' AND state='queued' AND attempts=0`)
	var database string
	if err = q.db.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&database); err != nil {
		t.Fatal(err)
	}
	if err = q.Close(); err != nil {
		t.Fatal(err)
	}
	q, err = OpenQueue(t.Context(), filepath.Dir(database))
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	cl, err := q.Claim(t.Context(), "recover", time.Minute, 1)
	if err != nil || cl == nil {
		t.Fatal("claim", err)
	}
	for _, failure := range []string{"concurrent-member-edit", "transition-insert-fails", "receipt-changed"} {
		t.Run(failure, func(t *testing.T) {
			fork, e := OpenQueue(t.Context(), cloneFetchSnapshot(t, q, root))
			if e != nil {
				t.Fatal(e)
			}
			defer fork.Close()
			var previous string
			if e = fork.db.QueryRow(`SELECT target_ref FROM executors WHERE id=4`).Scan(&previous); e != nil {
				t.Fatal(e)
			}
			prepare := func(ctx context.Context, m runtimeconn.Material, ref, snap, member fields) (recovery.Prepared, error) {
				op, e := runtimeprobe.PreparePodmanRecovery(ctx, m, ref, snap, member)
				if e != nil {
					return nil, e
				}
				return editedPodmanBinding{editedDockerBinding{op, func() {
					if failure == "receipt-changed" {
						execQueue(t, fork, `UPDATE tasks SET result=json_set(result,'$.replica_candidate_id',?) WHERE id=?`, strings.Repeat("b", 64), cl.ID)
					} else if failure == "concurrent-member-edit" {
						execQueue(t, fork, `UPDATE podman_target_lineages SET members=json_set(members,'$[0].container_id',?) WHERE executor_id=4`, strings.Repeat("d", 64))
					} else {
						execQueue(t, fork, `CREATE TRIGGER inject_failure BEFORE INSERT ON podman_target_lineage_transitions BEGIN SELECT RAISE(ABORT,'fixture'); END`)
					}
				}}}, nil
			}
			e = fork.ExecuteClaimedPodmanRecovery(t.Context(), *cl, prepare)
			if e == nil {
				t.Fatal("unsafe settlement")
			}
			eqQuery(t, fork, previous, `SELECT target_ref FROM executors WHERE id=4`)
			eqQuery(t, fork, "0", `SELECT count(*) FROM podman_target_lineage_transitions WHERE executor_id=4 AND to_generation=3`)
			if failure != "transition-insert-fails" {
				eqQuery(t, fork, "needs_attention", `SELECT state FROM tasks WHERE id=?`, cl.ID)
			} else {
				eqQuery(t, fork, "running", `SELECT state FROM tasks WHERE id=?`, cl.ID)
			}
		})
	}
	if err = q.ExecuteClaimedPodmanRecovery(t.Context(), *cl, runtimeprobe.PreparePodmanRecovery); err != nil {
		var phase string
		q.db.QueryRow(`SELECT state||':'||coalesce(json_extract(result,'$.phase'),'none') FROM tasks WHERE id=?`, cl.ID).Scan(&phase)
		t.Fatal("restore", phase, err)
	}
	eqQuery(t, q, "succeeded:1", `SELECT state||':'||attempts FROM tasks WHERE id=?`, cl.ID)
	eqQuery(t, q, "1", `SELECT count(*) FROM podman_target_lineages p JOIN executors e ON e.id=p.executor_id JOIN podman_target_lineage_transitions t ON t.executor_id=e.id AND t.to_generation=p.generation WHERE e.id=4 AND p.generation=3 AND t.executor_run_id IS NOT NULL AND t.new_members=p.members AND json_extract(p.members,'$[0].container_id')=json_extract(e.target_ref,'$.container_id')`)
	var safety int64
	if err = q.db.QueryRow(`SELECT json_extract(result,'$.pre_rollback_snapshot_id') FROM tasks WHERE id=?`, cl.ID).Scan(&safety); err != nil {
		t.Fatal(err)
	}
	p, err = q.PreviewKubeSnapshot(t.Context(), string(auth), 4, &safety, true, read)
	if err != nil || !p.Valid || p.Diff == nil || p.Diff.Fingerprint == nil {
		t.Fatal("pre-rollback snapshot not reviewable", err)
	}
	var id string
	if err = q.db.QueryRow(`SELECT json_extract(target_ref,'$.container_id') FROM executors WHERE id=4`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "restored-id"), []byte(id), 0600); err != nil {
		t.Fatal(err)
	}
}
