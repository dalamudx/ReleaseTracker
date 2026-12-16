package sqlite

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/helmrelease"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/source"
	"github.com/dalamudx/ReleaseTracker/backend/internal/worker"
	fetch "github.com/dalamudx/ReleaseTracker/backend/usecase/fetch"
	"github.com/fernet/fernet-go"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Follow the adapter-only revision test with a real fetch, desired task, explicit administrator approval, durable write fence, and readiness handoff. No shared worker is started.
func TestHelmReleaseQueue(t *testing.T) {
	ns := os.Getenv("RT_HELM_NS")
	if ns == "" {
		t.Skip("requires dedicated Helm release")
	}
	dir := os.Getenv("RT_HELM_DIR")
	if os.Getenv("RT_RUN_HELM_ACCEPTANCE") != "1" || filepath.Dir(dir) != "/data/temp" || !regexp.MustCompile(`^rt-helm-[a-f0-9]{24}$`).MatchString(ns) {
		t.Fatal("invalid scope")
	}
	ctx := t.Context()
	q, dbDir := newTestQueue(t)
	raw, e := os.ReadFile(filepath.Join(dir, "bound.json"))
	if e != nil {
		t.Fatal(e)
	}
	secret, e := fernet.EncryptAndSign(raw, q.key)
	if e != nil {
		t.Fatal(e)
	}
	sec, _ := json.Marshal(fields{"kubeconfig": string(secret)})
	execQueue(t, q, `INSERT INTO credentials(id,name,type,token,secrets,created_at,updated_at) VALUES(9,'helm-fixture','kubernetes_runtime','',?,'2026-01-01','2026-01-01')`, string(sec))
	cfg, _ := json.Marshal(fields{"namespace": ns})
	ref, _ := json.Marshal(fields{"mode": "helm_release", "chart_name": "rt-chart", "namespace": ns, "release_name": "fixture", "workloads": []any{}})
	execQueue(t, q, `INSERT INTO deployment_environments(id,name,type,enabled,config,credential_id,created_at,updated_at) VALUES(1,'fixture','kubernetes',1,?,9,'2026-01-01','2026-01-01')`, string(cfg))
	execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,created_at,updated_at) VALUES(71,'fixture','2026-01-01','2026-01-01');INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_type,source_key,source_config,created_at,updated_at) VALUES(10,71,'helm','chart','{"repo":"https://fixture.invalid/charts","chart":"rt-chart"}','2026-01-01','2026-01-01')`)
	execQueue(t, q, `INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,tracker_source_id,channel_name,enabled,update_mode,target_ref,health_check,created_at,updated_at) VALUES(1,'fixture','kubernetes',1,'fixture',10,'stable',1,'immediate',?,'{"readiness_enabled":true}','2026-01-01','2026-01-01')`, string(ref))
	archive, e := os.ReadFile(filepath.Join(dir, "rt-chart-1.1.0.tgz"))
	if e != nil {
		t.Fatal(e)
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(archive))
	takeover := os.Getenv("RT_HELM_RECREATED") == "1"
	initialRevision := 3
	history := os.Getenv("RT_HELM_HISTORY") == "1"
	if history {
		initialRevision = 1
	}

	versionOnly := os.Getenv("RT_HELM_NO_INDEX_DIGEST") == "1"
	if versionOnly {
		initialRevision = 5
	}
	if takeover {
		initialRevision = 2
		execQueue(t, q, `UPDATE executors SET target_ref=json_set(target_ref,'$.chart_version','1.1.0','$.chart_revision',2,'$.chart_digest',?) WHERE id=1`, "sha256:"+sum)
	}
	if _, err := q.SaveSetting(ctx, "system.oci_registry_redirects_enabled", "true"); err != nil {
		t.Fatal(err)
	}
	index := `{"apiVersion":"v1","entries":{"rt-chart":[{"name":"rt-chart","version":"1.1.0","appVersion":"2.3.0","urls":["download"],"digest":"` + sum + `"}]}}`

	indexDigest := sum
	if versionOnly {
		index = strings.Replace(index, `,"digest":"`+sum+`"`, "", 1)
		indexDigest = ""
	}
	fid, e := q.EnqueueFetch(ctx, FetchRequest{Tracker: "fixture", Mode: "manual"}, time.Now())
	if e != nil {
		t.Fatal(e)
	}
	fc := take(t, q, "fetch", 1, fid)
	wire := discoveryTransport(func(req *http.Request) (*http.Response, error) {
		switch req.URL.String() {
		case "https://fixture.invalid/charts/download":
			res := previewResponse(302, "")
			res.Header.Set("Location", "rt-chart-1.1.0.tgz")
			return res, nil
		case "https://fixture.invalid/charts/rt-chart-1.1.0.tgz":
			return previewResponse(200, string(archive)), nil
		}
		if req.Method != "GET" || req.URL.String() != "https://fixture.invalid/charts/index.yaml" {
			return nil, errors.New("unexpected fixture chart request")
		}
		return previewResponse(200, index), nil
	})
	if e = worker.FetchHandler(q, fetch.Execute(q, source.ReleaseReader(wire)))(ctx, *fc); e != nil {
		t.Fatal(e)
	}
	id, e := q.DispatchDesired(ctx, time.Now())
	if e != nil || id == 0 {
		t.Fatal("dispatch", e)
	}
	cl := take(t, q, "deploy", 1, id)
	body := string(cl.Payload)
	p, e := materialJSON(&body)
	if e != nil {
		t.Fatal(e)
	}
	target := p["targets"].([]any)[0].(fields)
	if target["chart_version"] != "1.1.0" || strings.TrimPrefix(str(target["chart_digest"]), "sha256:") != indexDigest {
		t.Fatal("chart target differs from package")
	}
	m, e := q.RuntimeMaterial(ctx, 1)
	if e != nil {
		t.Fatal(e)
	}
	r, e := helmrelease.Open(m, helmrelease.Target{Namespace: ns, Name: "fixture", Chart: "rt-chart"})
	if e != nil {
		t.Fatal(e)
	}
	before, e := r.Snapshot(ctx)
	if e != nil || before.Facts.Revision != initialRevision {
		t.Fatal("previous verified rollback missing", e)
	}
	ev, e := q.ReviewHelmDeploymentTask(ctx, 1, id, helmrelease.ReadAdmission)
	if e != nil {
		t.Fatal("live Helm admission", e)
	}
	review, e := q.StageDeployment(ctx, *cl, ev)
	if e != nil || review == nil || review.State != "pending" || review.Summary["configuration_diff"] == nil {
		t.Fatal("stage live Helm admission", e)
	}
	if _, e = q.VerifyDeploymentApproval(ctx, *cl, ev); e == nil {
		t.Fatal("pending plan permitted")
	}
	token := fixtureApprover(t, q)
	if history {
		liveManualSnapshot(t, q, token)
	}
	var plan int64
	if e = q.db.QueryRow(`SELECT max(id) FROM deployment_plans WHERE task_id=?`, id).Scan(&plan); e != nil {
		t.Fatal(e)
	}
	if takeover {
		checkHelmTakeoverHTTP(t, q, token, id, "sha256:"+sum)
	}
	approveLiveTask(t, q, token, id, plan, review.Fingerprint, func(ctx context.Context, executor, task int64) (deployplan.Evidence, error) {
		return q.ReviewHelmDeploymentTask(ctx, executor, task, helmrelease.ReadAdmission)
	})
	cl = take(t, q, "deploy", 1, id)
	if n, e := q.StartAttempt(ctx, *cl); n != 1 || e != nil {
		t.Fatal(n, e)
	}
	run, e := q.PrepareDeploymentRun(ctx, *cl, ev)
	if e != nil {
		t.Fatal(e)
	}
	if history {
		receipt, sub, err := q.SubmitHelmDeployment(ctx, *cl, run, func(ctx context.Context, src discovery.Source, ver, digest string) ([]byte, error) {
			if ver != "1.1.0" || digest != "sha256:"+sum {
				t.Fatal("wrong chart request")
			}
			return source.DownloadHelmChart(ctx, src, ver, digest, wire)
		})
		if err != nil {
			t.Fatal("submit Helm", err)
		}
		if err = q.HandoffReadiness(ctx, receipt, sub); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(time.Minute); ; time.Sleep(time.Second) {
			_, err = q.ObserveReadiness(ctx, func(ctx context.Context, cfg, v fields) (fields, error) {
				return helmrelease.DeploymentReadiness(ctx, m, cfg, v)
			})
			if err != nil || time.Now().After(deadline) {
				t.Fatal("Helm readiness", err)
			}
			if ok, err := q.FinalizeReadiness(ctx); err != nil {
				t.Fatal(err)
			} else if ok {
				break
			}
		}
		eqQuery(t, q, "succeeded", `SELECT state FROM tasks WHERE id=?`, id)
		for i, trigger := range []string{"pre_update", "pre_rollback"} {
			var sid int64
			if err := q.db.QueryRow(`SELECT id FROM executor_snapshots WHERE trigger=?`, trigger).Scan(&sid); err != nil {
				t.Fatal(err)
			}
			preview, err := q.PreviewKubeSnapshot(ctx, token, 1, &sid, true, helmrelease.ReadRecovery)
			if err != nil || !preview.Valid || preview.Diff == nil || preview.Diff.Scope != "helm_configuration" || preview.Diff.Fingerprint == nil {
				t.Fatal("Helm preview", trigger, err)
			}
			task, err := q.SubmitKubeRollback(ctx, token, 1, sid, *preview.Diff.Fingerprint, helmrelease.ReadRecovery)
			if err != nil {
				t.Fatal(err)
			}
			claim := take(t, q, "recover", 1, task.ID)
			if err := q.ExecuteClaimedKubeRecovery(ctx, *claim, helmrelease.PrepareRecovery); err != nil {
				t.Fatal("Helm rollback", err)
			}
			live, err := r.Snapshot(ctx)
			if err != nil || live.Facts.Revision != 3+i || live.Facts.Version != []string{"1.0.0", "1.1.0"}[i] {
				t.Fatal("wrong restored revision", err)
			}
			eqQuery(t, q, fmt.Sprintf("%s:%d:%s", live.Facts.Version, live.Facts.Revision, live.Facts.AppVersion), `SELECT json_extract(target_ref,'$.chart_version')||':'||json_extract(target_ref,'$.chart_revision')||':'||json_extract(target_ref,'$.app_version') FROM executors WHERE id=1 AND json_extract(target_ref,'$.chart_digest') IS NULL`)
		}
		return
	}
	var receipt DeploymentWrite
	apply := r.Upgrade
	old := helmrelease.Artifact{}
	if takeover {
		apply = r.ReapplyConfirmed
		old, e = q.InstalledHelmArtifact(ctx, 1)
		if e != nil {
			t.Fatal(e)
		}
	}
	after, sent, e := apply(ctx, before, helmrelease.Artifact{Version: "1.1.0", Digest: "sha256:" + sum}, archive, old, func(ctx context.Context, fresh helmrelease.Snapshot) error {
		live, e := q.ReviewHelmDeploymentTask(ctx, 1, id, helmrelease.ReadAdmission)
		if e != nil {
			return e
		}
		ev = live
		if takeover {
			l := fresh.TakeoverLive()
			drift := l
			drift.RecordUID += "-replaced"
			if _, e := q.CheckpointHelmTakeover(ctx, *cl, run, ev, drift); e != errHelmReview {
				t.Fatal("changed UID accepted", e)
			}
			if _, e := q.CheckpointDeploymentWrite(ctx, *cl, run, ev, json.RawMessage(`{"kind":"helm_release","release":{"version":2}}`)); e != errHelmReview {
				t.Fatal("generic approval authorized reapply", e)
			}
			var err error
			receipt, err = q.CheckpointHelmTakeover(ctx, *cl, run, ev, l)
			return err
		}
		base, _ := json.Marshal(fields{"kind": "helm_release", "release": fields{"version": before.Facts.Revision}})

		if versionOnly {
			if _, err := q.CheckpointDeploymentWrite(ctx, *cl, run, ev, base); err != errWriteBlocked {
				t.Fatal("missing archive commitment reached write", err)
			}
			eqQuery(t, q, "0", `SELECT json_extract(result,'$.mutation_started') FROM tasks WHERE id=?`, id)
			base, _ = json.Marshal(fields{"kind": "helm_release", "release": fields{"version": before.Facts.Revision}, "submitted_chart_digest": "sha256:" + sum})
		}
		receipt, e = q.CheckpointDeploymentWrite(ctx, *cl, run, ev, base)
		return e
	})
	if !sent || e != nil || after.Facts.Revision != initialRevision+1 {
		t.Fatal("checkpointed upgrade", e)
	}
	targetReceipt := fields{"kind": "helm_release", "release": fields{"version": after.Facts.Revision}, "chart_version": after.Facts.Version, "chart_digest": "sha256:" + sum, "revision_uid": after.Facts.RecordUID}
	targetReceipt["app_version"] = after.Facts.AppVersion
	substitute := maps.Clone(targetReceipt)
	substitute["chart_digest"] = "sha256:" + strings.Repeat("0", 64)
	if err := q.HandoffReadiness(ctx, receipt, Submission{Target: substitute}); err != errStaleDesired {
		t.Fatal("accepted wrong archive receipt", err)
	}
	eqQuery(t, q, "0", `SELECT count(*) FROM deployment_observations WHERE task_id=?`, id)
	if e = q.HandoffReadiness(ctx, receipt, Submission{Target: targetReceipt}); e != nil {
		t.Fatal(e)
	}
	eqQuery(t, q, "waiting", `SELECT state FROM deployment_observations WHERE task_id=?`, id)
	if e = q.Close(); e != nil {
		t.Fatal(e)
	}
	q, e = OpenQueue(ctx, dbDir)
	if e != nil {
		t.Fatal(e)
	}
	defer q.Close()
	eqQuery(t, q, fmt.Sprintf("1.1.0:%d:sha256:%s", initialRevision+1, sum), `SELECT json_extract(target_ref,'$.chart_version')||':'||json_extract(target_ref,'$.chart_revision')||':'||json_extract(target_ref,'$.chart_digest') FROM executors WHERE id=1`)
	eqQuery(t, q, after.Facts.AppVersion, `SELECT json_extract(target_ref,'$.app_version') FROM executors WHERE id=1`)
	saved, e := q.InstalledHelmArtifact(ctx, 1)
	if e != nil || !after.At(after.Facts.Version, "sha256:"+sum, saved) {
		t.Fatal("restart lost accepted archive/revision proof", e)
	}
	if _, wrote, e := r.Upgrade(ctx, after, saved, nil, saved, func(context.Context, helmrelease.Snapshot) error {
		t.Fatal("restarted no-op reached write gate")
		return nil
	}); e != nil || wrote {
		t.Fatal("restarted unchanged release", e)
	}
	again, e := q.Claim(ctx, "deploy", time.Minute, 1)
	if e != nil || again != nil {
		t.Fatal("unready Helm deployment replayed", e)
	}
	if takeover {
		t.Log("same revision and version after reinstall: only a newly confirmed package wrote revision 3, no replay after reopen")
		return
	}
	if _, e = r.Rollback(ctx, after, before, func(context.Context, helmrelease.Snapshot) error { return nil }); e != nil {
		t.Fatal(e)
	}
	t.Logf("bound Helm index (version-only=%v) -> administrator approval -> verified archive -> revision %d, waiting without replay; isolated cleanup rollback to revision %d", versionOnly, initialRevision+1, initialRevision+2)
}
