package sqlite

import (
	"context"
	"database/sql"
	"net/url"
	"reflect"
	"slices"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/healthprobe"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/runtimeprobe"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/readiness"
)

// Recheck the saved binding and submitted runtime identity before trusting an application probe.
func (q *Queue) containerApplicationProbe(ctx context.Context, executor, verification fields, request healthprobe.HTTPRequest) (string, error) {
	ref, _ := executor["target_ref"].(fields)
	target, _ := verification["target"].(fields)
	members, _ := target["containers"].(fields)
	if target["kind"] != ref["mode"] || members == nil {
		return "", readiness.ErrObservation
	}
	services := []string{"container"}
	var row fields
	switch ref["mode"] {
	case "container":
		rows, _ := members["container"].([]any)
		if len(rows) != 1 {
			return "", readiness.ErrObservation
		}
		row, _ = rows[0].(fields)
	case "docker_compose":
		services = nil
		bound := map[string]bool{}
		bindings, _ := executor["service_bindings"].([]any)
		for _, v := range bindings {
			b, _ := v.(fields)
			bound[str(b["service"])] = true
		}
		profile, _ := executor["health_check"].(fields)
		requested, err := strList(profile["services"])
		if err != nil {
			return "", err
		}
		rows, _ := verification["services"].([]any)
		for _, v := range rows {
			r, _ := v.(fields)
			s := str(r["service"])
			if s == "" || !bound[s] || slices.Contains(services, s) {
				return "", readiness.ErrObservation
			}
			if len(requested) > 0 && !slices.ContainsFunc(requested, func(name string) bool { return strings.EqualFold(s, name) }) {
				continue
			}
			images, _ := members[s].([]any)
			for _, v := range images {
				c, _ := v.(fields)
				if str(r["to_version"]) == "" || r["to_version"] != c["image"] {
					return "", readiness.ErrObservation
				}
			}
			services = append(services, s)
		}
		if len(services) == 0 || len(requested) > 0 && len(services) != len(requested) {
			return "", readiness.ErrObservation
		}
	default:
		return "", readiness.ErrObservation
	}
	load := func() (m deployenv.Material, err error) {
		err = q.transaction(ctx, func(tx *sql.Tx) error {
			var raw, kind string
			var conn, id int64
			err := tx.QueryRowContext(ctx, `SELECT id,target_ref,deployment_environment_type,deployment_environment_id FROM executors WHERE id=? AND enabled=1`, executor["id"]).Scan(&id, &raw, &kind, &conn)
			if err != nil {
				return err
			}
			saved, err := materialJSON(&raw)
			if err != nil || saved == nil {
				return readiness.ErrObservation
			}
			// Named container snapshots omit the lookup ID; a different live binding is not equivalent.
			if id, ok := saved["container_id"].(string); ok && id != "" && id == str(row["id"]) && str(ref["container_name"]) != "" && ref["container_id"] == nil {
				delete(saved, "container_id")
			}
			if ref["mode"] == "docker_compose" {
				bindings, err := savedServiceBindings(ctx, tx, id)
				if err != nil || !sameBindingJSON(bindings, executor["service_bindings"]) {
					return readiness.ErrObservation
				}
				for _, key := range []string{"services", "config_files"} {
					if saved[key] == nil {
						saved[key] = []any{}
					}
				}
			}
			if err != nil || (kind != "docker" && kind != "podman") || kind != executor["deployment_environment_type"] || !sameBindingJSON(conn, executor["deployment_environment_id"]) || !sameBindingJSON(saved, ref) {
				return readiness.ErrObservation
			}
			m, err = q.runtimeMaterial(ctx, tx.QueryRowContext, conn)
			if err == nil && m.Kind != kind {
				return readiness.ErrObservation
			}
			return err
		})
		return
	}
	before, err := load()
	if err != nil {
		return "", err
	}
	engine, err := runtimeprobe.NewEngine(before)
	if err != nil {
		return "", err
	}
	defer engine.Close()
	unchanged := func() bool { after, err := load(); return err == nil && reflect.DeepEqual(before, after) }
	u, err := url.Parse(str(before.Config["socket"]))
	if err != nil {
		return "", readiness.ErrObservation
	}
	host := u.Hostname()
	if u.Scheme == "unix" {
		host = "127.0.0.1"
	}
	profile, _ := executor["health_check"].(fields)
	strategy := profile["strategy"]
	if ref["mode"] == "container" && (strategy == "http" || strategy == "tcp") {
		port := 0
		var http readiness.ManualHTTPConfig
		var ok bool
		if strategy == "http" {
			http, ok = readiness.HTTPSettings(profile["http"], false)
			if http.Port != nil {
				port = *http.Port
			}
		} else {
			_, port, ok = readiness.TCPSettings(profile["tcp"], false)
		}
		if !ok {
			return "", readiness.ErrObservation
		}
		h, p, err := engine.SubmittedEndpoint(ctx, ref, row, host, port)
		if err != nil || !unchanged() {
			return "", readiness.ErrObservation
		}
		if h == "" || p == 0 {
			return "probe_host_unresolvable", nil
		}
		var reason string
		if strategy == "tcp" {
			reason = healthprobe.TCPAttempt(ctx, h, p)
		} else {
			if request == nil {
				return "", readiness.ErrObservation
			}
			http.Host = h
			http.Port = &p
			reason = healthprobe.HTTPAttempt(ctx, http, request)
		}
		again, after, err := engine.SubmittedEndpoint(ctx, ref, row, host, port)
		if err != nil || h != again || p != after || !unchanged() {
			return "", readiness.ErrObservation
		}
		return reason, nil
	}
	mode, ports, err := engine.SubmittedAutoPorts(ctx, ref, members, services)
	if err != nil || !unchanged() {
		return "", readiness.ErrObservation
	}
	switch mode {
	case "host_unresolvable":
		return "probe_host_unresolvable", nil
	case "runtime_native_healthcheck", "runtime_native_fallback":
		return "probe_passed", nil
	case "host_port_tcp":
	default:
		return "", readiness.ErrObservation
	}
	if len(ports) == 0 {
		return "", readiness.ErrObservation
	}
	reason := "probe_passed"
	for _, port := range ports {
		r := healthprobe.TCPAttempt(ctx, host, port)
		if reason == "probe_passed" {
			reason = r
		}
	}
	if !unchanged() {
		return "", readiness.ErrObservation
	}
	m, p, err := engine.SubmittedAutoPorts(ctx, ref, members, services)
	if err != nil || mode != m || !slices.Equal(ports, p) || !unchanged() {
		return "", readiness.ErrObservation
	}
	return reason, nil
}
