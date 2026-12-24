package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/domain/legacyjson"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/readiness"
)

var errSnapshotUnsupported = errors.New("unsupported_deployment_snapshot")

// Read only named model fields, not timestamps, storage receipts or unrelated credentials.
func modelRow(ctx context.Context, tx *sql.Tx, query string, id int64) (fields, error) {
	rows, e := tx.QueryContext(ctx, query, id)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	if !rows.Next() {
		if e = rows.Err(); e != nil {
			return nil, e
		}
		return nil, sql.ErrNoRows
	}
	keys, e := rows.Columns()
	if e != nil {
		return nil, e
	}
	v := make([]any, len(keys))
	p := make([]any, len(keys))
	for i := range v {
		p[i] = &v[i]
	}
	if e = rows.Scan(p...); e != nil {
		return nil, e
	}
	m := fields{}
	for i, k := range keys {
		m[k] = v[i]
	}
	return m, nil
}
func objectField(m fields, k string) (fields, error) {
	raw := m[k]
	if raw == nil || raw == "" {
		return fields{}, nil
	}
	s, ok := raw.(string)
	if !ok || !json.Valid([]byte(s)) {
		return nil, errSnapshotUnsupported
	}
	var out fields
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	if e := d.Decode(&out); e != nil || out == nil {
		return nil, errSnapshotUnsupported
	}
	return out, nil
}

func stripDiscoveredServices(ref fields) {
	// These previews are not service bindings or part of the saved project identity.
	if ref["mode"] == "portainer_stack" || ref["mode"] == "ssh_compose" {
		delete(ref, "services")
		delete(ref, "service_count")
	}
}

func storedExecutorSnapshot(ctx context.Context, tx *sql.Tx, id int64, rollback bool) (deploymentSnapshot, error) {
	return readExecutorSnapshot(ctx, tx, id, rollback, false)
}

// SSH queue inspection does not enable the generic deployment writer. An SSH mutation also requires a pinned live project, reviewed files, lock and recovery snapshot.
func readExecutorSnapshot(ctx context.Context, tx *sql.Tx, id int64, rollback, sshRead bool) (deploymentSnapshot, error) {
	var s deploymentSnapshot
	e, err := modelRow(ctx, tx, `SELECT id,name,deployment_environment_type,deployment_environment_id,tracker_name,tracker_source_id,channel_name,enabled,image_selection_mode,image_reference_mode,update_mode,auto_update_policy,target_ref,maintenance_window,description,health_check FROM executors WHERE id=?`, id)
	if err != nil {
		return s, err
	}
	connID, ok := e["deployment_environment_id"].(int64)
	if !ok || e["enabled"] != int64(1) || (e["update_mode"] != "immediate" && e["update_mode"] != "maintenance_window" && !(rollback && e["update_mode"] == "manual")) {
		return s, errSnapshotUnsupported
	}
	if !slices.Contains([]string{"patch", "minor", "all"}, str(e["auto_update_policy"])) || !slices.Contains([]string{"tag", "digest"}, str(e["image_reference_mode"])) || !slices.Contains([]string{"replace_tag_on_current_image", "use_tracker_image_and_tag"}, str(e["image_selection_mode"])) {
		return s, errSnapshotUnsupported
	}
	e["enabled"] = true
	win, err := objectField(e, "maintenance_window")
	if err != nil || !rollback && len(win) != 0 && e["update_mode"] != "maintenance_window" {
		return s, errSnapshotUnsupported
	}
	e["maintenance_window"] = nil
	if len(win) != 0 {
		// Keep released model defaults in the identity; a manual run does not wait for this window.
		window := fields{"timezone": "UTC", "days_of_week": []any{}}
		for _, key := range []string{"timezone", "start_time", "end_time"} {
			value, exists := win[key]
			if !exists && key == "timezone" {
				continue
			}
			if _, ok := value.(string); !ok {
				return s, errSnapshotUnsupported
			}
			window[key] = value
		}
		if value, exists := win["days_of_week"]; exists {
			days, ok := value.([]any)
			if !ok {
				return s, errSnapshotUnsupported
			}
			for _, day := range days {
				n, ok := day.(json.Number)
				if !ok {
					return s, errSnapshotUnsupported
				}
				if _, err := n.Int64(); err != nil {
					return s, errSnapshotUnsupported
				}
			}
			window["days_of_week"] = days
		}
		e["maintenance_window"] = window
	}
	ref, err := objectField(e, "target_ref")
	if err != nil {
		return s, err
	}
	kind := str(e["deployment_environment_type"])
	stripDiscoveredServices(ref)
	native := kind == "docker" || kind == "podman"
	var allowed string
	switch ref["mode"] {
	case "container":
		if !native || str(ref["container_name"]) == "" && str(ref["container_id"]) == "" {
			return s, errSnapshotUnsupported
		}
		allowed = "mode container_id container_name"
		if str(ref["container_name"]) != "" {
			delete(ref, "container_id")
		}
	case "ssh_compose":
		if !sshRead || kind != "ssh" {
			return s, errSnapshotUnsupported
		}
		allowed = "mode project working_dir config_files env_files profiles tool discovery_id write_strategy"
		if str(ref["project"]) == "" || str(ref["working_dir"]) == "" || !slices.Contains([]string{"source", "override"}, str(ref["write_strategy"])) {
			return s, errSnapshotUnsupported
		}
	case "portainer_stack":
		if kind != "portainer" || strings.ToLower(strings.TrimSpace(str(ref["stack_type"]))) != "standalone" || strings.TrimSpace(str(ref["stack_name"])) == "" {
			return s, errSnapshotUnsupported
		}
		for _, key := range []string{"endpoint_id", "stack_id"} {
			n, ok := ref[key].(json.Number)
			v, e := n.Int64()
			if !ok || e != nil || v <= 0 {
				return s, errSnapshotUnsupported
			}
		}
		for _, key := range []string{"project_path", "entrypoint"} {
			if v := ref[key]; v != nil && strings.TrimSpace(str(v)) == "" {
				return s, errSnapshotUnsupported
			}
		}
		allowed = "mode endpoint_id stack_id stack_name stack_type entrypoint project_path"
	case "docker_compose":
		if !native || strings.TrimSpace(str(ref["project"])) == "" {
			return s, errSnapshotUnsupported
		}
		allowed = "mode project working_dir config_files services service_count"
		ref["project"] = strings.TrimSpace(str(ref["project"]))
		for _, k := range []string{"config_files", "services"} {
			if ref[k] == nil {
				ref[k] = []any{}
			}
		}
	case "kubernetes_workload":
		if kind != "kubernetes" || !slices.Contains([]string{"Deployment", "StatefulSet", "DaemonSet"}, str(ref["kind"])) || strings.TrimSpace(str(ref["namespace"])) == "" || strings.TrimSpace(str(ref["name"])) == "" {
			return s, errSnapshotUnsupported
		}
		allowed = "mode namespace kind name services service_count allow_never_pull_override"
		if raw, exists := ref["allow_never_pull_override"]; exists {
			v, ok := raw.(bool)
			if !ok {
				return s, errSnapshotUnsupported
			}
			if !v {
				delete(ref, "allow_never_pull_override")
			}
		}
		ref["namespace"] = strings.TrimSpace(str(ref["namespace"]))
		ref["name"] = strings.TrimSpace(str(ref["name"]))
		items, ok := ref["services"].([]any)
		if ref["services"] != nil && !ok {
			return s, errSnapshotUnsupported
		}
		services := []any{}
		seen := map[string]bool{}
		for _, v := range items {
			item, ok := v.(fields)
			if !ok {
				return s, errSnapshotUnsupported
			}
			service := strings.ToLower(strings.TrimSpace(str(item["service"])))
			if service == "" {
				return s, errSnapshotUnsupported
			}
			if seen[service] {
				continue
			}
			seen[service] = true
			item["service"] = service
			if item["image"] != nil && strings.TrimSpace(str(item["image"])) == "" {
				item["image"] = nil
			}
			services = append(services, item)
		}
		ref["services"] = services
	case "helm_release":
		if kind != "kubernetes" || str(ref["namespace"]) == "" || str(ref["release_name"]) == "" {
			return s, errSnapshotUnsupported
		}
		allowed = "mode namespace release_name chart_name workloads service_count"
		for _, k := range []string{"chart_version", "chart_digest", "chart_revision", "app_version"} {
			delete(ref, k)
		}
		if ref["workloads"] == nil {
			ref["workloads"] = []any{}
		}
	default:
		return s, errSnapshotUnsupported
	}
	for _, key := range strings.Fields("namespace release_name chart_name working_dir container_id container_name") {
		if v := ref[key]; v != nil && kind != "ssh" {
			a, ok := v.(string)
			if !ok || strings.TrimSpace(a) == "" {
				return s, errSnapshotUnsupported
			}
			if key != "container_id" && key != "container_name" {
				ref[key] = strings.TrimSpace(a)
			}
		}
	}
	if n := ref["service_count"]; n != nil {
		v, ok := n.(json.Number)
		if !ok {
			return s, errSnapshotUnsupported
		}
		if x, e := v.Int64(); e != nil || x < 0 {
			return s, errSnapshotUnsupported
		}
	}
	for _, key := range []string{"services", "workloads", "config_files"} {
		if v := ref[key]; v != nil {
			items, ok := v.([]any)
			if !ok {
				return s, errSnapshotUnsupported
			}
			for i, it := range items {
				if key == "config_files" {
					a, ok := it.(string)
					if !ok || strings.TrimSpace(a) == "" {
						return s, errSnapshotUnsupported
					}
					if kind != "ssh" {
						items[i] = strings.TrimSpace(a)
					}
				} else if _, ok := it.(map[string]any); !ok {
					return s, errSnapshotUnsupported
				}
			}
		}
	}
	keys := strings.Fields(allowed)
	for k, v := range ref {
		if !slices.Contains(keys, k) {
			return s, errSnapshotUnsupported
		}
		if v == nil && kind != "ssh" {
			delete(ref, k)
		}
	}
	e["target_ref"] = ref
	health, err := objectField(e, "health_check")
	if err != nil {
		return s, err
	}
	delete(e, "health_check")

	s.Health, err = readinessOnlySnapshot(ctx, tx, health, str(ref["mode"]), rollback)
	if err != nil {
		return s, err
	}
	conn, err := modelRow(ctx, tx, `SELECT id,name,type,enabled,config,credential_id,secrets,description FROM deployment_environments WHERE id=?`, connID)
	if err != nil {
		return s, err
	}
	if conn["type"] != kind {
		return s, errSnapshotUnsupported
	}
	if conn["enabled"] != int64(0) && conn["enabled"] != int64(1) {
		return s, errSnapshotUnsupported
	}
	conn["enabled"] = conn["enabled"] == int64(1)
	cfg, err := objectField(conn, "config")
	if err != nil {
		return s, err
	}
	if native {
		// A queued TCP write must use verified TLS and the explicitly bound runtime credential.
		if cid, ok := conn["credential_id"].(int64); ok {
			u, err := url.Parse(str(cfg["socket"]))
			if err != nil || kind != "docker" || len(cfg) != 2 || cfg["tls_verify"] != true || u.Scheme != "tcp" || u.Hostname() == "" || u.Port() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
				return s, errSnapshotUnsupported
			}
			var typ string
			if err := tx.QueryRowContext(ctx, `SELECT type FROM credentials WHERE id=?`, cid).Scan(&typ); err != nil {
				return s, err
			}
			if typ != "docker_runtime" {
				return s, errSnapshotUnsupported
			}
		} else if !strings.HasPrefix(str(cfg["socket"]), "unix://") {
			return s, errSnapshotUnsupported
		} else if len(cfg) != 1 {
			version := strings.TrimPrefix(str(cfg["api_version"]), "v")
			if kind != "podman" || len(cfg) != 2 || !deployenv.ValidEngineAPIVersion(version) {
				return s, errSnapshotUnsupported
			}
		}
	} else if kind == "ssh" {
		cid, ok := conn["credential_id"].(int64)
		if !ok || conn["enabled"] != true {
			return s, errSnapshotUnsupported
		}
		var typ string
		if e := tx.QueryRowContext(ctx, `SELECT type FROM credentials WHERE id=?`, cid).Scan(&typ); e != nil {
			return s, e
		}
		if typ != "ssh" {
			return s, errSnapshotUnsupported
		}
	} else if kind == "portainer" {
		cid, ok := conn["credential_id"].(int64)
		if !ok || cfg["endpoint_id"] != ref["endpoint_id"] || deployenv.ValidateProbe(deployenv.Material{Kind: kind, Config: cfg, CredentialID: &cid}) != nil {
			return s, errSnapshotUnsupported
		}
		var typ string
		if e := tx.QueryRowContext(ctx, `SELECT type FROM credentials WHERE id=?`, cid).Scan(&typ); e != nil {
			return s, e
		}
		if typ != "portainer_runtime" {
			return s, errSnapshotUnsupported
		}
	} else if ref["mode"] == "kubernetes_workload" || ref["mode"] == "helm_release" && (conn["credential_id"] != nil || len(cfg) != 1 || cfg["in_cluster"] != true) {
		m := deployenv.Material{Kind: kind, Config: cfg}
		if n := conn["credential_id"]; n != nil {
			cid, ok := n.(int64)
			if !ok {
				return s, errSnapshotUnsupported
			}
			var typ string
			if e := tx.QueryRowContext(ctx, `SELECT type FROM credentials WHERE id=?`, cid).Scan(&typ); e != nil {
				return s, e
			}
			if typ != "kubernetes_runtime" {
				return s, errSnapshotUnsupported
			}
			m.CredentialID = &cid
		}
		if deployenv.ValidateProbe(m) != nil || !slices.Contains(deployenv.ConfiguredNamespaces(cfg), str(ref["namespace"])) {
			return s, errSnapshotUnsupported
		}
	} else if conn["credential_id"] != nil || len(cfg) != 1 || cfg["in_cluster"] != true {
		return s, errSnapshotUnsupported
	}
	conn["config"] = cfg
	secrets, err := objectField(conn, "secrets")
	if err != nil || len(secrets) != 0 {
		return s, errSnapshotUnsupported
	}
	conn["secrets"] = secrets
	var bindings []executorBinding
	// Legacy unbound manual requests retain an empty source identity; target admission is checked separately.
	if !(rollback && ref["mode"] == "container" && e["tracker_source_id"] == nil && e["channel_name"] == nil) {
		bindings, err = executorBindings(ctx, tx, id)
		if err != nil {
			return s, err
		}
	}
	policy := []any{}
	sources := []any{}
	for _, b := range bindings {
		if b.service.Valid {
			policy = append(policy, fields{"service": b.service.String, "tracker_source_id": b.source, "channel_name": b.channel})
		}
		var parent, rank int64
		var key, kind, raw string
		var enabled bool
		var cred *string
		if err = tx.QueryRowContext(ctx, `SELECT aggregate_tracker_id,source_rank,source_key,source_type,enabled,credential_name,source_config FROM aggregate_tracker_sources WHERE id=?`, b.source).Scan(&parent, &rank, &key, &kind, &enabled, &cred, &raw); err != nil {
			return s, err
		}
		m, err := sourceModel(b.source, parent, rank, key, kind, enabled, cred, raw)
		if err != nil {
			return s, err
		}
		sources = append(sources, m)
	}
	if selected, err := strList(s.Health["services"]); err != nil {
		return s, errSnapshotUnsupported
	} else {
		for _, name := range selected {
			if !slices.ContainsFunc(bindings, func(b executorBinding) bool { return b.service.Valid && b.service.String == name }) {
				return s, errSnapshotUnsupported
			}
		}
	}
	e["service_bindings"] = policy
	identity := legacyjson.ExecutorV1(e)
	raw, err := legacyjson.Sorted(fields{"executor": identity, "connection": conn, "sources": sources}, true)
	if err != nil {
		return s, err
	}
	sum := sha256.Sum256([]byte(raw))
	s.Identity = hex.EncodeToString(sum[:])
	s.Connection = conn
	s.Executor = e // Normalized before the write; do not reread mutable executor settings at handoff.
	s.ResourceKey = "deployment-mutations"
	if kind == "ssh" {
		var key string
		if e := tx.QueryRowContext(ctx, `SELECT runtime_key FROM ssh_compose_ownership WHERE executor_id=? AND project=? AND runtime_key IS NOT NULL`, id, ref["project"]).Scan(&key); e != nil || !configDigest.MatchString(key) {
			return s, errSSHOwner
		}
		s.ResourceKey += ":engine:" + key
	}
	return s, nil
}

var readinessDefaults = map[string]int{"readiness_timeout_seconds": 600, "readiness_interval_seconds": 5, "readiness_attempt_timeout_seconds": 10, "readiness_stable_seconds": 10}

func healthDefaults(stored fields) fields {
	out := fields{"strategy": "none", "use_default_strategy": false, "failure_policy": "mark_failed", "notify_result": false, "readiness_enabled": true, "use_system_readiness_defaults": true, "http": nil, "tcp": nil, "services": nil, "grace_period_seconds": 0, "attempt_timeout_seconds": 0, "interval_seconds": 0, "probe_window_seconds": 0}
	for key, value := range readinessDefaults {
		out[key] = value
	}
	// Legacy probe fields distinguish a disabled check from a new, empty profile.
	if _, explicit := stored["readiness_enabled"]; !explicit {
		for _, key := range strings.Fields("use_default_strategy failure_policy grace_period_seconds attempt_timeout_seconds interval_seconds probe_window_seconds services http tcp") {
			if _, ok := stored[key]; ok {
				strategy := str(stored["strategy"])
				out["readiness_enabled"] = stored["use_default_strategy"] == true || strategy != "" && strategy != "none"
				break
			}
		}
	}
	return out
}

// Never silently replace a configured health probe with the default profile.
func readinessOnlySnapshot(ctx context.Context, tx *sql.Tx, m fields, mode string, storedOnly bool) (fields, error) {
	if mode == "ssh_compose" && m["strategy"] != nil && m["strategy"] != "none" {
		return nil, errSnapshotUnsupported
	}
	manualTCP := m["strategy"] == "manual_tcp"
	manualHTTP := m["strategy"] == "manual_http"
	grouped := slices.Contains([]string{"docker_compose", "portainer_stack", "kubernetes_workload", "helm_release"}, mode)
	supported := mode == "container" || grouped
	derived := supported && (m["strategy"] == "http" || m["strategy"] == "tcp")
	tcp := manualTCP || derived && m["strategy"] == "tcp"
	http := manualHTTP || derived && m["strategy"] == "http"
	native := m["strategy"] == "helm_status" && mode == "helm_release" || m["strategy"] == "runtime_native" && supported
	active := tcp || http || native
	out := healthDefaults(m)
	for k, v := range m {
		d, ok := out[k]
		if !ok {
			return nil, errSnapshotUnsupported
		}
		switch d.(type) {
		case bool:
			if _, ok = v.(bool); !ok {
				return nil, errSnapshotUnsupported
			}
		case int:
			n, ok := v.(json.Number)
			if !ok {
				return nil, errSnapshotUnsupported
			}
			i, err := n.Int64()
			if err != nil || i < 0 || i > 86400 {
				return nil, errSnapshotUnsupported
			}
			if _, ok = readinessDefaults[k]; ok && ((i == 0 && k != "readiness_stable_seconds") || (k != "readiness_timeout_seconds" && i > 3600)) {
				return nil, errSnapshotUnsupported
			}
		case string:
			if v != d && !(active && k == "strategy" || k == "failure_policy" && v == "mark_degraded") {
				return nil, errSnapshotUnsupported
			}
		case nil:
			if grouped && mode != "helm_release" && k == "services" && v != nil {
				names, err := strList(v)
				if err != nil || len(names) < 1 || len(names) > 64 {
					return nil, errSnapshotUnsupported
				}
				normalized := make([]any, 0, len(names))
				seen := map[string]bool{}
				for _, name := range names {
					key := strings.ToLower(strings.TrimSpace(name))
					if key == "" || seen[key] {
						return nil, errSnapshotUnsupported
					}
					seen[key] = true
					normalized = append(normalized, key)
				}
				v = normalized
			} else if v != nil && !(tcp && k == "tcp" || http && k == "http") {
				return nil, errSnapshotUnsupported
			}
		}
		out[k] = v
	}
	if out["use_default_strategy"] != false && !native {
		return nil, errSnapshotUnsupported
	}
	if active {
		seconds := func(key string) int64 { n, _ := out[key].(json.Number); v, _ := n.Int64(); return v }
		legacy := seconds("attempt_timeout_seconds") != 0 || seconds("interval_seconds") != 0 || seconds("probe_window_seconds") != 0
		if out["readiness_enabled"] != true || legacy && (seconds("attempt_timeout_seconds") < 1 || seconds("interval_seconds") < 1 || seconds("probe_window_seconds") < seconds("attempt_timeout_seconds")) {
			return nil, errSnapshotUnsupported
		}
	}
	if tcp || http {
		if tcp {
			host, port, ok := readiness.TCPSettings(out["tcp"], manualTCP)
			if !ok {
				return nil, errSnapshotUnsupported
			}
			out["tcp"] = fields{"host": host, "port": port}
			if !manualTCP && host == "" {
				out["tcp"].(fields)["host"] = nil
			}
		} else {
			cfg, ok := readiness.HTTPSettings(out["http"], manualHTTP)
			if !ok {
				return nil, errSnapshotUnsupported
			}
			// Queue comparisons use canonical object keys, including on a JSON round trip.
			b, err := json.Marshal(cfg)
			if err != nil {
				return nil, err
			}
			raw := string(b)
			normalized, err := materialJSON(&raw)
			if err != nil {
				return nil, err
			}
			if !manualHTTP && cfg.Host == "" {
				normalized["host"] = nil
			}
			out["http"] = normalized
		}
	}
	if out["use_system_readiness_defaults"] == true && !storedOnly {
		for k, v := range readinessDefaults {
			var text string
			err := tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=?`, "system."+k).Scan(&text)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			if n, e := strconv.Atoi(strings.TrimSpace(text)); e == nil && n >= 0 && n <= 86400 && (n > 0 || k == "readiness_stable_seconds") {
				v = n
			}
			out[k] = v
		}
	}
	if out["readiness_enabled"] == true && (!storedOnly || out["use_system_readiness_defaults"] != true) {
		timeout, _ := strconv.Atoi(fmt.Sprint(out["readiness_timeout_seconds"]))
		stable, _ := strconv.Atoi(fmt.Sprint(out["readiness_stable_seconds"]))
		if stable >= timeout {
			return nil, errSnapshotUnsupported
		}
	}
	return out, nil
}
