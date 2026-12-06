package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/taskmgmt"
	"strings"
)

// ErrImageSourceRequired distinguishes Git-only trackers from a temporarily unconfirmed image.
var ErrImageSourceRequired = taskmgmt.ErrImageSourceRequired

// ErrChooseImageSource means the operator must bind an explicit source before retrying.
var ErrChooseImageSource = taskmgmt.ErrChooseImageSource
var errNoManualTarget = taskmgmt.ErrNoManualTarget

func verifyLegacyManual(ctx context.Context, tx *sql.Tx, p fields, resourceKey string) error {
	id, ok := p["executor_id"].(json.Number)
	if !ok || p["manual"] != true {
		return errNoManualTarget
	}
	executor, err := id.Int64()
	if err != nil || executor <= 0 {
		return errNoManualTarget
	}
	var ssh bool
	if err = tx.QueryRowContext(ctx, `SELECT json_extract(target_ref,'$.mode')='ssh_compose' FROM executors WHERE id=?`, executor).Scan(&ssh); err != nil {
		return err
	}
	if ssh {
		s, e := readExecutorSnapshot(ctx, tx, executor, true, true)
		if e != nil {
			return e
		}
		if s.Identity != p["config_identity"] || s.ResourceKey != resourceKey {
			return errPayloadChanged
		}
	}
	targets, policy, err := manualDeploymentTargets(ctx, tx, executor)
	if err != nil {
		return err
	}
	// Matching source coordinates alone cannot authorize a different service using the same image.
	if !sameBindingJSON(p["targets"], targets) || len(policy) > 0 && !sameBindingJSON(p["policy_bindings"], policy) {
		return errNoManualTarget
	}
	return nil
}

func manualDeploymentTargets(ctx context.Context, tx *sql.Tx, executor int64) ([]fields, []fields, error) {
	var name, mode string
	var source sql.NullInt64
	var channel sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT tracker_name,json_extract(target_ref,'$.mode'),tracker_source_id,channel_name FROM executors WHERE id=? AND enabled`, executor).Scan(&name, &mode, &source, &channel); err != nil {
		return nil, nil, err
	}
	if mode == "container" && !source.Valid && !channel.Valid {
		target, err := unboundManualImage(ctx, tx, name)
		if err != nil {
			return nil, nil, err
		}
		return []fields{target}, []fields{}, nil
	}
	bindings, err := executorBindings(ctx, tx, executor)
	if err != nil {
		return nil, nil, err
	}
	targets := []fields{}
	ready := false
	for _, b := range bindings {
		if b.target == nil {
			targets = append(targets, fields{"tracker_name": b.tracker, "source_id": b.source, "channel": b.channel, "target": nil, "chart_version": nil, "chart_digest": nil})
			continue
		}
		ready = true
		targets = append(targets, queueBindingTarget(b.target))
	}
	if !ready {
		return nil, nil, errNoManualTarget
	}
	return targets, servicePolicy(bindings), nil
}

func unboundManualImage(ctx context.Context, tx *sql.Tx, name string) (fields, error) {
	var hasImage bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM aggregate_tracker_sources s JOIN aggregate_trackers a ON a.id=s.aggregate_tracker_id WHERE a.name=? AND a.enabled AND s.enabled AND s.source_type='container')`, name).Scan(&hasImage); err != nil {
		return nil, err
	}
	if !hasImage {
		return nil, ErrImageSourceRequired
	}
	proj, err := (projectionReader{tx}).projection(ctx, name)
	if err != nil {
		return nil, err
	}
	// A display-only history row cannot authorize a write without its source evidence.
	if proj.legacy != nil {
		return nil, errInventoryBackfill
	}
	winner, err := proj.winner(groups(proj.obs))
	if err != nil {
		return nil, err
	}
	if winner == nil {
		return nil, errNoManualTarget
	}
	tag := str(winner.summary["version"])
	// A partially migrated sibling may also own this tag; its absence from the candidate table proves nothing.
	var uninitialized bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM aggregate_tracker_sources s JOIN aggregate_trackers a ON a.id=s.aggregate_tracker_id WHERE a.name=? AND s.enabled AND s.source_type='container' AND NOT EXISTS(SELECT 1 FROM source_inventory_scans i WHERE i.tracker_source_id=s.id) AND (EXISTS(SELECT 1 FROM source_release_aliases l WHERE l.tracker_source_id=s.id AND l.alias=?) OR EXISTS(SELECT 1 FROM source_release_history h WHERE h.tracker_source_id=s.id AND h.tag_name=?) OR EXISTS(SELECT 1 FROM source_release_observations o WHERE o.tracker_source_id=s.id AND o.tag_name=?)))`, name, tag, tag, tag).Scan(&uninitialized)
	if err != nil {
		return nil, err
	}
	if uninitialized {
		return nil, errInventoryBackfill
	}
	rows, err := tx.QueryContext(ctx, `SELECT c.confirmed,coalesce(nullif(json_extract(c.payload,'$.artifact_digest'),''),json_extract(c.payload,'$.commit_sha'),'') FROM source_current_candidates c JOIN aggregate_tracker_sources s ON s.id=c.tracker_source_id JOIN aggregate_trackers t ON t.id=s.aggregate_tracker_id WHERE t.name=? AND t.enabled AND s.enabled AND s.source_type='container' AND c.tag_name=? AND c.listed`, name, tag)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	digest := ""
	unknown := false
	for rows.Next() {
		var confirmed bool
		var d string
		if err = rows.Scan(&confirmed, &d); err != nil {
			return nil, err
		}
		d = strings.ToLower(strings.TrimSpace(d))
		if !confirmed || !imageSHA256.MatchString(d) {
			unknown = true
			continue
		}
		if digest != "" && digest != d {
			return nil, ErrChooseImageSource
		}
		digest = d
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if unknown || digest == "" {
		return nil, errNoManualTarget
	}
	for _, o := range proj.obs {
		if o.snap.SourceType == "container" && o.snap.State == "ready" && o.contrib["tag_name"] == tag && strings.EqualFold(str(o.contrib["digest"]), digest) {
			return fields{"tracker_name": name, "source_id": nil, "channel": nil, "target": []string{tag, digest}, "chart_version": nil, "chart_digest": nil}, nil
		}
	}
	return nil, errNoManualTarget
}
