package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/templates"
)

func scanTemplateRow(row interface{ Scan(...any) error }, withRefs bool) (templates.Template, error) {
	var t templates.Template
	var id int64
	var transRaw string
	var updated sql.NullString
	var refs int
	var err error
	if withRefs {
		err = row.Scan(&id, &t.Name, &t.Title, &t.Body, &transRaw, &t.Revision, &updated, &refs)
	} else {
		err = row.Scan(&id, &t.Name, &t.Title, &t.Body, &transRaw, &t.Revision, &updated)
	}
	if err != nil {
		return templates.Template{}, err
	}
	t.ID = &id
	t.Translations = map[string]map[string]string{}
	if transRaw != "" {
		_ = json.Unmarshal([]byte(transRaw), &t.Translations)
	}
	if updated.Valid && updated.String != "" {
		s := updated.String
		t.UpdatedAt = &s
	}
	if withRefs {
		r := refs
		t.ReferencesCount = &r
	}
	return t, nil
}

func (q *Queue) ListNotificationTemplates(ctx context.Context) ([]templates.Template, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT t.id,t.name,t.title,t.body,t.translations,t.revision,t.updated_at,(SELECT COUNT(*) FROM notifiers n WHERE n.template_id=t.id) AS references_count FROM notification_templates t ORDER BY t.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []templates.Template{}
	for rows.Next() {
		item, err := scanTemplateRow(rows, true)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (q *Queue) GetNotificationTemplate(ctx context.Context, id *int64) (templates.Template, error) {
	if id == nil {
		return templates.Builtin(), nil
	}
	if *id <= 0 {
		return templates.Template{}, templates.ErrNotFound
	}
	row := q.db.QueryRowContext(ctx, `SELECT id,name,title,body,translations,revision,updated_at FROM notification_templates WHERE id=?`, *id)
	item, err := scanTemplateRow(row, false)
	if errors.Is(err, sql.ErrNoRows) {
		return templates.Template{}, templates.ErrNotFound
	}
	return item, err
}

func (q *Queue) SaveNotificationTemplate(ctx context.Context, data templates.Template, id *int64) (templates.Template, error) {
	var transBuf bytes.Buffer
	enc := json.NewEncoder(&transBuf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(data.Translations); err != nil {
		return templates.Template{}, err
	}
	transJSON := strings.TrimRight(transBuf.String(), "\n")
	now := time.Now().UTC().Format("2006-01-02T15:04:05.000000+00:00")
	var savedID int64
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		if id == nil {
			res, err := tx.ExecContext(ctx, `INSERT INTO notification_templates(name,title,body,translations,updated_at) VALUES(?,?,?,?,?)`,
				data.Name, data.Title, data.Body, transJSON, now)
			if err != nil {
				if strings.Contains(strings.ToLower(err.Error()), "unique") || strings.Contains(strings.ToLower(err.Error()), "constraint") {
					return templates.ErrNameExists
				}
				return err
			}
			savedID, err = res.LastInsertId()
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE notification_templates SET name=?,title=?,body=?,translations=?,updated_at=?,revision=revision+1 WHERE id=? AND revision=?`,
			data.Name, data.Title, data.Body, transJSON, now, *id, data.Revision)
		if err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "unique") || strings.Contains(strings.ToLower(err.Error()), "constraint") {
				return templates.ErrNameExists
			}
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return templates.ErrConflict
		}
		savedID = *id
		return nil
	})
	if err != nil {
		return templates.Template{}, err
	}
	return q.GetNotificationTemplate(ctx, &savedID)
}

func (q *Queue) DeleteNotificationTemplate(ctx context.Context, id int64) error {
	return q.transaction(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM notification_templates WHERE id=?`, id)
		if err != nil {
			lower := strings.ToLower(err.Error())
			if strings.Contains(lower, "notification_template_in_use") || strings.Contains(lower, "foreign key") || strings.Contains(lower, "constraint") {
				return templates.ErrInUse
			}
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return templates.ErrNotFound
		}
		return nil
	})
}

func (q *Queue) SystemTimezone(ctx context.Context) (string, error) {
	v, err := q.SettingValue(ctx, "system.timezone")
	if err != nil || strings.TrimSpace(v) == "" {
		return "UTC", err
	}
	return strings.TrimSpace(v), nil
}
