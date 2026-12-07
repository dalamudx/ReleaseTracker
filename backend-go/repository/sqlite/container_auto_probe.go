package sqlite

import (
	"context"
	"database/sql"
	"net/url"
	"reflect"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/healthprobe"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/runtimeprobe"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/readiness"
)

// containerAutoProbe supplements a healthy native observation. Neither the task nor
// HostIp in inspect may supply the dial host: only the bound engine connection can.
func (q *Queue) containerAutoProbe(ctx context.Context, executor, verification fields) (string, error) {
	ref, _ := executor["target_ref"].(fields)
	target, _ := verification["target"].(fields)
	members, _ := target["containers"].(fields)
	rows, _ := members["container"].([]any)
	if ref["mode"] != "container" || target["kind"] != "container" || len(rows) != 1 {
		return "", readiness.ErrObservation
	}
	row, _ := rows[0].(fields)
	load := func() (m runtimeconn.Material, err error) {
		err = q.transaction(ctx, func(tx *sql.Tx) error {
			var raw, kind string
			var conn int64
			err := tx.QueryRowContext(ctx, `SELECT target_ref,runtime_type,runtime_connection_id FROM executors WHERE id=? AND enabled=1`, executor["id"]).Scan(&raw, &kind, &conn)
			if err != nil {
				return err
			}
			saved, err := materialJSON(&raw)
			// Named container snapshots omit the lookup ID; a different live binding is not equivalent.
			if id, ok := saved["container_id"].(string); ok && id != "" && id == str(row["id"]) && str(ref["container_name"]) != "" && ref["container_id"] == nil {
				delete(saved, "container_id")
			}
			if err != nil || (kind != "docker" && kind != "podman") || kind != executor["runtime_type"] || !sameBindingJSON(conn, executor["runtime_connection_id"]) || !sameBindingJSON(saved, ref) {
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
	mode, port, err := engine.SubmittedAutoPort(ctx, ref, row)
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
	u, err := url.Parse(str(before.Config["socket"]))
	if err != nil || port < 1 {
		return "", readiness.ErrObservation
	}
	host := u.Hostname()
	if u.Scheme == "unix" {
		host = "127.0.0.1"
	}
	reason := healthprobe.TCPAttempt(ctx, host, port)
	if !unchanged() {
		return "", readiness.ErrObservation
	}
	m, p, err := engine.SubmittedAutoPort(ctx, ref, row)
	if err != nil || mode != m || port != p || !unchanged() {
		return "", readiness.ErrObservation
	}
	return reason, nil
}
