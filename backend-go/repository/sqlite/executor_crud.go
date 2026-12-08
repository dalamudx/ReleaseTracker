package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/executormgmt"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

const defaultExecutorHealthCheckJSON = `{"strategy":"none","use_default_strategy":false,"failure_policy":"mark_failed","grace_period_seconds":0,"attempt_timeout_seconds":0,"interval_seconds":0,"probe_window_seconds":0,"services":null,"http":null,"tcp":null}`

func defaultExecutorHealthCheckMap() map[string]any {
	out := map[string]any{}
	_ = json.Unmarshal([]byte(defaultExecutorHealthCheckJSON), &out)
	return out
}

func validateSourceBindingTx(ctx context.Context, tx *sql.Tx, sourceID int64, channelName, expectedType string) (string, error) {
	var trackerName, srcType, cfgRaw string
	var enabled bool
	err := tx.QueryRowContext(ctx, `SELECT a.name, s.source_type, s.enabled, COALESCE(s.source_config, '{}') FROM aggregate_tracker_sources s JOIN aggregate_trackers a ON a.id = s.aggregate_tracker_id WHERE s.id=?`, sourceID).
		Scan(&trackerName, &srcType, &enabled, &cfgRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("%w: Referenced tracker source not found", executormgmt.ErrInvalidInput)
	}
	if err != nil {
		return "", err
	}
	if !enabled {
		return "", fmt.Errorf("%w: Referenced tracker source is disabled", executormgmt.ErrInvalidInput)
	}
	srcType = strings.ToLower(strings.TrimSpace(srcType))
	if srcType != expectedType {
		return "", fmt.Errorf("%w: Executor requires %s tracker source, got %s", executormgmt.ErrInvalidInput, expectedType, srcType)
	}
	channelName = strings.TrimSpace(channelName)
	if channelName == "" {
		return "", fmt.Errorf("%w: channel_name is required for bound source", executormgmt.ErrInvalidInput)
	}
	var srcCfg map[string]any
	if err := json.Unmarshal([]byte(cfgRaw), &srcCfg); err == nil {
		if rawCh, ok := srcCfg["release_channels"].([]any); ok && len(rawCh) > 0 {
			found := false
			for _, item := range rawCh {
				if ch, ok := item.(map[string]any); ok {
					n, _ := ch["name"].(string)
					k, _ := ch["release_channel_key"].(string)
					if strings.TrimSpace(n) == channelName || strings.TrimSpace(k) == channelName {
						found = true
						break
					}
				}
			}
			if !found {
				return "", fmt.Errorf("%w: Channel %s not found on tracker source", executormgmt.ErrInvalidInput, channelName)
			}
		}
	}
	return trackerName, nil
}

type validatedExecutor struct {
	Name                string
	RuntimeType         string
	RuntimeConnectionID int64
	TrackerName         string
	TrackerSourceID     *int64
	ChannelName         *string
	ServiceBindings     []executormgmt.ServiceBindingInput
	Enabled             bool
	UpdateMode          string
	AutoUpdatePolicy    string
	ImageSelectionMode  string
	ImageReferenceMode  string
	TargetRefJSON       string
	TargetRefMap        map[string]any
	MaintenanceJSON     *string
	HealthCheckJSON     string
	HealthCheckMap      map[string]any
	Description         *string
}

func validateExecutorTx(ctx context.Context, tx *sql.Tx, in executormgmt.ExecutorInput, existingID *int64) (validatedExecutor, error) {
	var out validatedExecutor
	out.Name = strings.TrimSpace(in.Name)
	if out.Name == "" {
		return out, fmt.Errorf("%w: Executor name is required", executormgmt.ErrInvalidInput)
	}
	out.RuntimeType = strings.ToLower(strings.TrimSpace(in.RuntimeType))
	if !validRuntimeTypes[out.RuntimeType] {
		return out, fmt.Errorf("%w: Unsupported runtime_type", executormgmt.ErrInvalidInput)
	}
	if in.RuntimeConnectionID <= 0 {
		return out, fmt.Errorf("%w: runtime_connection_id is required", executormgmt.ErrInvalidInput)
	}
	var connType string
	err := tx.QueryRowContext(ctx, `SELECT type FROM runtime_connections WHERE id=?`, in.RuntimeConnectionID).Scan(&connType)
	if errors.Is(err, sql.ErrNoRows) {
		return out, fmt.Errorf("%w: Runtime connection not found", executormgmt.ErrInvalidInput)
	}
	if err != nil {
		return out, err
	}
	if strings.ToLower(strings.TrimSpace(connType)) != out.RuntimeType {
		return out, fmt.Errorf("%w: Runtime connection type mismatch", executormgmt.ErrInvalidInput)
	}
	out.RuntimeConnectionID = in.RuntimeConnectionID
	out.TargetRefMap = in.TargetRef
	if out.TargetRefMap == nil {
		out.TargetRefMap = map[string]any{}
	}
	mode, _ := out.TargetRefMap["mode"].(string)
	mode = strings.ToLower(strings.TrimSpace(mode))
	expectedSrcType := "container"
	if out.RuntimeType == "kubernetes" && mode == "helm_release" {
		expectedSrcType = "helm"
	}
	if len(in.ServiceBindings) > 0 {
		seen := map[string]bool{}
		for _, b := range in.ServiceBindings {
			svc := strings.TrimSpace(b.Service)
			if svc == "" || seen[svc] {
				return out, fmt.Errorf("%w: Invalid or duplicate service binding", executormgmt.ErrInvalidInput)
			}
			seen[svc] = true
			tName, err := validateSourceBindingTx(ctx, tx, b.TrackerSourceID, b.ChannelName, expectedSrcType)
			if err != nil {
				return out, err
			}
			if out.TrackerName == "" {
				out.TrackerName = tName
			}
			out.ServiceBindings = append(out.ServiceBindings, executormgmt.ServiceBindingInput{
				Service:         svc,
				TrackerSourceID: b.TrackerSourceID,
				ChannelName:     strings.TrimSpace(b.ChannelName),
			})
		}
	} else if in.TrackerSourceID != nil && *in.TrackerSourceID > 0 {
		ch := ""
		if in.ChannelName != nil {
			ch = strings.TrimSpace(*in.ChannelName)
		}
		tName, err := validateSourceBindingTx(ctx, tx, *in.TrackerSourceID, ch, expectedSrcType)
		if err != nil {
			return out, err
		}
		out.TrackerName = tName
		idCopy := *in.TrackerSourceID
		out.TrackerSourceID = &idCopy
		out.ChannelName = &ch
	} else {
		return out, fmt.Errorf("%w: Executor must bind an enabled %s tracker source", executormgmt.ErrInvalidInput, expectedSrcType)
	}
	if strings.TrimSpace(in.TrackerName) != "" {
		out.TrackerName = strings.TrimSpace(in.TrackerName)
	}
	out.Enabled = true
	if in.Enabled != nil {
		out.Enabled = *in.Enabled
	}
	out.UpdateMode = strings.ToLower(strings.TrimSpace(in.UpdateMode))
	if out.UpdateMode == "" {
		out.UpdateMode = "manual"
	}
	if out.UpdateMode != "manual" && out.UpdateMode != "auto" {
		return out, fmt.Errorf("%w: Invalid update_mode", executormgmt.ErrInvalidInput)
	}
	out.AutoUpdatePolicy = strings.ToLower(strings.TrimSpace(in.AutoUpdatePolicy))
	if out.AutoUpdatePolicy == "" {
		out.AutoUpdatePolicy = "patch"
	}
	if out.AutoUpdatePolicy != "patch" && out.AutoUpdatePolicy != "minor" && out.AutoUpdatePolicy != "all" {
		return out, fmt.Errorf("%w: Invalid auto_update_policy", executormgmt.ErrInvalidInput)
	}
	out.ImageSelectionMode = strings.TrimSpace(in.ImageSelectionMode)
	if out.ImageSelectionMode == "" {
		out.ImageSelectionMode = "replace_tag_on_current_image"
	}
	out.ImageReferenceMode = strings.TrimSpace(in.ImageReferenceMode)
	if out.ImageReferenceMode == "" {
		out.ImageReferenceMode = "digest"
	}
	refBytes, err := json.Marshal(out.TargetRefMap)
	if err != nil {
		return out, fmt.Errorf("%w: Invalid target_ref", executormgmt.ErrInvalidInput)
	}
	out.TargetRefJSON = string(refBytes)
	if in.MaintenanceWindow != nil {
		mwBytes, err := json.Marshal(in.MaintenanceWindow)
		if err != nil {
			return out, fmt.Errorf("%w: Invalid maintenance_window", executormgmt.ErrInvalidInput)
		}
		s := string(mwBytes)
		out.MaintenanceJSON = &s
	}
	hc := defaultExecutorHealthCheckMap()
	for k, v := range in.HealthCheck {
		hc[k] = v
	}
	hcBytes, err := json.Marshal(hc)
	if err != nil {
		return out, fmt.Errorf("%w: Invalid health_check", executormgmt.ErrInvalidInput)
	}
	out.HealthCheckJSON = string(hcBytes)
	out.HealthCheckMap = hc
	out.Description = in.Description
	var dupID int64
	err = tx.QueryRowContext(ctx, `SELECT id FROM executors WHERE name=?`, out.Name).Scan(&dupID)
	if err == nil && (existingID == nil || dupID != *existingID) {
		return out, fmt.Errorf("%w: Executor name already exists", executormgmt.ErrInvalidInput)
	}
	return out, nil
}

// CreateExecutor creates a validated executor and its service bindings atomically.
func (q *Queue) CreateExecutor(ctx context.Context, in executormgmt.ExecutorInput) (map[string]any, error) {
	nowISO := q.now().UTC().Format("2006-01-02T15:04:05")
	var id int64
	var v validatedExecutor
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		var err error
		v, err = validateExecutorTx(ctx, tx, in, nil)
		if err != nil {
			return err
		}
		var srcID, chName, mw, desc any
		if v.TrackerSourceID != nil {
			srcID = *v.TrackerSourceID
		}
		if v.ChannelName != nil {
			chName = *v.ChannelName
		}
		if v.MaintenanceJSON != nil {
			mw = *v.MaintenanceJSON
		}
		if v.Description != nil {
			desc = *v.Description
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO executors(name,runtime_type,runtime_connection_id,tracker_name,tracker_source_id,channel_name,enabled,update_mode,auto_update_policy,image_selection_mode,image_reference_mode,target_ref,maintenance_window,health_check,description,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			v.Name, v.RuntimeType, v.RuntimeConnectionID, v.TrackerName, srcID, chName, boolInt(v.Enabled), v.UpdateMode, v.AutoUpdatePolicy, v.ImageSelectionMode, v.ImageReferenceMode, v.TargetRefJSON, mw, v.HealthCheckJSON, desc, nowISO, nowISO)
		if err != nil {
			return err
		}
		id, _ = res.LastInsertId()
		for _, b := range v.ServiceBindings {
			if _, err := tx.ExecContext(ctx, `INSERT INTO executor_service_bindings(executor_id,service,tracker_source_id,channel_name,created_at,updated_at) VALUES(?,?,?,?,?,?)`, id, b.Service, b.TrackerSourceID, b.ChannelName, nowISO, nowISO); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO executor_status(executor_id,updated_at) VALUES(?,?)`, id, nowISO)
		return err
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"message":            "Executor " + v.Name + " created",
		"id":                 id,
		"auto_update_policy": v.AutoUpdatePolicy,
		"health_check":       v.HealthCheckMap,
	}, nil
}

// UpdateExecutor validates and updates an executor and its service bindings.
func (q *Queue) UpdateExecutor(ctx context.Context, id int64, in executormgmt.ExecutorInput) (map[string]any, error) {
	nowISO := q.now().UTC().Format("2006-01-02T15:04:05")
	var v validatedExecutor
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM executors WHERE id=?`, id).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			return fmt.Errorf("%w: Executor not found", executormgmt.ErrNotFound)
		}
		var err error
		v, err = validateExecutorTx(ctx, tx, in, &id)
		if err != nil {
			return err
		}
		var srcID, chName, mw, desc any
		if v.TrackerSourceID != nil {
			srcID = *v.TrackerSourceID
		}
		if v.ChannelName != nil {
			chName = *v.ChannelName
		}
		if v.MaintenanceJSON != nil {
			mw = *v.MaintenanceJSON
		}
		if v.Description != nil {
			desc = *v.Description
		}
		if _, err := tx.ExecContext(ctx, `UPDATE executors SET name=?,runtime_type=?,runtime_connection_id=?,tracker_name=?,tracker_source_id=?,channel_name=?,enabled=?,update_mode=?,auto_update_policy=?,image_selection_mode=?,image_reference_mode=?,target_ref=?,maintenance_window=?,health_check=?,description=?,updated_at=? WHERE id=?`,
			v.Name, v.RuntimeType, v.RuntimeConnectionID, v.TrackerName, srcID, chName, boolInt(v.Enabled), v.UpdateMode, v.AutoUpdatePolicy, v.ImageSelectionMode, v.ImageReferenceMode, v.TargetRefJSON, mw, v.HealthCheckJSON, desc, nowISO, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM executor_service_bindings WHERE executor_id=?`, id); err != nil {
			return err
		}
		for _, b := range v.ServiceBindings {
			if _, err := tx.ExecContext(ctx, `INSERT INTO executor_service_bindings(executor_id,service,tracker_source_id,channel_name,created_at,updated_at) VALUES(?,?,?,?,?,?)`, id, b.Service, b.TrackerSourceID, b.ChannelName, nowISO, nowISO); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"message":            "Executor " + v.Name + " updated",
		"auto_update_policy": v.AutoUpdatePolicy,
		"health_check":       v.HealthCheckMap,
	}, nil
}

// DeleteExecutor deletes an executor unless it is running or has locked recovery snapshots.
func (q *Queue) DeleteExecutor(ctx context.Context, id int64) (string, error) {
	var name string
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT name FROM executors WHERE id=?`, id).Scan(&name)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: Executor not found", executormgmt.ErrNotFound)
		}
		if err != nil {
			return err
		}
		var active int
		_ = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE kind IN ('deploy','recover') AND state='running' AND json_extract(payload,'$.executor_id')=?`, id).Scan(&active)
		if active > 0 {
			return fmt.Errorf("%w: Executor is running or requires snapshot recovery", executormgmt.ErrConflict)
		}
		var locked int
		_ = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM executor_snapshots WHERE executor_id=? AND locked=1`, id).Scan(&locked)
		if locked > 0 {
			return fmt.Errorf("%w: Executor is running or requires snapshot recovery", executormgmt.ErrConflict)
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM executors WHERE id=?`, id)
		return err
	})
	return name, err
}

// PreviewExecutorConfiguration validates an unsaved executor form and optionally performs read-only runtime inspection.
func (q *Queue) PreviewExecutorConfiguration(ctx context.Context, executorID *int64, cfg executormgmt.ExecutorInput, readImages executormgmt.ImageRead) (map[string]any, error) {
	var v validatedExecutor
	var mat *runtimeconn.Material
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		if executorID != nil {
			var cnt int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM executors WHERE id=?`, *executorID).Scan(&cnt); err != nil || cnt == 0 {
				return fmt.Errorf("%w: Executor not found", executormgmt.ErrNotFound)
			}
		}
		var err error
		v, err = validateExecutorTx(ctx, tx, cfg, executorID)
		if err != nil {
			return err
		}
		m, err := q.runtimeMaterial(ctx, tx.QueryRowContext, v.RuntimeConnectionID)
		if err == nil {
			mat = &m
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	result := map[string]any{
		"valid":              true,
		"name":               v.Name,
		"runtime_type":       v.RuntimeType,
		"tracker_name":       v.TrackerName,
		"auto_update_policy": v.AutoUpdatePolicy,
		"health_check":       v.HealthCheckMap,
		"configuration_diff": nil,
		"comparison_error":   nil,
	}
	if readImages != nil && mat != nil && v.RuntimeType != "ssh" {
		diff, err := readImages(ctx, *mat, v.TargetRefMap)
		if err != nil {
			result["comparison_error"] = "runtime_inspection_failed"
		} else {
			result["configuration_diff"] = diff
		}
	}
	return result, nil
}

// AnalyzeSSHCompose validates an enabled SSH runtime connection and runs read-only compose analysis.
func (q *Queue) AnalyzeSSHCompose(ctx context.Context, connID int64, target map[string]any, analyze func(context.Context, runtimeconn.Material, *runtimeconn.Material, map[string]any) (map[string]any, error)) (map[string]any, error) {
	var mat runtimeconn.Material
	var proxy *runtimeconn.Material
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		var kind string
		var enabled bool
		err := tx.QueryRowContext(ctx, `SELECT type, enabled FROM runtime_connections WHERE id=?`, connID).Scan(&kind, &enabled)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: Runtime connection not found", executormgmt.ErrNotFound)
		}
		if err != nil {
			return err
		}
		if kind != "ssh" || !enabled {
			return fmt.Errorf("%w: An enabled SSH connection is required", executormgmt.ErrInvalidInput)
		}
		mat, proxy, err = q.sshMaterial(ctx, tx, connID)
		return err
	})
	if err != nil {
		return nil, err
	}
	out, err := analyze(ctx, mat, proxy, target)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", executormgmt.ErrInvalidInput, err)
	}
	return out, nil
}

// PreviewSSHExecutor returns read-only SSH executor status, locked snapshots, and live compose analysis.
func (q *Queue) PreviewSSHExecutor(ctx context.Context, executorID int64, analyze func(context.Context, runtimeconn.Material, *runtimeconn.Material, map[string]any) (map[string]any, error)) (map[string]any, error) {
	var connID int64
	var refRaw string
	var mat runtimeconn.Material
	var proxy *runtimeconn.Material
	var lockedSnapshots []int64
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		var rtType string
		err := tx.QueryRowContext(ctx, `SELECT runtime_type, runtime_connection_id, COALESCE(target_ref, '{}') FROM executors WHERE id=?`, executorID).Scan(&rtType, &connID, &refRaw)
		if errors.Is(err, sql.ErrNoRows) || rtType != "ssh" {
			return fmt.Errorf("%w: SSH executor not found", executormgmt.ErrNotFound)
		}
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT id FROM executor_snapshots WHERE executor_id=? AND locked=1 ORDER BY id DESC`, executorID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var sid int64
			if err := rows.Scan(&sid); err == nil {
				lockedSnapshots = append(lockedSnapshots, sid)
			}
		}
		mat, proxy, err = q.sshMaterial(ctx, tx, connID)
		return err
	})
	if err != nil {
		return nil, err
	}
	ref := map[string]any{}
	_ = json.Unmarshal([]byte(refRaw), &ref)
	analysis, err := analyze(ctx, mat, proxy, ref)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", executormgmt.ErrInvalidInput, err)
	}
	if lockedSnapshots == nil {
		lockedSnapshots = []int64{}
	}
	return map[string]any{
		"executor_id":      executorID,
		"locked_snapshots": lockedSnapshots,
		"analysis":         analysis,
	}, nil
}

// EnqueueSSHRecovery validates a locked SSH snapshot and enqueues a manual recover task (HTTP 202).
func (q *Queue) EnqueueSSHRecovery(ctx context.Context, executorID, snapshotID int64, action string) (map[string]any, error) {
	action = strings.TrimSpace(action)
	if action != "restore_files" && action != "verify_and_unlock" {
		return nil, fmt.Errorf("%w: action must be restore_files or verify_and_unlock", executormgmt.ErrInvalidInput)
	}
	if snapshotID <= 0 {
		return nil, fmt.Errorf("%w: snapshot_id is required", executormgmt.ErrInvalidInput)
	}
	nowSec := float64(q.now().UnixMicro()) / 1e6
	var taskID int64
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		var rtType string
		err := tx.QueryRowContext(ctx, `SELECT runtime_type FROM executors WHERE id=?`, executorID).Scan(&rtType)
		if errors.Is(err, sql.ErrNoRows) || rtType != "ssh" {
			return fmt.Errorf("%w: SSH executor not found", executormgmt.ErrNotFound)
		}
		if err != nil {
			return err
		}
		var locked int
		err = tx.QueryRowContext(ctx, `SELECT locked FROM executor_snapshots WHERE id=? AND executor_id=?`, snapshotID, executorID).Scan(&locked)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: Snapshot not found", executormgmt.ErrNotFound)
		}
		if err != nil {
			return err
		}
		if locked != 1 {
			return fmt.Errorf("%w: Snapshot is not locked for recovery", executormgmt.ErrConflict)
		}
		var active int
		_ = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE kind IN ('deploy','recover') AND state IN ('queued','running') AND json_extract(payload,'$.executor_id')=?`, executorID).Scan(&active)
		if active > 0 {
			return fmt.Errorf("%w: Executor is queued or running", executormgmt.ErrConflict)
		}
		snap, err := readExecutorSnapshot(ctx, tx, executorID, true, true)
		if err != nil {
			return fmt.Errorf("%w: Failed to capture executor recovery identity", executormgmt.ErrConflict)
		}
		payloadBytes, err := json.Marshal(map[string]any{
			"executor_id":     executorID,
			"snapshot_id":     snapshotID,
			"action":          action,
			"config_identity": snap.Identity,
		})
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO tasks(kind,dedupe_key,resource_key,payload,state,priority,attempts,max_attempts,not_before,created_at,updated_at) VALUES('recover',?,?,?,'queued',100,0,1,?,?,?)`,
			fmt.Sprintf("ssh_recover:%d:%d:%s", executorID, snapshotID, action), snap.ResourceKey, string(payloadBytes), nowSec, nowSec, nowSec)
		if err != nil {
			return err
		}
		taskID, _ = res.LastInsertId()
		_, err = tx.ExecContext(ctx, `INSERT INTO task_triggers(task_id,trigger_mode,created_at) VALUES(?,'manual',?)`, taskID, nowISOFromSec(nowSec))
		return err
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"task_id":     taskID,
		"executor_id": executorID,
		"snapshot_id": snapshotID,
		"action":      action,
		"status":      "queued",
	}, nil
}

func nowISOFromSec(sec float64) string {
	return fmt.Sprintf("%.6f", sec)
}
