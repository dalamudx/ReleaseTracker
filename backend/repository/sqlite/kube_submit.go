package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/domain/deployplan"
	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/helmrelease"
	rt "github.com/dalamudx/ReleaseTracker/backend/internal/adapter/runtimeprobe"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/source"
)

// Persist the private recovery point in the same transaction as the write fence, never in readiness_baseline.
func (q *Queue) checkpointKubeWrite(ctx context.Context, c Claim, run int64, ev deployplan.Evidence, baseline json.RawMessage, takeover *deployplan.HelmTakeoverLive, snapshot fields) (DeploymentWrite, error) {
	return q.checkpointRuntimeWrite(ctx, c, run, ev, baseline, takeover, nil, nil, func(tx *sql.Tx, id int64) error {
		sid, err := q.insertEncryptedSnapshot(ctx, tx, id, run, "pre_update", q.now().Local().Format("2006-01-02T15:04:05.999999"), snapshotImage(snapshot), snapshot)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE tasks SET result=json_set(result,'$.snapshot_id',?) WHERE id=?`, sid, c.ID)
		return err
	})
}

// SubmitKubeDeployment performs a reviewed Kubernetes Workload strategic-merge patch
// with an atomic pre-write checkpoint and returns the submission receipt for readiness observation.
func (q *Queue) SubmitKubeDeployment(ctx context.Context, c Claim, run int64, verify func(context.Context, int64, string, string, string) string) (receipt DeploymentWrite, sub Submission, err error) {
	if c.Kind != "deploy" || run <= 0 {
		return receipt, sub, errWriteBlocked
	}
	var executor int64
	var before serviceTaskInputs
	var owner map[string]string
	err = q.transaction(ctx, func(tx *sql.Tx) error {
		if e := tx.QueryRowContext(ctx, `SELECT json_extract(payload,'$.executor_id') FROM tasks WHERE `+owned+` AND kind='deploy' AND json_type(result,'$.mutation_started')='false' AND json_extract(result,'$.run_id')=?`, c.ID, c.Owner, epoch(q.now()), run).Scan(&executor); e != nil {
			return errWriteBlocked
		}
		var e error
		before, e = q.serviceTaskInputs(ctx, tx, executor, c.ID, "kubernetes", "kubernetes_workload")
		if e != nil {
			return e
		}
		owner, e = stackOwner(ctx, tx, c.ID)
		return e
	})
	if err != nil {
		return receipt, sub, err
	}
	refMap, _ := before.Executor.Executor["target_ref"].(fields)
	ref := rt.WorkloadRef{Namespace: str(refMap["namespace"]), Kind: str(refMap["kind"]), Name: str(refMap["name"]), AllowNeverPullOverride: refMap["allow_never_pull_override"] == true}
	k, err := rt.NewKubernetes(before.Material)
	if err != nil {
		return receipt, sub, err
	}
	defer k.Close()
	live, err := k.Workload(ctx, ref)
	if err != nil {
		return receipt, sub, err
	}
	snapshot, err := k.WorkloadAdmissionSnapshot(ctx, ref)
	if err != nil {
		return receipt, sub, err
	}
	workload, _ := snapshot["workload"].(fields)
	meta, _ := workload["metadata"].(fields)
	if meta["uid"] != live.UID || meta["resourceVersion"] != live.ResourceVersion {
		return receipt, sub, errPlanChanged
	}
	fresh, err := rt.WorkloadSnapshotEvidence(ctx, before.Material, refMap, snapshot, q.JWTKey(), before.Bindings, verify)
	if err != nil {
		return receipt, sub, err
	}
	currentByName := map[string]rt.ContainerImage{}
	currentImages := map[string]string{}
	for _, ctr := range live.Containers {
		currentByName[ctr.Name] = ctr
		currentImages[ctr.Name] = ctr.Image
	}
	resolvedTargets, err := before.Bindings.Resolve(currentImages)
	if err != nil {
		return receipt, sub, err
	}
	targets := map[string]rt.WorkloadImage{}
	beforeImages := map[string]string{}
	changedImages := map[string]string{}
	diagServices := []any{}
	var firstFrom, firstTo string
	for svc, desiredImg := range resolvedTargets {
		ctr, ok := currentByName[svc]
		if !ok || strings.TrimSpace(desiredImg) == "" {
			return receipt, sub, errWriteBlocked
		}
		refreshSameTag := deployplan.KubeRefreshSameTag(svc, ctr.Image, desiredImg, fresh.VersionEvidence)
		targets[svc] = rt.WorkloadImage{Image: desiredImg, RefreshSameTag: refreshSameTag}
		beforeImages[svc] = ctr.Image
		changedImages[svc] = desiredImg
		diagServices = append(diagServices, fields{"service": svc, "from_version": ctr.Image, "to_version": desiredImg})
		if firstFrom == "" {
			firstFrom, firstTo = ctr.Image, desiredImg
		}
	}
	if len(targets) == 0 {
		return receipt, sub, errWriteBlocked
	}
	plan, err := k.ReviewWorkloadUpdate(ctx, ref, targets, owner)
	if err != nil || plan == nil {
		if err == nil {
			err = errWriteBlocked
		}
		return receipt, sub, err
	}
	finger := plan.Fingerprint()
	baseline, err := json.Marshal(live.SubmissionTarget(beforeImages))
	if err != nil {
		return receipt, sub, err
	}
	sent, err := plan.Submit(ctx, func(ctx context.Context, actual string) error {
		if actual != finger || !plan.Matches(live) {
			return errPlanChanged
		}
		e := q.transaction(ctx, func(tx *sql.Tx) error {
			after, e := q.serviceTaskInputs(ctx, tx, executor, c.ID, "kubernetes", "kubernetes_workload")
			if e != nil {
				return e
			}
			currentOwner, e := stackOwner(ctx, tx, c.ID)
			if e != nil {
				return e
			}
			if !reflect.DeepEqual(before, after) || !reflect.DeepEqual(owner, currentOwner) {
				return errPayloadChanged
			}
			return nil
		})
		if e != nil {
			return e
		}
		receipt, e = q.checkpointKubeWrite(ctx, c, run, fresh, baseline, nil, snapshot)
		return e
	})
	if err != nil {
		return receipt, sub, err
	}
	sub = Submission{
		Diagnostics: fields{"services": diagServices},
		Target:      sent.SubmissionTarget(changedImages),
	}
	if len(changedImages) == 1 {
		sub.FromVersion = &firstFrom
		sub.ToVersion = &firstTo
	}
	return receipt, sub, nil
}

// SubmitHelmDeployment downloads and verifies the selected Helm chart archive, runs helm upgrade
// behind an atomic pre-write checkpoint, and returns the submission receipt for readiness observation.
func (q *Queue) SubmitHelmDeployment(ctx context.Context, c Claim, run int64, download func(context.Context, discovery.Source, string, string) ([]byte, error)) (receipt DeploymentWrite, sub Submission, err error) {
	if c.Kind != "deploy" || run <= 0 {
		return receipt, sub, errWriteBlocked
	}
	var executor int64
	var snap deploymentSnapshot
	var mat deployenv.Material
	var selected fields
	var installed deployplan.HelmArtifact
	var payload fields
	var hasTakeover bool
	var owner map[string]string
	var src discovery.Source
	err = q.transaction(ctx, func(tx *sql.Tx) error {
		var raw string
		if e := tx.QueryRowContext(ctx, `SELECT payload, json_extract(payload,'$.executor_id') FROM tasks WHERE `+owned+` AND kind='deploy' AND json_type(result,'$.mutation_started')='false' AND json_extract(result,'$.run_id')=?`, c.ID, c.Owner, epoch(q.now()), run).Scan(&raw, &executor); e != nil {
			return errWriteBlocked
		}
		var e error
		payload, e = materialJSON(&raw)
		if e != nil {
			return errPayloadChanged
		}
		snap, e = storedExecutorSnapshot(ctx, tx, executor, payload["manual"] == true)
		if e != nil {
			return e
		}
		if snap.Executor["deployment_environment_type"] != "kubernetes" || objMode(snap.Executor["target_ref"]) != "helm_release" {
			return errSnapshotUnsupported
		}
		targets, _ := payload["targets"].([]any)
		if len(targets) != 1 {
			return errStaleDesired
		}
		selected, _ = targets[0].(fields)
		if str(selected["chart_version"]) == "" {
			return errStaleDesired
		}
		installed, e = installedHelmArtifact(ctx, tx.QueryRowContext, executor)
		if e != nil {
			return e
		}
		hasTakeover = legacyCoordinates(payload, installed)
		owner, e = stackOwner(ctx, tx, c.ID)
		if e != nil {
			return e
		}
		connID, ok := snap.Executor["deployment_environment_id"].(int64)
		if !ok {
			return errWriteBlocked
		}
		mat, e = q.runtimeMaterial(ctx, tx.QueryRowContext, connID)
		return e
	})
	if err != nil {
		return receipt, sub, err
	}
	var sourceID int64
	if n, ok := selected["source_id"].(json.Number); ok {
		sourceID, _ = n.Int64()
	} else if id, ok := snap.Executor["tracker_source_id"].(int64); ok {
		sourceID = id
	}
	if sourceID <= 0 {
		return receipt, sub, errWriteBlocked
	}
	src, err = q.DiscoverySource(ctx, sourceID)
	if err != nil {
		return receipt, sub, err
	}
	chartVer := str(selected["chart_version"])
	wantDigest := helmDigest(selected["chart_digest"])
	if download == nil {
		download = func(ctx context.Context, s discovery.Source, ver, dig string) ([]byte, error) {
			return source.DownloadHelmChart(ctx, s, ver, dig, &q.Outbound)
		}
	}
	archive, err := download(ctx, src, chartVer, wantDigest)
	if err != nil || len(archive) == 0 {
		if err == nil {
			err = errors.New("empty_helm_archive")
		}
		return receipt, sub, err
	}
	sumBytes := sha256.Sum256(archive)
	actualDigest := "sha256:" + hex.EncodeToString(sumBytes[:])
	if wantDigest != "" && wantDigest != actualDigest {
		return receipt, sub, errStaleDesired
	}
	refMap, _ := snap.Executor["target_ref"].(fields)
	rel, err := helmrelease.Open(mat, helmrelease.Target{
		Namespace: str(refMap["namespace"]),
		Name:      str(refMap["release_name"]),
		Chart:     str(refMap["chart_name"]),
	})
	if err != nil {
		return receipt, sub, err
	}
	beforeSnap, err := rel.Snapshot(ctx)
	if err != nil {
		return receipt, sub, err
	}
	applyFn := rel.Upgrade
	oldArtifact := deployplan.HelmArtifact{}
	if hasTakeover {
		applyFn = rel.ReapplyConfirmed
		oldArtifact = installed
	}
	afterSnap, sent, err := applyFn(ctx, beforeSnap, helmrelease.Artifact{Version: chartVer, Digest: actualDigest}, archive, oldArtifact, func(ctx context.Context, freshSnap helmrelease.Snapshot) error {
		if !reflect.DeepEqual(freshSnap, beforeSnap) {
			return errPlanChanged
		}
		liveEv, e := q.ReviewHelmDeploymentTask(ctx, executor, c.ID, helmrelease.ReadAdmission)
		if e != nil {
			return e
		}
		if len(liveEv.Markers) == 0 {
			return errWriteBlocked
		}
		for _, m := range liveEv.Markers {
			if m["meta.helm.sh/release-name"] != beforeSnap.Target.Name || m["meta.helm.sh/release-namespace"] != beforeSnap.Target.Namespace {
				return errWriteBlocked
			}
		}
		var takeover *deployplan.HelmTakeoverLive
		if hasTakeover {
			live := freshSnap.TakeoverLive()
			takeover = &live
		}
		base, e := json.Marshal(fields{
			"kind":                   "helm_release",
			"release":                fields{"version": beforeSnap.Facts.Revision},
			"submitted_chart_digest": actualDigest,
		})
		if e != nil {
			return e
		}
		snapshot := freshSnap.RecoverySnapshot()
		if installed.Digest != "" && freshSnap.At(installed.Version, installed.Digest, installed) {
			snapshot["chart_digest"] = installed.Digest
		}
		receipt, e = q.checkpointKubeWrite(ctx, c, run, liveEv, base, takeover, snapshot)
		return e
	})
	if err != nil || !sent {
		if err == nil {
			err = errWriteBlocked
		}
		return receipt, sub, err
	}
	k, err := rt.NewKubernetes(mat)
	if err != nil {
		return receipt, sub, err
	}
	defer k.Close()
	workloads, err := k.MarkHelmWorkloads(ctx, afterSnap.Target.Namespace, afterSnap.Target.Name, afterSnap.Facts.Revision, afterSnap.Facts.RecordUID, afterSnap.Manifest, owner)
	if err != nil {
		return receipt, sub, err
	}
	fromVer := beforeSnap.Facts.Version
	toVer := afterSnap.Facts.Version
	sub = Submission{
		FromVersion: &fromVer,
		ToVersion:   &toVer,
		Target: fields{
			"kind":          "helm_release",
			"release":       fields{"version": afterSnap.Facts.Revision},
			"chart_version": afterSnap.Facts.Version,
			"app_version":   afterSnap.Facts.AppVersion,
			"chart_digest":  actualDigest,
			"revision_uid":  afterSnap.Facts.RecordUID,
			"workloads":     workloads,
		},
	}
	return receipt, sub, nil
}
