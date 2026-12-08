package sqlite

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/executormgmt"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
)

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// ResolveTask records explicit operator verification for an interrupted needs_attention deploy/recover task.
// It never claims the deployment succeeded and refuses while unresolved locked snapshots exist.
func (q *Queue) ResolveTask(ctx context.Context, taskID int64, actorUsername string) error {
	nowSec := float64(q.now().UnixMicro()) / 1e6
	nowISO := q.now().UTC().Format("2006-01-02T15:04:05")
	return q.transaction(ctx, func(tx *sql.Tx) error {
		var kind, state, payloadRaw string
		var resultRaw sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT kind, state, payload, result FROM tasks WHERE id=?`, taskID).Scan(&kind, &state, &payloadRaw, &resultRaw)
		if errors.Is(err, sql.ErrNoRows) || (kind != "deploy" && kind != "recover") || state != "needs_attention" {
			return fmt.Errorf("%w: Only interrupted deployment/recovery tasks can be resolved", executormgmt.ErrConflict)
		}
		if err != nil {
			return err
		}
		var payload map[string]any
		_ = json.Unmarshal([]byte(payloadRaw), &payload)
		var executorID int64
		if v, ok := payload["executor_id"].(float64); ok {
			executorID = int64(v)
		}
		if executorID > 0 {
			var running int
			_ = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE kind IN ('deploy','recover') AND state='running' AND owner IS NOT NULL AND json_extract(payload,'$.executor_id')=?`, executorID).Scan(&running)
			if running > 0 {
				return fmt.Errorf("%w: Executor is still running", executormgmt.ErrConflict)
			}
			var locked int
			_ = tx.QueryRowContext(ctx, `
				SELECT COUNT(*) FROM executor_snapshots s
				LEFT JOIN executor_run_history r ON r.id = s.executor_run_id
				LEFT JOIN executors e ON e.id = s.executor_id
				WHERE s.executor_id = ? AND s.locked = 1
				  AND (e.runtime_type IS NULL OR e.runtime_type = 'ssh'
				       OR r.id IS NULL OR r.status IS NULL
				       OR r.status NOT IN ('success', 'skipped')
				       OR r.finished_at IS NULL)`, executorID).Scan(&locked)
			if locked > 0 {
				return fmt.Errorf("%w: Locked snapshots require verified executor recovery first", executormgmt.ErrConflict)
			}
		}
		resultObj := map[string]any{}
		if resultRaw.Valid && strings.TrimSpace(resultRaw.String) != "" {
			_ = json.Unmarshal([]byte(resultRaw.String), &resultObj)
		}
		resultObj["manual_resolution"] = map[string]any{"actor": actorUsername, "at": nowSec}
		encoded, err := json.Marshal(resultObj)
		if err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE tasks SET state='failed', error_code='operator_reconciled', result=?, updated_at=? WHERE id=? AND state='needs_attention'`, string(encoded), nowSec, taskID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return fmt.Errorf("%w: Task state changed", executormgmt.ErrConflict)
		}
		if executorID > 0 {
			_, err = tx.ExecContext(ctx, `UPDATE executor_run_history SET status='failed', finished_at=?, message='Operator confirmed remote work stopped and state verified' WHERE executor_id=? AND status IN ('queued','running')`, nowISO, executorID)
			if err != nil {
				return err
			}
		}
		return nil
	})
}

var validWebhookProviders = map[string]bool{
	"github": true, "gitlab": true, "gitea": true, "dockerhub": true, "ghcr": true, "harbor": true, "quay": true, "generic": true,
}

func randomHexID(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// SaveRepositoryWebhook creates or updates a repository webhook with encrypted secret storage.
func (q *Queue) SaveRepositoryWebhook(ctx context.Context, hookID *string, in executormgmt.RepositoryWebhookInput, baseEndpoint string) (map[string]any, error) {
	provider := strings.ToLower(strings.TrimSpace(in.Provider))
	if !validWebhookProviders[provider] {
		return nil, fmt.Errorf("%w: unsupported webhook provider", executormgmt.ErrInvalidInput)
	}
	authMode := strings.ToLower(strings.TrimSpace(in.AuthMode))
	if authMode == "" {
		authMode = "hmac_sha256"
	}
	if in.TrackerSourceID <= 0 {
		return nil, fmt.Errorf("%w: tracker_source_id is required", executormgmt.ErrInvalidInput)
	}
	cfgMap := in.Config
	if cfgMap == nil {
		cfgMap = map[string]any{}
	}
	cfgBytes, err := json.Marshal(cfgMap)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid config", executormgmt.ErrInvalidInput)
	}
	nowSec := float64(q.now().UnixMicro()) / 1e6
	var savedID string
	err = q.transaction(ctx, func(tx *sql.Tx) error {
		var srcKey, srcCfg, trackerName string
		if err := tx.QueryRowContext(ctx, `SELECT s.source_key, s.source_config, a.name FROM aggregate_tracker_sources s JOIN aggregate_trackers a ON a.id = s.aggregate_tracker_id WHERE s.id=?`, in.TrackerSourceID).Scan(&srcKey, &srcCfg, &trackerName); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: tracker source not found", executormgmt.ErrInvalidInput)
			}
			return err
		}
		srcIdentity := trackerName + ":" + srcKey
		if hookID == nil {
			savedID = randomHexID(16)
			var encSecret string
			if in.Secret != nil && *in.Secret != "" {
				encSecret, err = q.encryptSecret(*in.Secret)
				if err != nil {
					return err
				}
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO repository_webhooks(id,tracker_source_id,provider,enabled,auth_mode,secret,config,source_identity,generation,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,1,?,?)`,
				savedID, in.TrackerSourceID, provider, boolInt(in.Enabled), authMode, encSecret, string(cfgBytes), srcIdentity, nowSec, nowSec)
			if err != nil {
				if strings.Contains(strings.ToLower(err.Error()), "unique") {
					return fmt.Errorf("%w: webhook already exists for tracker source", executormgmt.ErrInvalidInput)
				}
				return err
			}
			return nil
		}
		savedID = strings.TrimSpace(*hookID)
		var existingSecret string
		if err := tx.QueryRowContext(ctx, `SELECT secret FROM repository_webhooks WHERE id=?`, savedID).Scan(&existingSecret); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: Webhook not found", executormgmt.ErrNotFound)
			}
			return err
		}
		encSecret := existingSecret
		if in.Secret != nil && *in.Secret != "" {
			encSecret, err = q.encryptSecret(*in.Secret)
			if err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE repository_webhooks SET tracker_source_id=?,provider=?,enabled=?,auth_mode=?,secret=?,config=?,source_identity=?,generation=generation+1,updated_at=? WHERE id=?`,
			in.TrackerSourceID, provider, boolInt(in.Enabled), authMode, encSecret, string(cfgBytes), srcIdentity, nowSec, savedID)
		if err != nil {
			return err
		}
		// Void not-yet-started webhook tasks when disabled so stale receipts cannot authorize new fetches.
		if !in.Enabled {
			_, _ = tx.ExecContext(ctx, `UPDATE tasks SET state='cancelled', updated_at=? WHERE kind='fetch' AND state IN ('queued','retry_wait') AND json_extract(payload,'$.webhook_id')=?`, nowSec, savedID)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	list, err := q.ListRepositoryWebhooksPublic(ctx, baseEndpoint)
	if err != nil {
		return nil, err
	}
	for _, item := range list {
		if item["id"] == savedID {
			return item, nil
		}
	}
	return nil, fmt.Errorf("%w: Webhook not found", executormgmt.ErrNotFound)
}

// DeleteRepositoryWebhook deletes a repository webhook and voids unstarted queued webhook tasks.
func (q *Queue) DeleteRepositoryWebhook(ctx context.Context, hookID string) error {
	nowSec := float64(q.now().UnixMicro()) / 1e6
	return q.transaction(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM repository_webhooks WHERE id=?`, strings.TrimSpace(hookID))
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return fmt.Errorf("%w: Webhook not found", executormgmt.ErrNotFound)
		}
		_, _ = tx.ExecContext(ctx, `UPDATE tasks SET state='cancelled', updated_at=? WHERE kind='fetch' AND state IN ('queued','retry_wait') AND json_extract(payload,'$.webhook_id')=?`, nowSec, strings.TrimSpace(hookID))
		return nil
	})
}

// ListRepositoryWebhookDeliveries returns recent webhook deliveries for hookID.
func (q *Queue) ListRepositoryWebhookDeliveries(ctx context.Context, hookID string) ([]map[string]any, error) {
	var exists int
	if err := q.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM repository_webhooks WHERE id=?`, strings.TrimSpace(hookID)).Scan(&exists); err != nil {
		return nil, err
	}
	if exists == 0 {
		return nil, fmt.Errorf("%w: Webhook not found", executormgmt.ErrNotFound)
	}
	rows, err := q.db.QueryContext(ctx, `SELECT id,webhook_id,delivery_key,payload_hash,summary,state,reason,duplicates,received_at FROM webhook_deliveries WHERE webhook_id=? ORDER BY received_at DESC, id DESC LIMIT 100`, strings.TrimSpace(hookID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id int64
		var wid, dkey, phash, summary, state, reason string
		var dups int
		var recAt float64
		if err := rows.Scan(&id, &wid, &dkey, &phash, &summary, &state, &reason, &dups, &recAt); err != nil {
			return nil, err
		}
		sumObj := map[string]any{}
		_ = json.Unmarshal([]byte(summary), &sumObj)
		out = append(out, map[string]any{
			"id":           id,
			"webhook_id":   wid,
			"delivery_key": dkey,
			"payload_hash": phash,
			"summary":      sumObj,
			"state":        state,
			"reason":       reason,
			"duplicates":   dups,
			"received_at":  recAt,
		})
	}
	return out, rows.Err()
}

var validRuntimeTypes = map[string]bool{
	"kubernetes": true, "docker": true, "podman": true, "portainer": true, "ssh": true,
}

// GetRuntimeConnectionPublic returns public metadata for one runtime connection (never secrets).
func (q *Queue) GetRuntimeConnectionPublic(ctx context.Context, id int64) (map[string]any, error) {
	var name, typ, cfgRaw, createdAt, updatedAt string
	var enabled bool
	var desc sql.NullString
	var credID sql.NullInt64
	err := q.db.QueryRowContext(ctx, `SELECT name,type,enabled,config,description,credential_id,created_at,updated_at FROM runtime_connections WHERE id=?`, id).
		Scan(&name, &typ, &enabled, &cfgRaw, &desc, &credID, &createdAt, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: Runtime connection not found", executormgmt.ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	cfg := map[string]any{}
	_ = json.Unmarshal([]byte(cfgRaw), &cfg)
	var descOut, credOut, credName, credType any
	if desc.Valid {
		descOut = desc.String
	}
	if credID.Valid {
		credOut = credID.Int64
		var cn, ct string
		if err := q.db.QueryRowContext(ctx, `SELECT name, type FROM credentials WHERE id=?`, credID.Int64).Scan(&cn, &ct); err == nil {
			credName = cn
			credType = ct
		}
	}
	return map[string]any{
		"id":                 id,
		"name":               name,
		"type":               typ,
		"enabled":            enabled,
		"config":             cfg,
		"secrets":            map[string]any{},
		"uses_credentials":   credID.Valid,
		"has_inline_secrets": false,
		"credential_id":      credOut,
		"credential_name":    credName,
		"credential_type":    credType,
		"description":        descOut,
		"created_at":         createdAt,
		"updated_at":         updatedAt,
	}, nil
}

// CreateRuntimeConnection validates and creates a runtime connection without inline secrets.
func (q *Queue) CreateRuntimeConnection(ctx context.Context, in executormgmt.RuntimeConnectionInput) (int64, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return 0, fmt.Errorf("%w: Runtime connection name is required", executormgmt.ErrInvalidInput)
	}
	typ := strings.ToLower(strings.TrimSpace(in.Type))
	if !validRuntimeTypes[typ] {
		return 0, fmt.Errorf("%w: Invalid runtime connection type", executormgmt.ErrInvalidInput)
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	cfgMap := in.Config
	if cfgMap == nil {
		cfgMap = map[string]any{}
	}
	cfgBytes, err := json.Marshal(cfgMap)
	if err != nil {
		return 0, fmt.Errorf("%w: Invalid runtime connection config", executormgmt.ErrInvalidInput)
	}
	nowISO := q.now().UTC().Format("2006-01-02T15:04:05")
	var id int64
	err = q.transaction(ctx, func(tx *sql.Tx) error {
		if in.CredentialID != nil {
			var cnt int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM credentials WHERE id=?`, *in.CredentialID).Scan(&cnt); err != nil || cnt == 0 {
				return fmt.Errorf("%w: Referenced credential not found", executormgmt.ErrInvalidInput)
			}
		}
		var desc any
		if in.Description != nil {
			desc = *in.Description
		}
		var cred any
		if in.CredentialID != nil {
			cred = *in.CredentialID
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO runtime_connections(name,type,enabled,config,secrets,description,credential_id,created_at,updated_at) VALUES(?,?,?,?,'{}',?,?,?,?)`,
			name, typ, boolInt(enabled), string(cfgBytes), desc, cred, nowISO, nowISO)
		if err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "unique") {
				return fmt.Errorf("%w: Runtime connection name already exists", executormgmt.ErrInvalidInput)
			}
			return err
		}
		id, _ = res.LastInsertId()
		return nil
	})
	return id, err
}

// UpdateRuntimeConnection updates an existing runtime connection.
func (q *Queue) UpdateRuntimeConnection(ctx context.Context, id int64, in executormgmt.RuntimeConnectionInput) (string, error) {
	nowISO := q.now().UTC().Format("2006-01-02T15:04:05")
	var finalName string
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		var curName, curType, curCfg string
		var curEnabled bool
		var curDesc sql.NullString
		var curCred sql.NullInt64
		err := tx.QueryRowContext(ctx, `SELECT name,type,enabled,config,description,credential_id FROM runtime_connections WHERE id=?`, id).
			Scan(&curName, &curType, &curEnabled, &curCfg, &curDesc, &curCred)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: Runtime connection not found", executormgmt.ErrNotFound)
		}
		if err != nil {
			return err
		}
		finalName = curName
		if strings.TrimSpace(in.Name) != "" {
			finalName = strings.TrimSpace(in.Name)
		}
		finalType := curType
		if strings.TrimSpace(in.Type) != "" {
			finalType = strings.ToLower(strings.TrimSpace(in.Type))
		}
		if !validRuntimeTypes[finalType] {
			return fmt.Errorf("%w: Invalid runtime connection type", executormgmt.ErrInvalidInput)
		}
		finalEnabled := curEnabled
		if in.Enabled != nil {
			finalEnabled = *in.Enabled
		}
		finalCfg := curCfg
		if in.Config != nil {
			b, err := json.Marshal(in.Config)
			if err != nil {
				return fmt.Errorf("%w: Invalid config", executormgmt.ErrInvalidInput)
			}
			finalCfg = string(b)
		}
		var finalDesc any
		if in.Description != nil {
			finalDesc = *in.Description
		} else if curDesc.Valid {
			finalDesc = curDesc.String
		}
		var finalCred any
		if in.CredentialID != nil {
			var cnt int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM credentials WHERE id=?`, *in.CredentialID).Scan(&cnt); err != nil || cnt == 0 {
				return fmt.Errorf("%w: Referenced credential not found", executormgmt.ErrInvalidInput)
			}
			finalCred = *in.CredentialID
		} else if curCred.Valid {
			finalCred = curCred.Int64
		}
		_, err = tx.ExecContext(ctx, `UPDATE runtime_connections SET name=?,type=?,enabled=?,config=?,description=?,credential_id=?,updated_at=? WHERE id=?`,
			finalName, finalType, boolInt(finalEnabled), finalCfg, finalDesc, finalCred, nowISO, id)
		if err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "unique") {
				return fmt.Errorf("%w: Runtime connection name already exists", executormgmt.ErrInvalidInput)
			}
			return err
		}
		return nil
	})
	return finalName, err
}

// DeleteRuntimeConnection deletes a runtime connection if no executor or SSH proxy depends on it.
func (q *Queue) DeleteRuntimeConnection(ctx context.Context, id int64) (string, error) {
	var name string
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT name FROM runtime_connections WHERE id=?`, id).Scan(&name)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: Runtime connection not found", executormgmt.ErrNotFound)
		}
		if err != nil {
			return err
		}
		var execRefs int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM executors WHERE runtime_connection_id=?`, id).Scan(&execRefs); err != nil {
			return err
		}
		if execRefs > 0 {
			return fmt.Errorf("%w: Runtime connection is referenced by %d executor(s)", executormgmt.ErrConflict, execRefs)
		}
		var proxyRefs int
		_ = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM runtime_connections WHERE type='ssh' AND id!=? AND json_extract(config,'$.proxy_connection_id')=?`, id, id).Scan(&proxyRefs)
		if proxyRefs > 0 {
			return fmt.Errorf("%w: Runtime connection is referenced as an SSH proxy", executormgmt.ErrConflict)
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM runtime_connections WHERE id=?`, id)
		return err
	})
	return name, err
}

// MaterializeSSHProbe builds runtimeconn.Material for an inline or saved SSH test request.
func (q *Queue) MaterializeSSHProbe(ctx context.Context, raw map[string]any) (runtimeconn.Material, *runtimeconn.Material, error) {
	var connID int64 = 1
	if v, ok := raw["id"].(float64); ok && v > 0 {
		connID = int64(v)
	}
	var credID *int64
	if v, ok := raw["credential_id"].(float64); ok && v > 0 {
		c := int64(v)
		credID = &c
	}
	cfg, _ := raw["config"].(map[string]any)
	if cfg == nil {
		cfg = map[string]any{}
	}
	secrets := map[string]any{}
	if credID != nil {
		cred, err := q.GetCredential(ctx, *credID)
		if err != nil || cred == nil {
			return runtimeconn.Material{}, nil, fmt.Errorf("%w: Referenced credential not found", executormgmt.ErrInvalidInput)
		}
		for k, v := range cred.Secrets {
			secrets[k] = v
		}
	}
	mat := runtimeconn.Material{
		ID:           connID,
		Kind:         "ssh",
		CredentialID: credID,
		Config:       cfg,
		Secrets:      secrets,
	}
	var proxy *runtimeconn.Material
	if pv, ok := cfg["proxy_connection_id"].(float64); ok && pv > 0 {
		var pm runtimeconn.Material
		err := q.transaction(ctx, func(tx *sql.Tx) error {
			var e error
			pm, _, e = q.sshMaterial(ctx, tx, int64(pv))
			return e
		})
		if err != nil {
			return runtimeconn.Material{}, nil, fmt.Errorf("%w: SSH proxy connection not found", executormgmt.ErrInvalidInput)
		}
		proxy = &pm
	}
	return mat, proxy, nil
}