package sqlite

import (
	"context"
	"database/sql"
	"strings"
)

type trackerPageRow struct {
	ID   int64
	Name string
}

// Count and names use the caller's same read snapshot. Search legacy JSON leaf values, not serialized keys.
func trackerPage(ctx context.Context, tx *sql.Tx, skip, limit int, search string, failed bool) ([]trackerPageRow, int, error) {
	query := ` FROM aggregate_trackers t WHERE 1=1`
	var args []any
	if needle := strings.ToLower(strings.TrimSpace(search)); needle != "" {
		query += ` AND (lower(t.name) LIKE ? OR lower(coalesce(t.description,'')) LIKE ? OR EXISTS(SELECT 1 FROM aggregate_tracker_sources s LEFT JOIN json_tree(CASE WHEN json_valid(s.source_config) THEN s.source_config ELSE '{}' END) j ON true WHERE s.aggregate_tracker_id=t.id AND (lower(s.source_key) LIKE ? OR lower(s.source_type) LIKE ? OR (j.type NOT IN ('object','array','null') AND lower(CAST(j.value AS TEXT)) LIKE ?))))`
		like := "%" + needle + "%"
		args = []any{like, like, like, like, like}
	}
	if failed {
		query += " AND " + failedTracker
	}
	var total int
	if e := tx.QueryRowContext(ctx, `SELECT count(*)`+query, args...).Scan(&total); e != nil {
		return nil, 0, e
	}
	rows, e := tx.QueryContext(ctx, `SELECT t.id,t.name`+query+` ORDER BY t.name ASC LIMIT ? OFFSET ?`, append(args, limit, skip)...)
	if e != nil {
		return nil, 0, e
	}
	defer rows.Close()
	page := []trackerPageRow{}
	for rows.Next() {
		var v trackerPageRow
		if e = rows.Scan(&v.ID, &v.Name); e != nil {
			return nil, 0, e
		}
		page = append(page, v)
	}
	return page, total, rows.Err()
}
