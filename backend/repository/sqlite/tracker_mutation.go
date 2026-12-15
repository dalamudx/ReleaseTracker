package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	uc "github.com/dalamudx/ReleaseTracker/backend/usecase/trackermgmt"
)

// Resolve removed sources by the persisted source key, never by client-supplied IDs. Called before any writes.
func (w trackerCommands) removals(ctx context.Context, id int64, keep []string, whole bool) (string, error) {
	if keep == nil {
		keep = []string{}
	}
	keys, e := json.Marshal(keep)
	if e != nil {
		return "", e
	}
	var ids string
	if e = w.tx.QueryRowContext(ctx, `SELECT json_group_array(id) FROM aggregate_tracker_sources WHERE aggregate_tracker_id=? AND source_key NOT IN (SELECT value FROM json_each(?))`, id, string(keys)).Scan(&ids); e != nil {
		return "", e
	}
	rows, e := w.tx.QueryContext(ctx, `WITH removed(id) AS (SELECT value FROM json_each(?)) SELECT e.id,e.name FROM executors e WHERE e.tracker_source_id IN removed OR EXISTS(SELECT 1 FROM executor_service_bindings b WHERE b.executor_id=e.id AND b.tracker_source_id IN removed) OR (? AND e.tracker_name=(SELECT name FROM aggregate_trackers WHERE id=?)) ORDER BY e.id`, ids, whole, id)
	if e != nil {
		return "", e
	}
	defer rows.Close()
	var refs []uc.ExecutorRef
	for rows.Next() {
		var v uc.ExecutorRef
		if e = rows.Scan(&v.ID, &v.Name); e != nil {
			return "", e
		}
		refs = append(refs, v)
	}
	if e = rows.Err(); e != nil {
		return "", e
	}
	if len(refs) > 0 {
		return "", &uc.BoundSources{Executors: refs}
	}
	return ids, nil
}
func (w trackerCommands) removeSources(ctx context.Context, id int64, ids string) error {
	if ids == "[]" {
		return nil
	}
	tx := w.tx
	refs, e := activeTaskReferences(ctx, tx)
	if e != nil {
		return e
	}
	rows, e := tx.QueryContext(ctx, `WITH RECURSIVE affected(id) AS (SELECT t.id FROM tracker_release_history t JOIN source_release_history h ON h.id=t.primary_source_release_history_id WHERE t.aggregate_tracker_id=? AND h.tracker_source_id IN (SELECT value FROM json_each(?)) UNION SELECT t.id FROM tracker_release_history t JOIN affected a ON a.id=t.merged_into_tracker_release_history_id) SELECT t.id,t.digest FROM tracker_release_history t JOIN affected a ON a.id=t.id`, id, ids)
	if e != nil {
		return e
	}
	defer rows.Close()
	for rows.Next() {
		var hid int64
		var digest *string
		if e = rows.Scan(&hid, &digest); e != nil {
			return e
		}
		if refs.ids[hid] || digest != nil && refs.artifacts[*digest] {
			return uc.ErrHistoryInUse
		}
	}
	if e = rows.Err(); e != nil {
		return e
	}
	rows.Close()
	const gone = `(SELECT value FROM json_each(?))`
	const affected = `primary_source_release_history_id IN (SELECT id FROM source_release_history WHERE tracker_source_id IN ` + gone + `)`
	// Keep shared audit roots if another contributing source survives. Remove aliases before RESTRICT-ed runs.
	_, e = tx.ExecContext(ctx, `WITH replacements AS MATERIALIZED (SELECT t.id,(SELECT h.id FROM tracker_release_history_sources l JOIN source_release_history h ON h.id=l.source_release_history_id JOIN aggregate_tracker_sources s ON s.id=h.tracker_source_id WHERE l.tracker_release_history_id=t.id AND s.id NOT IN `+gone+` ORDER BY s.source_rank,s.id,h.id LIMIT 1) AS replacement FROM tracker_release_history t WHERE t.aggregate_tracker_id=? AND `+affected+`) UPDATE tracker_release_history SET primary_source_release_history_id=r.replacement FROM replacements r WHERE tracker_release_history.id=r.id AND r.replacement IS NOT NULL`, ids, id, ids)
	if e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, `UPDATE tracker_release_history_sources AS l SET contribution_kind='primary' WHERE EXISTS(SELECT 1 FROM tracker_release_history t WHERE t.aggregate_tracker_id=? AND t.id=l.tracker_release_history_id AND t.primary_source_release_history_id=l.source_release_history_id) AND contribution_kind!='primary'`, id); e != nil {
		return e
	}
	if _, e = tx.ExecContext(ctx, `DELETE FROM tracker_release_history WHERE aggregate_tracker_id=? AND `+affected, id, ids); e != nil {
		return e
	}
	for _, table := range []string{"source_release_aliases", "source_release_history", "aggregate_tracker_sources"} {
		col := "tracker_source_id"
		if table == "aggregate_tracker_sources" {
			col = "id"
		}
		if _, e = tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE `+col+` IN `+gone, ids); e != nil {
			return e
		}
	}
	return nil
}
func (w trackerCommands) Delete(ctx context.Context, name string) (fields, error) {
	var id int64
	e := w.tx.QueryRowContext(ctx, `SELECT id FROM aggregate_trackers WHERE name=?`, name).Scan(&id)
	if errors.Is(e, sql.ErrNoRows) {
		return nil, uc.ErrMissing
	}
	if e != nil {
		return nil, e
	}
	ids, e := w.removals(ctx, id, nil, true)
	if e != nil {
		return nil, e
	}
	if e = w.removeSources(ctx, id, ids); e != nil {
		return nil, e
	}
	for _, t := range []string{"aggregate_trackers", "trackers", "tracker_status"} {
		if _, e = w.tx.ExecContext(ctx, `DELETE FROM `+t+` WHERE name=?`, name); e != nil {
			return nil, e
		}
	}
	return fields{"name": name, "deleted": true}, nil
}
func (w trackerCommands) Save(ctx context.Context, name *string, c uc.Config) (fields, error) {
	tx := w.tx
	stamp := fetchStamp(w.now)
	var id int64
	var keys []string
	for _, s := range c.Sources {
		keys = append(keys, s.Key)
	}
	notes, e := json.Marshal(c.Notes)
	if e != nil {
		return nil, e
	}
	if name != nil && *name != c.Name {
		return nil, uc.ErrRename
	}
	e = tx.QueryRowContext(ctx, `SELECT id FROM aggregate_trackers WHERE name=?`, c.Name).Scan(&id)
	var removed = "[]"
	switch {
	case e != nil && !errors.Is(e, sql.ErrNoRows):
		return nil, e
	case name == nil && e == nil:
		return nil, uc.ErrDuplicate
	case name != nil && e != nil:
		return nil, uc.ErrMissing
	case name != nil:
		removed, e = w.removals(ctx, id, keys, false)
		if e != nil {
			return nil, e
		}
	default:
		e = tx.QueryRowContext(ctx, `INSERT INTO aggregate_trackers(name,enabled,description,changelog_policy,release_notes_config,created_at,updated_at) VALUES(?,?,?,?,?,?,?) RETURNING id`, c.Name, c.Enabled, c.Description, c.Policy, string(notes), stamp, stamp).Scan(&id)
		if e != nil {
			return nil, e
		}
	}
	var primary int64
	var runtime uc.Source
	for _, s := range c.Sources {
		if s.Credential != nil {
			var kind string
			err := tx.QueryRowContext(ctx, `SELECT type FROM credentials WHERE name=?`, *s.Credential).Scan(&kind)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			if !uc.AcceptsCredential(s.Kind, kind) {
				return nil, &uc.Invalid{Path: "credential_name", Problem: "missing or incompatible source credential"}
			}
		}
		cfg := s.Config
		if len(s.Channels) > 0 {
			cfg["release_channels"], e = json.Marshal(s.Channels)
			if e != nil {
				return nil, e
			}
		}
		raw, e := json.Marshal(cfg)
		if e != nil {
			return nil, e
		}
		created := stamp
		if s.Created != nil {
			created = *s.Created
		}
		var sid int64
		e = tx.QueryRowContext(ctx, `INSERT INTO aggregate_tracker_sources(aggregate_tracker_id,source_key,source_type,enabled,credential_name,source_config,source_rank,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(aggregate_tracker_id,source_key) DO UPDATE SET source_type=excluded.source_type,enabled=excluded.enabled,credential_name=excluded.credential_name,source_config=excluded.source_config,source_rank=excluded.source_rank,updated_at=excluded.updated_at RETURNING id`, id, s.Key, s.Kind, *s.Enabled, s.Credential, string(raw), s.Rank, created, stamp).Scan(&sid)
		if e != nil {
			return nil, e
		}
		if s.Key == c.Primary {
			primary = sid
			runtime = s
		}
	}
	if _, e = tx.ExecContext(ctx, `UPDATE aggregate_trackers SET enabled=?,description=?,changelog_policy=?,release_notes_config=?,primary_changelog_source_id=?,updated_at=? WHERE id=?`, c.Enabled, c.Description, c.Policy, string(notes), primary, stamp, id); e != nil {
		return nil, e
	}
	if e = w.removeSources(ctx, id, removed); e != nil {
		return nil, e
	}
	channels, e := json.Marshal(c.Channels)
	if e != nil {
		return nil, e
	}
	if c.Channels == nil {
		channels = []byte("[]")
	}
	if _, e = tx.ExecContext(ctx, `INSERT OR REPLACE INTO trackers(name,type,enabled,channels,interval,version_sort_mode,fetch_limit,fetch_timeout,fallback_tags,github_fetch_mode,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, c.Name, runtime.Kind, c.Enabled, string(channels), c.Interval, c.Sort, c.Limit, c.Timeout, c.Fallback, c.Mode, stamp, stamp); e != nil {
		return nil, e
	}
	if _, e = tx.ExecContext(ctx, `DELETE FROM tracker_release_history_tombstones WHERE aggregate_tracker_id=?`, id); e != nil {
		return nil, e
	}
	if removed != "[]" {
		if e = rebuildCanonical(ctx, tx, id, stamp); e != nil {
			return nil, e
		}
		if e = projectCurrentHistory(ctx, tx, id, stamp); e != nil {
			return nil, e
		}
	}
	return trackerDetail(ctx, tx, c.Name)
}
