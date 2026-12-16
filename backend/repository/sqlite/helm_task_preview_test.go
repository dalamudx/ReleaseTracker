package sqlite

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/source"
	"github.com/dalamudx/ReleaseTracker/backend/internal/worker"
	fetch "github.com/dalamudx/ReleaseTracker/backend/usecase/fetch"
)

func seedHelmPreview(t *testing.T, manual bool, digest string) (*Queue, int64) {
	t.Helper()
	q, _ := newTestQueue(t)
	execQueue(t, q, `INSERT INTO deployment_environments(id,name,type,enabled,config,created_at,updated_at) VALUES(1,'fixture','kubernetes',1,'{"in_cluster":true}','now','now');
INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(71,'fixture','now','now');
INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_type,source_key,source_config,created_at,updated_at) VALUES(10,71,'helm','chart','{"repo":"https://fixture.invalid/charts","chart":"rt-chart"}','now','now');
INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,tracker_source_id,channel_name,enabled,update_mode,target_ref,created_at,updated_at) VALUES(1,'fixture','kubernetes',1,'fixture',10,'stable',1,'immediate','{"mode":"helm_release","namespace":"fixture","release_name":"fixture","chart_name":"rt-chart"}','now','now')`)
	ctx := t.Context()
	id, e := q.EnqueueFetch(ctx, FetchRequest{Tracker: "fixture", Mode: "manual"}, time.Now())
	if e != nil {
		t.Fatal(e)
	}
	c := take(t, q, "fetch", 1, id)
	digestField := ""
	if digest != "" {
		digestField = `,"digest":"` + digest + `"`
	}
	index := `{"apiVersion":"v1","entries":{"rt-chart":[{"name":"rt-chart","version":"1.1.0"` + digestField + `}]}}`
	wire := discoveryTransport(func(req *http.Request) (*http.Response, error) {
		if req.Method != "GET" || req.URL.String() != "https://fixture.invalid/charts/index.yaml" {
			return nil, errors.New("unexpected fixture chart request")
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(index))}, nil
	})
	if e = worker.FetchHandler(q, fetch.Execute(q, source.ReleaseReader(wire)))(ctx, *c); e != nil {
		t.Fatal(e)
	}
	if manual {
		r, err := q.RunExecutor(ctx, fixtureApprover(t, q), 1)
		id, e = r.ID, err
	} else {
		id, e = q.DispatchDesired(ctx, time.Now())
	}
	if e != nil || id == 0 {
		t.Fatal("fixture dispatch", e)
	}
	return q, id
}

func TestHelmTaskPreview(t *testing.T) {
	t.Parallel()
	for _, manual := range []bool{false, true} {
		mode := "automatic"
		if manual {
			mode = "manual"
		}
		for _, c := range []struct{ name, sql string }{
			{"unchanged", ""},
			{"disabled", `UPDATE executors SET enabled=0 WHERE id=1`},
			{"rebound", `UPDATE executors SET target_ref=json_set(target_ref,'$.release_name','other') WHERE id=1`},
			{"source_disabled", `UPDATE aggregate_tracker_sources SET enabled=0 WHERE id=10`},
			{"connection_disabled", `UPDATE deployment_environments SET enabled=0 WHERE id=1`},
			{"connection_changed", `UPDATE deployment_environments SET config='{"namespace":"other"}' WHERE id=1`},
			{"receipt_changed", `UPDATE executors SET target_ref=json_set(target_ref,'$.chart_version','1.0.0','$.chart_revision',2,'$.chart_digest','sha256:` + strings.Repeat("b", 64) + `') WHERE id=1`},
			{"payload_changed", `UPDATE tasks SET payload=json_set(payload,'$.targets[0].chart_version','2.0.0') WHERE kind='deploy'`},
			{"cancelled", `UPDATE tasks SET state='cancelled' WHERE kind='deploy'`},
			{"read_failed", ""},
		} {
			t.Run(mode+"/"+c.name, func(t *testing.T) {
				q, id := seedHelmPreview(t, manual, strings.Repeat("a", 64))
				calls := 0
				failure := errors.New("fixture read failed")
				read := func(_ context.Context, m deployenv.Material, ref fields, key []byte, selected fields, installed deployplan.HelmArtifact) (deployplan.Evidence, error) {
					calls++
					if m.Kind != "kubernetes" || ref["mode"] != "helm_release" || len(key) == 0 || selected["chart_version"] != "1.1.0" || helmDigest(selected["chart_digest"]) != "sha256:"+strings.Repeat("a", 64) || installed.RecordUID != "" {
						t.Fatal("missing bound chart input")
					}
					if c.sql != "" {
						execQueue(t, q, c.sql)
					}
					if c.name == "read_failed" {
						return deployplan.Evidence{Runtime: "partial"}, failure
					}
					return deployplan.Evidence{Runtime: "captured"}, nil
				}
				v, e := q.ReviewHelmDeploymentTask(t.Context(), 1, id, read)
				if c.name == "unchanged" {
					if e != nil || v.Runtime != "captured" {
						t.Fatal("valid preview", e)
					}
				} else if e == nil || v.Runtime != "" {
					t.Fatal("changed or failed read returned evidence", e)
				}
				if calls != 1 {
					t.Fatal("unexpected runtime reads", calls)
				}
				if c.name == "read_failed" && !errors.Is(e, failure) {
					t.Fatal("read error lost", e)
				}
				if c.sql != "" {
					_, e = q.ReviewHelmDeploymentTask(t.Context(), 1, id, read)
					// A changed legacy receipt can still be read, but never grants an installed digest by itself.
					if c.name != "receipt_changed" && (e == nil || calls != 1) {
						t.Fatal("invalid task reached runtime", e, calls)
					}
				}
				eqQuery(t, q, "0", `SELECT attempts FROM tasks WHERE id=?`, id)
				eqQuery(t, q, "0", `SELECT count(*) FROM deployment_plans`)
			})
		}
	}
}

func TestHelmTaskPreviewWithoutIndexDigest(t *testing.T) {
	if _, e := (&Queue{}).ReviewHelmDeploymentTask(t.Context(), 1, 1, nil); !errors.Is(e, deployplan.ErrEvidence) {
		t.Fatal("missing reader accepted", e)
	}
	for _, manual := range []bool{false, true} {
		q, id := seedHelmPreview(t, manual, "")
		calls := 0
		read := func(_ context.Context, _ deployenv.Material, _ fields, _ []byte, selected fields, _ deployplan.HelmArtifact) (deployplan.Evidence, error) {
			calls++
			if selected["chart_version"] != "1.1.0" || helmDigest(selected["chart_digest"]) != "" {
				t.Fatal("missing digest was invented")
			}
			return deployplan.Evidence{Runtime: "captured"}, nil
		}
		if _, e := q.ReviewHelmDeploymentTask(t.Context(), 2, id, read); e == nil || calls != 0 {
			t.Fatal("another executor reached runtime")
		}
		v, e := q.ReviewHelmDeploymentTask(t.Context(), 1, id, read)
		if e != nil || v.Runtime != "captured" || calls != 1 {
			t.Fatal("version-only preview rejected", e)
		}
		eqQuery(t, q, "queued:0", `SELECT state||':'||attempts FROM tasks WHERE id=?`, id)
	}
}
