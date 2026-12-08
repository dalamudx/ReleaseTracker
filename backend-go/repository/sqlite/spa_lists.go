package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
)

// ListRuntimeConnectionsPage returns paginated public runtime connection metadata (never secrets).
func (q *Queue) ListRuntimeConnectionsPage(ctx context.Context, skip, limit int, search string) (map[string]any, error) {
	if skip < 0 {
		skip = 0
	}
	if limit < 1 {
		limit = 20
	}
	if limit > 1000 {
		limit = 1000
	}
	where := ""
	var args []any
	if needle := strings.ToLower(strings.TrimSpace(search)); needle != "" {
		where = " WHERE lower(name) LIKE ? OR lower(type) LIKE ? OR lower(coalesce(description,'')) LIKE ?"
		like := "%" + needle + "%"
		args = append(args, like, like, like)
	}
	var total int
	if err := q.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM runtime_connections"+where, args...).Scan(&total); err != nil {
		return nil, err
	}
	rows, err := q.db.QueryContext(ctx,
		"SELECT id,name,type,enabled,config,description,credential_id,created_at,updated_at FROM runtime_connections"+where+" ORDER BY name ASC, id ASC LIMIT ? OFFSET ?",
		append(args, limit, skip)...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id int64
		var name, typ, cfgRaw, createdAt, updatedAt string
		var enabled bool
		var desc sql.NullString
		var credID sql.NullInt64
		if err := rows.Scan(&id, &name, &typ, &enabled, &cfgRaw, &desc, &credID, &createdAt, &updatedAt); err != nil {
			return nil, err
		}
		cfg := map[string]any{}
		_ = json.Unmarshal([]byte(cfgRaw), &cfg)
		var descOut any
		if desc.Valid {
			descOut = desc.String
		}
		var credOut any
		if credID.Valid {
			credOut = credID.Int64
		}
		items = append(items, map[string]any{
			"id":            id,
			"name":          name,
			"type":          typ,
			"enabled":       enabled,
			"config":        cfg,
			"description":   descOut,
			"credential_id": credOut,
			"created_at":    createdAt,
			"updated_at":    updatedAt,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return map[string]any{"items": items, "total": total, "skip": skip, "limit": limit}, nil
}

// ListRepositoryWebhooksPublic returns configured repository webhooks without exposing secrets.
func (q *Queue) ListRepositoryWebhooksPublic(ctx context.Context, baseEndpoint string) ([]map[string]any, error) {
	rows, err := q.db.QueryContext(ctx, `
		SELECT w.id, w.tracker_source_id, a.name, s.source_key, w.provider, w.enabled, w.auth_mode,
		       CASE WHEN COALESCE(w.secret,'')!='' THEN 1 ELSE 0 END, w.config, w.created_at, w.updated_at
		FROM repository_webhooks w
		LEFT JOIN aggregate_tracker_sources s ON s.id = w.tracker_source_id
		LEFT JOIN aggregate_trackers a ON a.id = s.aggregate_tracker_id
		ORDER BY w.created_at DESC, w.id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, provider, authMode, cfgRaw string
		var sourceID int64
		var trackerName, sourceKey sql.NullString
		var enabled, secretConfigured bool
		var createdAt, updatedAt float64
		if err := rows.Scan(&id, &sourceID, &trackerName, &sourceKey, &provider, &enabled, &authMode, &secretConfigured, &cfgRaw, &createdAt, &updatedAt); err != nil {
			return nil, err
		}
		item := map[string]any{}
		_ = json.Unmarshal([]byte(cfgRaw), &item)
		item["id"] = id
		item["tracker_source_id"] = sourceID
		if trackerName.Valid {
			item["tracker_name"] = trackerName.String
		} else {
			item["tracker_name"] = nil
		}
		if sourceKey.Valid {
			item["source_key"] = sourceKey.String
		} else {
			item["source_key"] = nil
		}
		item["provider"] = provider
		item["enabled"] = enabled
		item["auth_mode"] = authMode
		item["secret_configured"] = secretConfigured
		item["endpoint_url"] = strings.TrimRight(baseEndpoint, "/") + "/api/webhooks/repository/" + id
		item["created_at"] = createdAt
		item["updated_at"] = updatedAt
		out = append(out, item)
	}
	return out, rows.Err()
}

// ListGlobalReleasesPage returns paginated global release history for /api/releases.
func (q *Queue) ListGlobalReleasesPage(ctx context.Context, skip, limit int, tracker, search string) (map[string]any, error) {
	if skip < 0 {
		skip = 0
	}
	if limit < 1 {
		limit = 20
	}
	if limit > 1000 {
		limit = 1000
	}
	conds := []string{"h.merged_into_tracker_release_history_id IS NULL"}
	var args []any
	if t := strings.TrimSpace(tracker); t != "" {
		conds = append(conds, "a.name = ?")
		args = append(args, t)
	}
	if s := strings.ToLower(strings.TrimSpace(search)); s != "" {
		conds = append(conds, "(lower(a.name) LIKE ? OR lower(coalesce(h.version,'')) LIKE ? OR lower(coalesce(s.tag_name,'')) LIKE ?)")
		like := "%" + s + "%"
		args = append(args, like, like, like)
	}
	where := " WHERE " + strings.Join(conds, " AND ")
	var total int
	if err := q.db.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM tracker_release_history h
		JOIN aggregate_trackers a ON a.id = h.aggregate_tracker_id
		LEFT JOIN source_release_history s ON s.id = h.primary_source_release_history_id
	`+where, args...).Scan(&total); err != nil {
		return nil, err
	}
	rows, err := q.db.QueryContext(ctx, `
		SELECT h.id, a.name, h.version, coalesce(s.tag_name, h.version), coalesce(s.name, h.version),
		       coalesce(s.url,''), s.published_at, h.digest, h.created_at
		FROM tracker_release_history h
		JOIN aggregate_trackers a ON a.id = h.aggregate_tracker_id
		LEFT JOIN source_release_history s ON s.id = h.primary_source_release_history_id
	`+where+` ORDER BY coalesce(s.published_at, h.created_at) DESC, h.id DESC LIMIT ? OFFSET ?`, append(args, limit, skip)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id int64
		var trackerName, version, tagName, name, itemURL, createdAt string
		var publishedAt, digest sql.NullString
		if err := rows.Scan(&id, &trackerName, &version, &tagName, &name, &itemURL, &publishedAt, &digest, &createdAt); err != nil {
			return nil, err
		}
		var pubOut, digOut any
		if publishedAt.Valid {
			pubOut = publishedAt.String
		}
		if digest.Valid && digest.String != "" {
			digOut = digest.String
		}
		items = append(items, map[string]any{
			"id":           id,
			"tracker_name": trackerName,
			"version":      version,
			"tag_name":     tagName,
			"name":         name,
			"url":          itemURL,
			"published_at": pubOut,
			"digest":       digOut,
			"created_at":   createdAt,
		})
	}
	return map[string]any{"items": items, "total": total, "skip": skip, "limit": limit}, rows.Err()
}

// ExecutorRuntimeAndMode returns an executor's runtime_type and target_ref.mode for runtime dispatch.
func (q *Queue) ExecutorRuntimeAndMode(ctx context.Context, executorID int64) (string, string, error) {
	var rtType, targetRef string
	if err := q.db.QueryRowContext(ctx, `SELECT runtime_type, COALESCE(target_ref, '{}') FROM executors WHERE id=?`, executorID).Scan(&rtType, &targetRef); err != nil {
		return "", "", err
	}
	var ref map[string]any
	_ = json.Unmarshal([]byte(targetRef), &ref)
	mode, _ := ref["mode"].(string)
	return strings.TrimSpace(rtType), strings.TrimSpace(mode), nil
}
