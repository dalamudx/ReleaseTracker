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

	"github.com/dalamudx/ReleaseTracker/backend/domain/deployenv"
	"github.com/dalamudx/ReleaseTracker/backend/domain/executormgmt"
	"github.com/dalamudx/ReleaseTracker/backend/domain/webhook"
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
		var kind, state string
		var executorID int64
		var resultRaw sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT kind, state, COALESCE(json_extract(payload,'$.executor_id'),0), result FROM tasks WHERE id=?`, taskID).Scan(&kind, &state, &executorID, &resultRaw)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if (kind != "deploy" && kind != "recover") || state != "needs_attention" || executorID <= 0 {
			return fmt.Errorf("%w: Only interrupted deployment/recovery tasks can be resolved", executormgmt.ErrConflict)
		}
		var running int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM tasks WHERE kind IN ('deploy','recover') AND state='running' AND owner IS NOT NULL AND json_extract(payload,'$.executor_id')=?`, executorID).Scan(&running); err != nil {
			return err
		}
		if running > 0 {
			return fmt.Errorf("%w: Executor is still running", executormgmt.ErrConflict)
		}
		var locked int
		if err := tx.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM executor_snapshots s
			LEFT JOIN executor_run_history r ON r.id = s.executor_run_id
			LEFT JOIN executors e ON e.id = s.executor_id
			WHERE s.executor_id = ? AND s.locked = 1
			  AND (e.deployment_environment_type IS NULL OR e.deployment_environment_type = 'ssh'
			       OR r.id IS NULL OR r.status IS NULL
			       OR r.status NOT IN ('success', 'skipped')
			       OR r.finished_at IS NULL)`, executorID).Scan(&locked); err != nil {
			return err
		}
		if locked > 0 {
			return fmt.Errorf("%w: Locked snapshots require verified executor recovery first", executormgmt.ErrConflict)
		}
		resultObj := map[string]any{}
		if resultRaw.Valid && strings.TrimSpace(resultRaw.String) != "" {
			decoder := json.NewDecoder(strings.NewReader(resultRaw.String))
			decoder.UseNumber()
			if err := decoder.Decode(&resultObj); err != nil {
				return err
			}
			if resultObj == nil {
				resultObj = map[string]any{}
			}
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
		_, err = tx.ExecContext(ctx, `UPDATE executor_run_history SET status='failed', finished_at=?, message='Operator confirmed remote work stopped and state verified' WHERE executor_id=? AND status IN ('queued','running')`, nowISO, executorID)
		return err
	})
}

func randomHexID(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

const publicWebhookSQL = `SELECT w.id, w.tracker_source_id, a.name, s.source_key, w.provider, w.enabled, w.auth_mode,
	COALESCE(w.secret,'')!='', w.config, w.created_at, w.updated_at
	FROM repository_webhooks w
	LEFT JOIN aggregate_tracker_sources s ON s.id = w.tracker_source_id
	LEFT JOIN aggregate_trackers a ON a.id = s.aggregate_tracker_id`

func scanPublicWebhook(row interface{ Scan(...any) error }, baseEndpoint string) (map[string]any, error) {
	var id, provider, mode, raw string
	var sourceID int64
	var tracker, key *string
	var enabled, configured bool
	var created, updated float64
	if err := row.Scan(&id, &sourceID, &tracker, &key, &provider, &enabled, &mode, &configured, &raw, &created, &updated); err != nil {
		return nil, err
	}
	var cfg webhook.Config
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return nil, err
	}
	return map[string]any{
		"id": id, "tracker_source_id": sourceID, "tracker_name": stringValueOrNil(tracker), "source_key": stringValueOrNil(key),
		"provider": provider, "enabled": enabled, "auth_mode": mode, "secret_configured": configured,
		"endpoint_url": strings.TrimRight(baseEndpoint, "/") + "/api/webhooks/repository/" + id,
		"created_at":   created, "updated_at": updated,
		"release_published": cfg.Release, "workflow_success": cfg.Workflow,
		"branches": append([]string{}, cfg.Branches...), "workflows": append([]string{}, cfg.Workflows...),
		"linked_source_ids": append([]int64{}, cfg.Linked...),
	}, nil
}

// SaveRepositoryWebhook creates or updates a repository webhook with encrypted secret storage.
func (q *Queue) SaveRepositoryWebhook(ctx context.Context, hookID *string, in executormgmt.RepositoryWebhookInput, baseEndpoint string) (map[string]any, error) {
	if err := in.Validate(); err != nil {
		return nil, err
	}
	cfg, err := json.Marshal(in.Config)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	err = q.transaction(ctx, func(tx *sql.Tx) error {
		var id, secret, provider string
		if hookID != nil {
			id = strings.TrimSpace(*hookID)
			var sourceID int64
			var mode string
			err := tx.QueryRowContext(ctx, `SELECT tracker_source_id,provider,auth_mode,secret FROM repository_webhooks WHERE id=?`, id).Scan(&sourceID, &provider, &mode, &secret)
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: Webhook not found", executormgmt.ErrNotFound)
			}
			if err != nil {
				return err
			}
			if sourceID != in.TrackerSourceID {
				return fmt.Errorf("%w: A webhook cannot be moved to another source", executormgmt.ErrInvalidInput)
			}
			if in.Secret == nil && (provider != in.Provider || mode != in.AuthMode) {
				return fmt.Errorf("%w: Provide a new secret when changing authentication", executormgmt.ErrInvalidInput)
			}
		}
		if in.Secret == nil && secret == "" {
			return fmt.Errorf("%w: Secret is required", executormgmt.ErrInvalidInput)
		}
		var parent, rank int64
		var key, kind, raw string
		var cred *string
		err := tx.QueryRowContext(ctx, `SELECT aggregate_tracker_id,source_rank,source_key,source_type,credential_name,source_config FROM aggregate_tracker_sources WHERE id=?`, in.TrackerSourceID).Scan(&parent, &rank, &key, &kind, &cred, &raw)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: Tracker source not found", executormgmt.ErrInvalidInput)
		}
		if err != nil {
			return err
		}
		legacyGitea := kind == "forgejo" && provider == "gitea" && in.Provider == provider
		if kind != in.Provider && !(kind == "gitea" && in.Provider == "forgejo") && !legacyGitea {
			return fmt.Errorf("%w: Provider does not match the Git source", executormgmt.ErrInvalidInput)
		}
		for _, linked := range in.Linked {
			var valid bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM aggregate_tracker_sources WHERE id=? AND aggregate_tracker_id=? AND enabled=1 AND source_type IN ('container','helm'))`, linked, parent).Scan(&valid); err != nil {
				return err
			}
			if !valid {
				return fmt.Errorf("%w: Linked sources must be enabled container or Helm sources of this tracker", executormgmt.ErrInvalidInput)
			}
		}
		identity, err := webhookSourceIdentity(in.TrackerSourceID, parent, rank, key, kind, cred, raw)
		if err != nil {
			return err
		}
		if in.Secret != nil {
			secret, err = q.encryptSecret(*in.Secret)
			if err != nil {
				return err
			}
		}
		now := epoch(q.now())
		if hookID == nil {
			id = randomHexID(16)
			_, err = tx.ExecContext(ctx, `INSERT INTO repository_webhooks(id,tracker_source_id,provider,enabled,auth_mode,secret,config,source_identity,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?)`,
				id, in.TrackerSourceID, in.Provider, in.Enabled, in.AuthMode, secret, string(cfg), identity, now, now)
			if err != nil && strings.Contains(strings.ToLower(err.Error()), "unique") {
				return fmt.Errorf("%w: Webhook already exists for tracker source", executormgmt.ErrInvalidInput)
			}
		} else {
			_, err = tx.ExecContext(ctx, `UPDATE repository_webhooks SET provider=?,enabled=?,auth_mode=?,secret=?,config=?,source_identity=?,generation=generation+1,updated_at=? WHERE id=?`,
				in.Provider, in.Enabled, in.AuthMode, secret, string(cfg), identity, now, id)
			if err == nil {
				_, err = tx.ExecContext(ctx, `UPDATE source_refresh_requests SET state='ignored',reason='configuration_changed'
					WHERE delivery_id IN (SELECT id FROM webhook_deliveries WHERE webhook_id=?) AND state IN ('pending','deferred')`, id)
			}
			if err == nil && !in.Enabled {
				_, err = tx.ExecContext(ctx, cancelWebhookFetchSQL, now, id)
			}
		}
		if err != nil {
			return err
		}
		out, err = scanPublicWebhook(tx.QueryRowContext(ctx, publicWebhookSQL+` WHERE w.id=?`, id), baseEndpoint)
		return err
	})
	return out, err
}

const cancelWebhookFetchSQL = `UPDATE tasks SET state='cancelled', updated_at=? WHERE kind='fetch' AND state IN ('queued','retry_wait') AND json_extract(payload,'$.webhook_id')=?`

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
		_, err = tx.ExecContext(ctx, cancelWebhookFetchSQL, nowSec, strings.TrimSpace(hookID))
		return err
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
	rows, err := q.db.QueryContext(ctx, `SELECT d.id,d.summary,d.state,d.reason,d.duplicates,d.received_at,
		(SELECT json_group_array(json_object('tracker_source_id',r.tracker_source_id,'source_key',s.source_key,
			'state',r.state,'reason',r.reason,'due_at',r.due_at,'attempts',r.attempts,'source_fetch_run_id',r.source_fetch_run_id)
			ORDER BY r.tracker_source_id)
		 FROM source_refresh_requests r JOIN aggregate_tracker_sources s ON s.id=r.tracker_source_id WHERE r.delivery_id=d.id)
		FROM webhook_deliveries d WHERE d.webhook_id=? ORDER BY d.id DESC LIMIT 30`, strings.TrimSpace(hookID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id int64
		var summary, state, reason, raw string
		var duplicates int
		var received float64
		if err := rows.Scan(&id, &summary, &state, &reason, &duplicates, &received, &raw); err != nil {
			return nil, err
		}
		var event map[string]string
		if err := json.Unmarshal([]byte(summary), &event); err != nil {
			return nil, err
		}
		var requests []map[string]any
		decoder := json.NewDecoder(strings.NewReader(raw))
		decoder.UseNumber()
		if err := decoder.Decode(&requests); err != nil {
			return nil, err
		}
		if len(requests) > 0 {
			states := map[any]bool{}
			for _, request := range requests {
				states[request["state"]] = true
			}
			state = "completed"
			for _, candidate := range []string{"running", "deferred", "pending", "failed", "completed", "no_change", "ignored"} {
				if states[candidate] {
					state = candidate
					break
				}
			}
		}
		out = append(out, map[string]any{
			"id": id, "summary": event, "state": state, "reason": reason,
			"duplicates": duplicates, "received_at": received, "requests": requests,
		})
	}
	return out, rows.Err()
}

var validDeploymentEnvironmentTypes = map[string]bool{
	"kubernetes": true, "docker": true, "podman": true, "portainer": true, "ssh": true,
}

// GetDeploymentEnvironmentPublic returns public metadata for one deployment environment (never secrets).
func (q *Queue) GetDeploymentEnvironmentPublic(ctx context.Context, id int64) (map[string]any, error) {
	var name, typ, cfgRaw, createdAt, updatedAt string
	var enabled bool
	var desc sql.NullString
	var credID sql.NullInt64
	err := q.db.QueryRowContext(ctx, `SELECT name,type,enabled,config,description,credential_id,created_at,updated_at FROM deployment_environments WHERE id=?`, id).
		Scan(&name, &typ, &enabled, &cfgRaw, &desc, &credID, &createdAt, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: Deployment environment not found", executormgmt.ErrNotFound)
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

// CreateDeploymentEnvironment validates and creates a deployment environment without inline secrets.
func (q *Queue) CreateDeploymentEnvironment(ctx context.Context, in executormgmt.DeploymentEnvironmentInput) (int64, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return 0, fmt.Errorf("%w: Deployment environment name is required", executormgmt.ErrInvalidInput)
	}
	typ := strings.ToLower(strings.TrimSpace(in.Type))
	if !validDeploymentEnvironmentTypes[typ] {
		return 0, fmt.Errorf("%w: Invalid deployment environment type", executormgmt.ErrInvalidInput)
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
		return 0, fmt.Errorf("%w: Invalid deployment environment config", executormgmt.ErrInvalidInput)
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
		res, err := tx.ExecContext(ctx, `INSERT INTO deployment_environments(name,type,enabled,config,secrets,description,credential_id,created_at,updated_at) VALUES(?,?,?,?,'{}',?,?,?,?)`,
			name, typ, boolInt(enabled), string(cfgBytes), desc, cred, nowISO, nowISO)
		if err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "unique") {
				return fmt.Errorf("%w: Deployment environment name already exists", executormgmt.ErrInvalidInput)
			}
			return err
		}
		id, _ = res.LastInsertId()
		return nil
	})
	return id, err
}

// UpdateDeploymentEnvironment updates an existing deployment environment.
func (q *Queue) UpdateDeploymentEnvironment(ctx context.Context, id int64, in executormgmt.DeploymentEnvironmentInput) (string, error) {
	nowISO := q.now().UTC().Format("2006-01-02T15:04:05")
	var finalName string
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		var curName, curType, curCfg string
		var curEnabled bool
		var curDesc sql.NullString
		var curCred sql.NullInt64
		err := tx.QueryRowContext(ctx, `SELECT name,type,enabled,config,description,credential_id FROM deployment_environments WHERE id=?`, id).
			Scan(&curName, &curType, &curEnabled, &curCfg, &curDesc, &curCred)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: Deployment environment not found", executormgmt.ErrNotFound)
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
		if !validDeploymentEnvironmentTypes[finalType] {
			return fmt.Errorf("%w: Invalid deployment environment type", executormgmt.ErrInvalidInput)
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
		_, err = tx.ExecContext(ctx, `UPDATE deployment_environments SET name=?,type=?,enabled=?,config=?,description=?,credential_id=?,updated_at=? WHERE id=?`,
			finalName, finalType, boolInt(finalEnabled), finalCfg, finalDesc, finalCred, nowISO, id)
		if err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "unique") {
				return fmt.Errorf("%w: Deployment environment name already exists", executormgmt.ErrInvalidInput)
			}
			return err
		}
		return nil
	})
	return finalName, err
}

// DeleteDeploymentEnvironment deletes a deployment environment if no executor or SSH proxy depends on it.
func (q *Queue) DeleteDeploymentEnvironment(ctx context.Context, id int64) (string, error) {
	var name string
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT name FROM deployment_environments WHERE id=?`, id).Scan(&name)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: Deployment environment not found", executormgmt.ErrNotFound)
		}
		if err != nil {
			return err
		}
		var execRefs int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM executors WHERE deployment_environment_id=?`, id).Scan(&execRefs); err != nil {
			return err
		}
		if execRefs > 0 {
			return fmt.Errorf("%w: Deployment environment is referenced by %d executor(s)", executormgmt.ErrConflict, execRefs)
		}
		var proxyRefs int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM deployment_environments WHERE type='ssh' AND id!=? AND json_extract(config,'$.proxy_connection_id')=?`, id, id).Scan(&proxyRefs); err != nil {
			return err
		}
		if proxyRefs > 0 {
			return fmt.Errorf("%w: Deployment environment is referenced as an SSH proxy", executormgmt.ErrConflict)
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM deployment_environments WHERE id=?`, id)
		return err
	})
	return name, err
}

// MaterializeSSHProbe builds deployenv.Material for an inline or saved SSH test request.
func (q *Queue) MaterializeSSHProbe(ctx context.Context, raw map[string]any) (deployenv.Material, *deployenv.Material, error) {
	connID := int64(1)
	if raw["id"] != nil {
		n, _ := raw["id"].(json.Number)
		id, err := n.Int64()
		if err != nil || id <= 0 {
			return deployenv.Material{}, nil, executormgmt.ErrInvalidInput
		}
		connID = id
	}
	var credID *int64
	if raw["credential_id"] != nil {
		n, _ := raw["credential_id"].(json.Number)
		id, err := n.Int64()
		if err != nil || id <= 0 {
			return deployenv.Material{}, nil, executormgmt.ErrInvalidInput
		}
		credID = &id
	}
	cfg, _ := raw["config"].(map[string]any)
	if cfg == nil {
		cfg = map[string]any{}
	}
	secrets := map[string]any{}
	if credID != nil {
		cred, err := q.GetCredential(ctx, *credID)
		if err != nil || cred == nil || cred.Type != "ssh" {
			return deployenv.Material{}, nil, fmt.Errorf("%w: Referenced credential not found", executormgmt.ErrInvalidInput)
		}
		for k, v := range cred.Secrets {
			secrets[k] = v
		}
	}
	mat := deployenv.Material{
		ID:           connID,
		Kind:         "ssh",
		CredentialID: credID,
		Config:       cfg,
		Secrets:      secrets,
	}
	var proxy *deployenv.Material
	if cfg["proxy_connection_id"] != nil {
		n, _ := cfg["proxy_connection_id"].(json.Number)
		pv, err := n.Int64()
		if err != nil || pv <= 0 {
			return deployenv.Material{}, nil, executormgmt.ErrInvalidInput
		}
		var pm deployenv.Material
		err = q.transaction(ctx, func(tx *sql.Tx) error {
			var e error
			pm, _, e = q.sshMaterial(ctx, tx, pv)
			return e
		})
		if err != nil {
			return deployenv.Material{}, nil, fmt.Errorf("%w: SSH proxy connection not found", executormgmt.ErrInvalidInput)
		}
		proxy = &pm
	}
	return mat, proxy, nil
}
