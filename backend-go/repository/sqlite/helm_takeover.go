package sqlite

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"reflect"
)

var errHelmReview = errors.New("helm_archive_installation_unverified")

func legacyCoordinates(p fields, old deployplan.HelmArtifact) bool {
	ts, _ := p["targets"].([]any)
	if old.RecordUID != "" || old.Revision <= 0 || old.Version == "" || old.Digest == "" || len(ts) != 1 {
		return false
	}
	t, _ := ts[0].(fields)
	return t["chart_version"] == old.Version && helmDigest(t["chart_digest"]) == old.Digest
}

type helmReviewInputs struct {
	Task, Plan                     int64
	PlanFingerprint, Config, Saved string
	Ref                            fields
	Material                       runtimeconn.Material
	Old                            deployplan.HelmArtifact
}

func (q *Queue) helmReviewInputs(ctx context.Context, tx *sql.Tx, task int64, state string) (v helmReviewInputs, e error) {
	var executor int64
	var payload string
	v.Task = task
	e = tx.QueryRowContext(ctx, `SELECT p.id,p.executor_id,p.fingerprint,t.payload,coalesce(json_extract(p.summary,'$.helm_archive_confirmation'),'') FROM tasks t JOIN deployment_plans p ON p.task_id=t.id WHERE t.id=? AND t.kind='deploy' AND t.state=? AND coalesce(json_extract(t.result,'$.mutation_started'),0)=0 AND p.id=(SELECT max(id) FROM deployment_plans WHERE task_id=t.id) AND p.state IN ('pending','approved') AND p.expires_at>?`, task, state, epoch(q.now())).Scan(&v.Plan, &executor, &v.PlanFingerprint, &payload, &v.Saved)
	if e != nil {
		return
	}
	p, e := materialJSON(&payload)
	if e != nil {
		return v, e
	}
	s, e := storedExecutorSnapshot(ctx, tx, executor, p["manual"] == true)
	if e != nil {
		return v, e
	}
	v.Config = s.Identity
	v.Ref, _ = s.Executor["target_ref"].(fields)
	if v.Ref["mode"] != "helm_release" || s.Identity != p["config_identity"] {
		return v, errHelmReview
	}
	v.Old, e = installedHelmArtifact(ctx, tx.QueryRowContext, executor)
	if e != nil {
		return v, e
	}
	if !legacyCoordinates(p, v.Old) {
		return v, errHelmReview
	}
	id, ok := s.Executor["runtime_connection_id"].(int64)
	if !ok {
		return v, errHelmReview
	}
	v.Material, e = q.runtimeMaterial(ctx, tx.QueryRowContext, id)
	return
}
func (v helmReviewInputs) preview(key string, l deployplan.HelmTakeoverLive) (p deployplan.HelmTakeoverPreview, e error) {
	if l.Namespace == "" || l.Release == "" || l.Chart == "" || l.Namespace != v.Ref["namespace"] || l.Release != v.Ref["release_name"] || l.Chart != v.Ref["chart_name"] || l.Status != "deployed" || l.Revision != v.Old.Revision || l.Version != v.Old.Version || l.RecordUID == "" || l.Manifest == "" || l.Values == nil {
		return p, errHelmReview
	}
	v.Saved = ""
	mac := hmac.New(sha256.New, []byte(key))
	material, e := v.Material.Fingerprint()
	if e != nil {
		return p, e
	}
	if e = json.NewEncoder(mac).Encode([]any{deployplan.HelmReapplyAction, v, l, material}); e != nil {
		return p, e
	}
	return deployplan.HelmTakeoverPreview{Task: v.Task, Plan: v.Plan, Namespace: l.Namespace, Release: l.Release, Chart: l.Chart, Version: l.Version, Digest: v.Old.Digest, Revision: l.Revision, Fingerprint: hex.EncodeToString(mac.Sum(nil)), Action: deployplan.HelmReapplyAction}, nil
}

// ReviewHelmTakeover never runs Helm upgrade. Confirmation adds consent to the latest plan, not a substitute for normal deployment approval or the lease fence.
func (q *Queue) ReviewHelmTakeover(ctx context.Context, token string, task int64, expected *string, read deployplan.HelmTakeoverRead) (out deployplan.HelmTakeoverPreview, e error) {
	if read == nil || expected != nil && !configDigest.MatchString(*expected) {
		return out, errHelmReview
	}
	load := func(tx *sql.Tx) (helmReviewInputs, string, error) {
		admin, e := (identity.Access{Reader: sessionQueries{tx}, Key: q.JWTKey()}).Read(ctx, token, true)
		if e != nil {
			return helmReviewInputs{}, "", e
		}
		v, e := q.helmReviewInputs(ctx, tx, task, "queued")
		return v, admin.Username, e
	}
	var v helmReviewInputs
	e = q.transaction(ctx, func(tx *sql.Tx) error { var e error; v, _, e = load(tx); return e })
	if e != nil {
		return out, e
	}
	live, e := read(ctx, v.Material, v.Ref)
	if e != nil {
		return out, e
	}
	e = q.transaction(ctx, func(tx *sql.Tx) error {
		w, actor, e := load(tx)
		if e != nil {
			return e
		}
		if !reflect.DeepEqual(v, w) {
			return errHelmReview
		}
		out, e = w.preview(string(q.JWTKey()), live)
		if e != nil || expected == nil {
			return e
		}
		if !hmac.Equal([]byte(*expected), []byte(out.Fingerprint)) {
			return errHelmReview
		}
		_, e = tx.ExecContext(ctx, `UPDATE deployment_plans SET summary=json_set(summary,'$.helm_archive_confirmation',?,'$.helm_archive_confirmed_by',?) WHERE id=?`, out.Fingerprint, actor, w.Plan)
		return e
	})
	if e != nil {
		return deployplan.HelmTakeoverPreview{}, e
	}
	return out, nil
}
func (q *Queue) verifyHelmTakeover(ctx context.Context, tx *sql.Tx, task, executor, plan int64, p fields, s deploymentSnapshot, baseline json.RawMessage, live *deployplan.HelmTakeoverLive) error {
	if live != nil {
		v, e := q.helmReviewInputs(ctx, tx, task, "running")
		if e != nil {
			return e
		}
		preview, e := v.preview(string(q.JWTKey()), *live)
		if e != nil || v.Plan != plan || v.Saved != preview.Fingerprint {
			return errHelmReview
		}
		return nil
	}
	if objMode(s.Executor["target_ref"]) != "helm_release" {
		return nil
	}
	var confirmed bool
	if e := tx.QueryRowContext(ctx, `SELECT json_type(summary,'$.helm_archive_confirmation') IS NOT NULL FROM deployment_plans WHERE id=?`, plan).Scan(&confirmed); e != nil {
		return e
	}
	if confirmed {
		return errHelmReview
	}
	installed, e := installedHelmArtifact(ctx, tx.QueryRowContext, executor)
	if e != nil {
		return e
	}
	if !legacyCoordinates(p, installed) {
		return nil
	}
	raw := string(baseline)
	b, e := materialJSON(&raw)
	if e != nil || b["kind"] != "helm_release" || helmReceipt(b).Revision <= 0 {
		return errWriteBlocked
	}
	if helmReceipt(b).Revision == installed.Revision {
		return errHelmReview
	}
	return nil
}
func (q *Queue) CheckpointHelmTakeover(ctx context.Context, c Claim, run int64, ev deployplan.Evidence, live deployplan.HelmTakeoverLive) (DeploymentWrite, error) {
	base, e := json.Marshal(fields{"kind": "helm_release", "release": fields{"version": live.Revision}})
	if e != nil {
		return DeploymentWrite{}, e
	}
	return q.checkpointDeploymentWrite(ctx, c, run, ev, base, &live, nil)
}
