package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/executormgmt"
	"strings"
)

func (p *Preview) ExecutorHistory(ctx context.Context, executor int64, skip, limit int, status, search string) (fields, error) {
	tx, e := p.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	var exists bool
	if e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM executors WHERE id=?)`, executor).Scan(&exists); e != nil {
		return nil, e
	}
	if !exists {
		return nil, executormgmt.ErrNotFound
	}
	where := ` WHERE executor_id=?`
	args := []any{executor}
	if status != "" {
		where += ` AND status=?`
		args = append(args, status)
	}
	if search != "" {
		where += ` AND (COALESCE(from_version,'') LIKE ? OR COALESCE(to_version,'') LIKE ? OR COALESCE(message,'') LIKE ?)`
		term := "%" + search + "%"
		args = append(args, term, term, term)
	}
	var total int64
	if e = tx.QueryRowContext(ctx, `SELECT count(*) FROM executor_run_history`+where, args...).Scan(&total); e != nil {
		return nil, e
	}
	items, e := executorHistoryItems(ctx, tx, where, append(args, limit, skip)...)
	if e != nil {
		return nil, e
	}
	return fields{"items": items, "total": total, "skip": skip, "limit": limit}, nil
}

func executorHistoryItems(ctx context.Context, tx *sql.Tx, where string, args ...any) ([]fields, error) {
	rows, e := tx.QueryContext(ctx, `SELECT id,executor_id,started_at,finished_at,status,from_version,to_version,message,diagnostics,created_at FROM executor_run_history`+where+` ORDER BY started_at DESC,id DESC LIMIT ? OFFSET ?`, args...)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	items := []fields{}
	for rows.Next() {
		var id, owner int64
		var started, state, created string
		var finished, from, to, message, raw *string
		if e = rows.Scan(&id, &owner, &started, &finished, &state, &from, &to, &message, &raw, &created); e != nil {
			return nil, e
		}
		if _, started, e = legacyTime(started); e != nil {
			return nil, e
		}
		if _, created, e = legacyTime(created); e != nil {
			return nil, e
		}
		if finished != nil {
			_, v, err := legacyTime(*finished)
			if err != nil {
				return nil, err
			}
			finished = &v
		}
		diagnostics := fields{}
		if raw != nil && json.Valid([]byte(*raw)) {
			decoder := json.NewDecoder(strings.NewReader(*raw))
			decoder.UseNumber()
			if e = decoder.Decode(&diagnostics); e != nil {
				return nil, e
			}
		}
		items = append(items, fields{"id": id, "executor_id": owner, "started_at": started, "finished_at": finished, "status": state, "from_version": from, "to_version": to, "message": message, "diagnostics": diagnostics, "created_at": created})
	}
	if e = rows.Err(); e != nil {
		return nil, e
	}
	return items, nil
}
