package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend/domain/trackermgmt"
)

// ListDeploymentEnvironmentsPage returns paginated public deployment environment metadata (never secrets).
func (q *Queue) ListDeploymentEnvironmentsPage(ctx context.Context, skip, limit int, search string) (map[string]any, error) {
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
	if err := q.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM deployment_environments"+where, args...).Scan(&total); err != nil {
		return nil, err
	}
	rows, err := q.db.QueryContext(ctx,
		"SELECT id,name,type,enabled,config,description,credential_id,created_at,updated_at FROM deployment_environments"+where+" ORDER BY name ASC, id ASC LIMIT ? OFFSET ?",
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
	rows, err := q.db.QueryContext(ctx, publicWebhookSQL+` ORDER BY w.created_at DESC, w.id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		item, err := scanPublicWebhook(rows, baseEndpoint)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// ListGlobalReleasesPage returns paginated global release history for /api/releases.
func (q *Queue) ListGlobalReleasesPage(ctx context.Context, f trackermgmt.HistoryFilter) (fields, error) {
	tx, err := q.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	r := projectionReader{tx}
	skip, limit := max(0, f.Skip), max(1, min(100, f.Limit))
	query := historyFrom + ` JOIN aggregate_trackers a ON a.id=t.aggregate_tracker_id WHERE t.merged_into_tracker_release_history_id IS NULL`
	var args []any
	if f.Tracker != "" {
		query += ` AND a.name=?`
		args = append(args, f.Tracker)
	}
	if f.SourceType != "" {
		query += ` AND h.source_type=?`
		args = append(args, f.SourceType)
	}
	if f.Prerelease != nil {
		query += ` AND h.prerelease=?`
		args = append(args, *f.Prerelease)
	}
	if needle := strings.ToLower(strings.TrimSpace(f.Search)); needle != "" {
		query += ` AND (lower(a.name) LIKE ? OR lower(t.identity_key) LIKE ? OR lower(coalesce(nullif(h.version,''),t.version)) LIKE ?
			OR lower(h.name) LIKE ? OR lower(h.tag_name) LIKE ? OR lower(t.digest) LIKE ? OR lower(h.commit_sha) LIKE ?)`
		like := "%" + needle + "%"
		args = append(args, like, like, like, like, like, like, like)
	}
	const order = ` ORDER BY t.created_at DESC,t.id DESC`
	var channels map[string][]historyChannel
	var total int
	if f.Channel == nil && !f.Recent {
		if err := tx.QueryRowContext(ctx, `SELECT count(*)`+query, args...).Scan(&total); err != nil {
			return nil, err
		}
		query += order + ` LIMIT ? OFFSET ?`
		args = append(args, limit, skip)
	} else {
		var selected *historyChannel
		if f.Channel != nil {
			channels, err = r.historyChannels(ctx, f.Tracker)
			if err != nil {
				return nil, err
			}
			for _, col := range channels[f.Tracker] {
				if col.Key == *f.Channel {
					selected = &col
					break
				}
			}
			if selected == nil {
				return nil, trackermgmt.ErrChannelNotFound
			}
		}
		// Apply the same local timestamp and channel rules before pagination as on the dashboard.
		now := q.now()
		rows, err := tx.QueryContext(ctx, `SELECT t.id,h.tag_name,h.prerelease,t.created_at`+query+order, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		ids := []int64{}
		for rows.Next() {
			var id int64
			var tag string
			var pre bool
			var created string
			if err := rows.Scan(&id, &tag, &pre, &created); err != nil {
				return nil, err
			}
			if f.Recent && !recentlyCollected(created, now) {
				continue
			}
			ok := true
			if selected != nil {
				ok, err = aliasMatches(selected.channelColumn, selected.kind, tag, pre)
				if err != nil {
					return nil, err
				}
			}
			if ok {
				if total >= skip && len(ids) < limit {
					ids = append(ids, id)
				}
				total++
			}
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		encoded, err := json.Marshal(ids)
		if err != nil {
			return nil, err
		}
		query += ` AND t.id IN (SELECT value FROM json_each(?))` + order
		args = append(args, string(encoded))
	}
	items, err := r.readFields(ctx, `SELECT a.name AS tracker_name,`+historyColumns+query, args...)
	if err != nil {
		return nil, err
	}
	if channels == nil && len(items) > 0 {
		names := make([]string, len(items))
		for i, item := range items {
			names[i] = str(item["tracker_name"])
		}
		channels, err = r.historyChannels(ctx, names...)
		if err != nil {
			return nil, err
		}
	}
	for _, item := range items {
		name := str(item["tracker_name"])
		pre := item["prerelease"] == int64(1)
		item["prerelease"] = pre
		item["channel_type"] = nil
		stored := str(item["channel_name"])
		for _, c := range channels[name] {
			if stored != "" {
				if stored != c.Name && stored != c.Key {
					continue
				}
			} else {
				ok, err := aliasMatches(c.channelColumn, c.kind, str(item["tag_name"]), pre)
				if err != nil {
					return nil, err
				}
				if !ok {
					continue
				}
				item["channel_name"] = c.Name
			}
			item["channel_type"] = c.Type
			break
		}
		setHistoryPrimarySource(item)
	}
	return fields{"items": items, "total": total, "skip": skip, "limit": limit}, nil
}

// ExecutorEnvironmentTypeAndMode returns an executor's deployment_environment_type and target_ref.mode for runtime dispatch.
func (q *Queue) ExecutorEnvironmentTypeAndMode(ctx context.Context, executorID int64) (string, string, error) {
	var envType, targetRef string
	if err := q.db.QueryRowContext(ctx, `SELECT deployment_environment_type, COALESCE(target_ref, '{}') FROM executors WHERE id=?`, executorID).Scan(&envType, &targetRef); err != nil {
		return "", "", err
	}
	var ref map[string]any
	_ = json.Unmarshal([]byte(targetRef), &ref)
	mode, _ := ref["mode"].(string)
	return strings.TrimSpace(envType), strings.TrimSpace(mode), nil
}
