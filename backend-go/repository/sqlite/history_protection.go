package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

type taskReferences struct {
	ids       map[int64]bool
	artifacts map[string]bool
}

// Read in the pruning transaction. An unreadable active task aborts cleanup; never log its payload.
func activeTaskReferences(ctx context.Context, tx *sql.Tx) (taskReferences, error) {
	out := taskReferences{map[int64]bool{}, map[string]bool{}}
	rs, err := tx.QueryContext(ctx, `SELECT payload,result FROM tasks WHERE kind IN ('deploy','recover') AND state NOT IN ('succeeded','no_change','skipped','failed','cancelled','superseded')`)
	if err != nil {
		return taskReferences{}, err
	}
	defer rs.Close()
	for rs.Next() {
		var payload string
		var result *string
		if err = rs.Scan(&payload, &result); err != nil {
			return taskReferences{}, err
		}
		for _, raw := range []*string{&payload, result} {
			if raw == nil {
				continue
			}
			if !json.Valid([]byte(*raw)) {
				return taskReferences{}, errors.New("invalid active task retention evidence")
			}
			var v any
			d := json.NewDecoder(strings.NewReader(*raw))
			d.UseNumber()
			if err = d.Decode(&v); err != nil {
				return taskReferences{}, errors.New("invalid active task retention evidence")
			}
			out.visit(v, "")
		}
	}
	return out, rs.Err()
}
func (r taskReferences) visit(v any, key string) {
	switch x := v.(type) {
	case map[string]any:
		for k, v := range x {
			r.visit(v, k)
		}
	case []any:
		for _, v := range x {
			r.visit(v, key)
		}
	case json.Number:
		if key == "tracker_release_history_id" {
			if id, e := x.Int64(); e == nil {
				r.ids[id] = true
			}
		}
	case bool:
		// Python treats booleans as integers; keep a legacy reference rather than deleting it.
		if key == "tracker_release_history_id" {
			var id int64
			if x {
				id = 1
			}
			r.ids[id] = true
		}
	case string:
		r.artifacts[x] = true
		if strings.Contains(x, "@sha256:") {
			_, digest, _ := strings.Cut(x, "@")
			r.artifacts[digest] = true
		}
	}
}

// The caller owns the transaction across reference reads, quota selection and deletion.
func pruneMergedHistory(ctx context.Context, tx *sql.Tx, tracker int64, refs taskReferences) (deleted, protected int, err error) {
	if refs.ids == nil || refs.artifacts == nil {
		return 0, 0, errors.New("missing active task retention evidence")
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,digest,merged_into_tracker_release_history_id FROM tracker_release_history WHERE aggregate_tracker_id=? AND merged_into_tracker_release_history_id IS NOT NULL`, tracker)
	if err != nil {
		return 0, 0, err
	}
	defer rows.Close()
	parents := map[int64]int64{}
	keep := map[int64]bool{}
	var pending []int64
	for rows.Next() {
		var id, parent int64
		var digest *string
		if err = rows.Scan(&id, &digest, &parent); err != nil {
			return 0, 0, err
		}
		parents[id] = parent
		if refs.ids[id] || digest != nil && refs.artifacts[*digest] {
			keep[id] = true
			pending = append(pending, id)
		}
	}
	if err = rows.Err(); err != nil {
		return 0, 0, err
	}
	rows.Close()
	for len(pending) > 0 {
		id := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		p := parents[id]
		if _, merged := parents[p]; merged && !keep[p] {
			keep[p] = true
			pending = append(pending, p)
		}
	}
	var remove []int64
	for id := range parents {
		if !keep[id] {
			remove = append(remove, id)
		}
	}
	if len(remove) == 0 {
		return 0, len(keep), nil
	}
	ids, err := json.Marshal(remove)
	if err != nil {
		return 0, 0, err
	}
	for _, q := range []string{`DELETE FROM tracker_current_releases WHERE tracker_release_history_id IN (SELECT value FROM json_each(?))`, `DELETE FROM tracker_release_history_sources WHERE tracker_release_history_id IN (SELECT value FROM json_each(?))`, `DELETE FROM tracker_release_history WHERE id IN (SELECT value FROM json_each(?))`} {
		if _, err = tx.ExecContext(ctx, q, string(ids)); err != nil {
			return 0, 0, err
		}
	}
	return len(remove), len(keep), nil
}
