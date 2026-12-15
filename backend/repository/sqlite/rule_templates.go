package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/dalamudx/ReleaseTracker/backend/usecase/ruletemplates"
	msqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

func (q *Queue) ListRuleTemplates(ctx context.Context) ([]ruletemplates.Template, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT id,name,description,include_pattern,exclude_pattern,samples FROM rule_templates ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []ruletemplates.Template{}
	for rows.Next() {
		var t ruletemplates.Template
		var samples string
		if err := rows.Scan(&t.ID, &t.Name, &t.Description, &t.Include, &t.Exclude, &samples); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(samples), &t.Samples); err != nil {
			return nil, err
		}
		items = append(items, t)
	}
	return items, rows.Err()
}

func (q *Queue) SaveRuleTemplate(ctx context.Context, t ruletemplates.Template) (ruletemplates.Template, error) {
	samples, err := json.Marshal(t.Samples)
	if err != nil {
		return ruletemplates.Template{}, err
	}
	args := []any{t.Name, t.Description, t.Include, t.Exclude, string(samples)}
	query := `INSERT INTO rule_templates(name,description,include_pattern,exclude_pattern,samples) VALUES(?,?,?,?,?) RETURNING id`
	if t.ID != 0 {
		query = `UPDATE rule_templates SET name=?,description=?,include_pattern=?,exclude_pattern=?,samples=? WHERE id=? RETURNING id`
		args = append(args, t.ID)
	}
	err = q.db.QueryRowContext(ctx, query, args...).Scan(&t.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return ruletemplates.Template{}, ruletemplates.ErrNotFound
	}
	if e, ok := errors.AsType[*msqlite.Error](err); ok && e.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE {
		return ruletemplates.Template{}, ruletemplates.ErrNameExists
	}
	return t, err
}

func (q *Queue) DeleteRuleTemplate(ctx context.Context, id int64) error {
	err := q.db.QueryRowContext(ctx, `DELETE FROM rule_templates WHERE id=? RETURNING id`, id).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ruletemplates.ErrNotFound
	}
	return err
}
