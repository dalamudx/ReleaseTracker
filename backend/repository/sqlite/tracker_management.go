package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend/domain/currentview"
	"maps"
	"slices"
)

func releaseNotesModel(raw string) (fields, error) {
	v := fields{"source": "release_notes", "changelog_source_key": nil, "path_template": "CHANGELOG.md", "ref_strategy": "default_branch", "ref": nil, "extraction_mode": "version_section", "version_heading_template": nil, "subheading_prefix": nil}
	err := json.Unmarshal([]byte(raw), &v)
	return v, err
}
func (p *Preview) TrackerPage(ctx context.Context, skip, limit int, search string, failed bool) (fields, error) {
	tx, e := p.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	rows, total, e := trackerPage(ctx, tx, skip, limit, search, failed)
	if e != nil {
		return nil, e
	}
	items := make([]fields, 0, len(rows))
	for _, r := range rows {
		item, e := trackerDetail(ctx, tx, r.Name)
		if e != nil {
			return nil, e
		}
		items = append(items, item)
	}
	return fields{"items": items, "total": total, "skip": skip, "limit": limit}, nil
}
func (p *Preview) TrackerDetail(ctx context.Context, name string) (fields, error) {
	tx, e := p.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	return trackerDetail(ctx, tx, name)
}
func trackerDetail(ctx context.Context, tx *sql.Tx, name string) (fields, error) {
	var id int64
	var enabled bool
	var desc, primary *string
	var raw, created, updated string
	e := tx.QueryRowContext(ctx, `SELECT a.id,a.enabled,a.description,s.source_key,a.release_notes_config,a.created_at,a.updated_at FROM aggregate_trackers a LEFT JOIN aggregate_tracker_sources s ON s.id=a.primary_changelog_source_id AND s.aggregate_tracker_id=a.id WHERE a.name=?`, name).Scan(&id, &enabled, &desc, &primary, &raw, &created, &updated)
	if e == sql.ErrNoRows {
		return nil, currentview.ErrTrackerNotFound
	}
	if e != nil {
		return nil, e
	}
	notes, e := releaseNotesModel(raw)
	if e != nil {
		return nil, e
	}
	if _, created, e = legacyTime(created); e != nil {
		return nil, e
	}
	if _, updated, e = legacyTime(updated); e != nil {
		return nil, e
	}
	out := fields{"id": id, "name": name, "enabled": enabled, "description": desc, "primary_changelog_source_key": primary, "release_notes": notes, "created_at": created, "updated_at": updated, "interval": 360, "fetch_limit": 10, "fetch_timeout": 15, "github_fetch_mode": "rest_first", "fallback_tags": false, "version_sort_mode": "published_at", "channels": []any{}}
	proj, e := (projectionReader{tx}).projection(ctx, name)
	if e != nil {
		return nil, e
	}
	gs := proj.legacy
	if gs == nil {
		gs = groups(proj.obs)
	}
	w, e := proj.winner(gs)
	if e != nil {
		return nil, e
	}
	var last any
	if w != nil {
		last = w.summary["version"]
	}
	sources := []fields{}
	kinds := map[string]bool{}
	active := 0
	rows, e := tx.QueryContext(ctx, `SELECT id,source_rank,source_key,source_type,enabled,credential_name,source_config,created_at,updated_at FROM aggregate_tracker_sources WHERE aggregate_tracker_id=? ORDER BY source_rank,id`, id)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var runtime fields
	for rows.Next() {
		var sid, rank int64
		var key, kind, cfg, start, end string
		var cred *string
		var on bool
		if e = rows.Scan(&sid, &rank, &key, &kind, &on, &cred, &cfg, &start, &end); e != nil {
			return nil, e
		}
		src, e := sourceModel(sid, id, rank, key, kind, on, cred, cfg)
		if e != nil {
			return nil, e
		}
		if _, src["created_at"], e = legacyTime(start); e != nil {
			return nil, e
		}
		if _, src["updated_at"], e = legacyTime(end); e != nil {
			return nil, e
		}
		sources = append(sources, src)
		kinds[kind] = true
		if on {
			active++
		}
		if proj.runtimeSource == sid {
			runtime = src
		}
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	rows.Close()
	if runtime != nil {
		cfg, e := fetchRuntimeConfig(ctx, tx, name, runtime)
		if e != nil {
			return nil, e
		}
		maps.Copy(out, pick(cfg, "interval fetch_limit fetch_timeout github_fetch_mode fallback_tags version_sort_mode channels"))
	}
	snapshots := proj.snapshots
	for _, src := range sources {
		if src["source_type"] != "container" {
			continue
		}
		for _, item := range src["release_channels"].([]any) {
			ch := item.(fields)
			if ch["enabled"] != true {
				continue
			}
			for _, s := range snapshots {
				if s.SourceID != src["id"] || s.Key != ch["release_channel_key"] || s.Payload == nil {
					continue
				}
				p := s.Payload
				ch["last_version"], ch["deploy_alias"] = p["tag_name"], p["tag_name"]
				ch["display_version"] = firstValue(p["logical_version"], p["version"])
				ch["digest"] = firstValue(p["artifact_digest"], p["commit_sha"])
				ch["aliases"] = p["aliases"]
				if ch["aliases"] == nil {
					ch["aliases"] = []string{}
				}
				ch["selection_state"] = s.State
				break
			}
		}
	}
	out["sources"] = sources
	var checked any
	if proj.lastCheck != nil {
		_, v, e := legacyTime(*proj.lastCheck)
		if e != nil {
			return nil, e
		}
		checked = v
	}
	status := fields{"last_check": checked, "last_version": last, "error": proj.issue, "source_count": len(sources), "enabled_source_count": active, "source_types": slices.Sorted(maps.Keys(kinds))}
	if proj.issue != nil && !fetchCode.MatchString(*proj.issue) {
		status["error"] = "fetch_failed"
	}
	if e = trackerChecks(ctx, tx, id, status); e != nil {
		return nil, e
	}
	out["status"] = status
	return out, nil
}
