package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// Executors reads saved configuration only; listing never borrows a runtime client.
func (p *Preview) Executors(ctx context.Context, skip, limit int, search string) (fields, error) {
	tx, err := p.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	from := ` FROM executors e LEFT JOIN runtime_connections rc ON rc.id=e.runtime_connection_id`
	var args []any
	if search = strings.ToLower(strings.TrimSpace(search)); search != "" {
		from += ` WHERE LOWER(e.name) LIKE ? OR LOWER(COALESCE(e.description,'')) LIKE ? OR LOWER(COALESCE(e.tracker_name,'')) LIKE ? OR LOWER(e.runtime_type) LIKE ? OR LOWER(COALESCE(rc.name,'')) LIKE ?`
		for range 5 {
			args = append(args, "%"+search+"%")
		}
	}
	var total int64
	if err = tx.QueryRowContext(ctx, `SELECT count(*)`+from, args...).Scan(&total); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT e.id`+from+` ORDER BY e.name ASC LIMIT ? OFFSET ?`, append(args, limit, skip)...)
	if err != nil {
		return nil, err
	}
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	items := []fields{}
	for _, id := range ids {
		item, e := executorListItem(ctx, tx, id)
		if e != nil {
			return nil, e
		}
		items = append(items, item)
	}
	return fields{"items": items, "total": total, "skip": skip, "limit": limit}, nil
}

func executorSavedConfig(ctx context.Context, tx *sql.Tx, id int64) (fields, error) {
	e, err := modelRow(ctx, tx, `SELECT id,name,runtime_type,runtime_connection_id,tracker_name,tracker_source_id,channel_name,enabled,image_selection_mode,image_reference_mode,update_mode,auto_update_policy,target_ref,maintenance_window,description,health_check FROM executors WHERE id=?`, id)
	if err != nil {
		return nil, err
	}
	e["enabled"] = e["enabled"] == int64(1)
	for _, key := range []string{"target_ref", "maintenance_window", "health_check"} {
		value, err := objectField(e, key)
		if err != nil {
			return nil, err
		}
		e[key] = value
	}
	win := e["maintenance_window"].(fields)
	projectedWindow := fields{}
	for _, key := range strings.Fields("timezone days_of_week start_time end_time") {
		if value, ok := win[key]; ok {
			projectedWindow[key] = value
		}
	}
	win = projectedWindow
	e["maintenance_window"] = win
	if len(win) == 0 {
		e["maintenance_window"] = nil
	} else {
		if _, ok := win["timezone"]; !ok {
			win["timezone"] = "UTC"
		}
		if _, ok := win["days_of_week"]; !ok {
			win["days_of_week"] = []any{}
		}
	}
	ref := e["target_ref"].(fields)
	mode := str(ref["mode"])
	modeError := executorReadModeError(str(e["runtime_type"]), ref["mode"])
	if modeError == "" {
		keys := map[string]string{
			"container":           "mode container_id container_name",
			"docker_compose":      "mode project working_dir config_files services service_count",
			"portainer_stack":     "mode endpoint_id stack_id stack_name stack_type entrypoint project_path",
			"kubernetes_workload": "mode namespace kind name services service_count allow_never_pull_override",
			"helm_release":        "mode namespace release_name chart_name chart_version chart_digest chart_revision app_version workloads service_count",
		}[mode]
		if keys != "" {
			projected := fields{}
			for _, key := range strings.Fields(keys) {
				if value, ok := ref[key]; ok {
					projected[key] = value
				}
			}
			ref = projected
			e["target_ref"] = ref
		}
		if ref["allow_never_pull_override"] == false {
			delete(ref, "allow_never_pull_override")
		}
		switch mode {
		case "docker_compose":
			for _, key := range []string{"config_files", "services"} {
				if ref[key] == nil {
					ref[key] = []any{}
				}
			}
		case "kubernetes_workload":
			if ref["services"] == nil {
				ref["services"] = []any{}
			}
		case "helm_release":
			if ref["workloads"] == nil {
				ref["workloads"] = []any{}
			}
		case "ssh_compose":
			for _, key := range []string{"env_files", "profiles"} {
				if ref[key] == nil {
					ref[key] = []any{}
				}
			}
			if _, ok := ref["discovery_id"]; !ok {
				ref["discovery_id"] = nil
			}
			if _, ok := ref["write_strategy"]; !ok {
				ref["write_strategy"] = "source"
			}
		}
		if mode != "ssh_compose" {
			for key, value := range ref {
				if value == nil {
					delete(ref, key)
				}
			}
		}
	}
	e["health_check"] = executorReadHealth(e["health_check"].(fields), mode)
	if message := modeError; message != "" {
		e["invalid_config_error"] = message
		e["enabled"] = false
		e["auto_update_policy"] = "all"
		e["maintenance_window"] = nil
		e["health_check"] = executorReadHealth(fields{}, "")
	}
	bindings, err := savedServiceBindings(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	e["service_bindings"] = bindings
	return e, nil
}

func savedServiceBindings(ctx context.Context, tx *sql.Tx, id int64) ([]fields, error) {
	bindings := []fields{}
	rows, err := tx.QueryContext(ctx, `SELECT service,tracker_source_id,channel_name FROM executor_service_bindings WHERE executor_id=? ORDER BY service ASC`, id)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var service, channel string
		var source int64
		if err = rows.Scan(&service, &source, &channel); err != nil {
			rows.Close()
			return nil, err
		}
		bindings = append(bindings, fields{"service": service, "tracker_source_id": source, "channel_name": channel})
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	return bindings, nil
}

func executorListItem(ctx context.Context, tx *sql.Tx, id int64) (fields, error) {
	e, err := executorSavedConfig(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	ref := e["target_ref"].(fields)
	var connection *string
	if err = tx.QueryRowContext(ctx, `SELECT (SELECT name FROM runtime_connections WHERE id=?)`, e["runtime_connection_id"]).Scan(&connection); err != nil {
		return nil, err
	}
	e["runtime_connection_name"] = connection
	e["compose_ownership"] = nil
	if e["runtime_type"] == "ssh" {
		var locked, verified, conflict bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM executor_snapshots WHERE executor_id=? AND locked=1), EXISTS(SELECT 1 FROM ssh_compose_ownership WHERE executor_id=? AND coalesce(runtime_key,'')!=''), EXISTS(SELECT 1 FROM executors WHERE runtime_type='ssh' AND id!=? AND runtime_connection_id=? AND json_extract(target_ref,'$.project')=?)`, id, id, id, e["runtime_connection_id"], ref["project"]).Scan(&locked, &verified, &conflict); err != nil {
			return nil, err
		}
		switch {
		case locked:
			e["compose_ownership"] = "recovery_required"
		case verified:
			e["compose_ownership"] = "verified"
		case conflict:
			e["compose_ownership"] = "conflict"
		default:
			e["compose_ownership"] = "verification_required"
		}
	}
	status, err := modelRow(ctx, tx, `SELECT id,executor_id,last_run_at,last_result,last_error,last_version,updated_at FROM executor_status WHERE executor_id=?`, id)
	if errors.Is(err, sql.ErrNoRows) {
		e["status"] = nil
		return e, nil
	}
	if err != nil {
		return nil, err
	}
	for _, key := range []string{"last_run_at", "updated_at"} {
		if status[key] != nil {
			_, stamp, err := legacyTime(str(status[key]))
			if err != nil {
				return nil, err
			}
			status[key] = stamp
		}
	}
	e["status"] = status
	return e, nil
}

// Preserve stored probe settings; effective system defaults belong to execution, not this view.
func executorReadHealth(m fields, mode string) fields {
	out := fields{"strategy": "none", "use_default_strategy": false, "failure_policy": "mark_failed", "notify_result": false, "readiness_enabled": true, "use_system_readiness_defaults": true, "http": nil, "tcp": nil, "services": nil, "grace_period_seconds": 0, "attempt_timeout_seconds": 0, "interval_seconds": 0, "probe_window_seconds": 0, "readiness_timeout_seconds": 600, "readiness_interval_seconds": 5, "readiness_attempt_timeout_seconds": 10, "readiness_stable_seconds": 10}
	for key, value := range m {
		out[key] = value
	}
	if _, ok := m["readiness_enabled"]; !ok {
		for _, key := range strings.Fields("use_default_strategy failure_policy grace_period_seconds attempt_timeout_seconds interval_seconds probe_window_seconds services http tcp") {
			if _, ok := m[key]; ok {
				out["readiness_enabled"] = m["use_default_strategy"] == true || out["strategy"] != "none"
				break
			}
		}
	} else if m["readiness_enabled"] == false {
		out["strategy"] = "none"
		out["use_default_strategy"] = false
		out["failure_policy"] = "mark_failed"
		out["services"] = nil
		out["http"] = nil
		out["tcp"] = nil
	}
	if out["failure_policy"] == "mark_failed_and_recover" {
		out["failure_policy"] = "mark_failed"
	}
	if out["strategy"] == "none" && out["use_default_strategy"] == true && mode != "ssh_compose" {
		out["strategy"] = "auto"
		if mode == "helm_release" {
			out["strategy"] = "helm_status"
		}
		out["grace_period_seconds"] = 15
		out["attempt_timeout_seconds"] = 10
		out["interval_seconds"] = 5
		out["probe_window_seconds"] = 180
		out["failure_policy"] = "mark_failed"
		out["services"] = nil
		out["http"] = nil
		out["tcp"] = nil
	}
	return out
}

func executorReadModeError(kind string, rawMode any) string {
	mode := str(rawMode)
	if kind == "ssh" || mode == "ssh_compose" {
		if kind != "ssh" || mode != "ssh_compose" {
			return "SSH executors require ssh_compose targets and an SSH connection"
		}
		return ""
	}
	if kind == "portainer" {
		if mode != "portainer_stack" {
			return "portainer runtime requires target_ref.mode 'portainer_stack'"
		}
		return ""
	}
	if kind == "kubernetes" && mode != "portainer_stack" && mode != "docker_compose" {
		if mode != "kubernetes_workload" && mode != "helm_release" {
			return "kubernetes runtime requires target_ref.mode 'kubernetes_workload' or 'helm_release'"
		}
		return ""
	}
	if rawMode == nil {
		return "target_ref.mode is required"
	}
	switch mode {
	case "container":
		return ""
	case "docker_compose":
		if kind == "docker" || kind == "podman" {
			return ""
		}
		return "target_ref.mode 'docker_compose' is only supported when runtime_type is 'docker' or 'podman'"
	case "portainer_stack":
		return "target_ref.mode 'portainer_stack' is only supported when runtime_type is 'portainer'"
	case "kubernetes_workload":
		return "target_ref.mode 'kubernetes_workload' is only supported when runtime_type is 'kubernetes'"
	case "helm_release":
		return "target_ref.mode 'helm_release' is only supported when runtime_type is 'kubernetes'"
	default:
		return "target_ref.mode must be one of: container, portainer_stack, docker_compose, kubernetes_workload, helm_release"
	}
}
