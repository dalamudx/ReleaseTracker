package sqlite

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/notifications"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/templates"
)

func scanNotifierRow(row interface{ Scan(...any) error }) (notifications.Notifier, error) {
	var n notifications.Notifier
	var eventsRaw sql.NullString
	var enabled int
	var lang sql.NullString
	var tplID sql.NullInt64
	var desc sql.NullString
	if err := row.Scan(&n.ID, &n.Name, &n.Type, &n.URL, &eventsRaw, &enabled, &desc, &n.CreatedAt, &n.UpdatedAt, &lang, &tplID); err != nil {
		return notifications.Notifier{}, err
	}
	n.Enabled = enabled != 0
	n.Language = notifications.NormalizeLanguage(lang.String)
	n.Events = []string{"new_release"}
	if eventsRaw.Valid && strings.TrimSpace(eventsRaw.String) != "" {
		var parsed []string
		if json.Unmarshal([]byte(eventsRaw.String), &parsed) == nil && parsed != nil {
			n.Events = parsed
		}
	}
	if desc.Valid {
		s := desc.String
		n.Description = &s
	}
	if tplID.Valid {
		v := tplID.Int64
		n.TemplateID = &v
	}
	return n, nil
}

const notifierCols = "id,name,type,url,events,enabled,description,created_at,updated_at,language,template_id"

func (q *Queue) ListNotifiers(ctx context.Context) ([]notifications.Notifier, error) {
	return listNotifiers(ctx, q.db.QueryContext)
}

func listNotifiers(ctx context.Context, query func(context.Context, string, ...any) (*sql.Rows, error)) ([]notifications.Notifier, error) {
	rows, err := query(ctx, "SELECT "+notifierCols+" FROM notifiers ORDER BY created_at DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []notifications.Notifier{}
	for rows.Next() {
		item, err := scanNotifierRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (q *Queue) CountNotifiers(ctx context.Context, search string) (int, error) {
	s := strings.ToLower(strings.TrimSpace(search))
	var count int
	var err error
	if s == "" {
		err = q.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM notifiers").Scan(&count)
	} else {
		like := "%" + s + "%"
		err = q.db.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM notifiers WHERE LOWER(name) LIKE ? OR LOWER(url) LIKE ? OR LOWER(COALESCE(description, '')) LIKE ?",
			like, like, like).Scan(&count)
	}
	return count, err
}

func (q *Queue) ListNotifiersPaginated(ctx context.Context, skip, limit int, search string) ([]notifications.Notifier, error) {
	s := strings.ToLower(strings.TrimSpace(search))
	var rows *sql.Rows
	var err error
	if s == "" {
		rows, err = q.db.QueryContext(ctx, "SELECT "+notifierCols+" FROM notifiers ORDER BY created_at DESC LIMIT ? OFFSET ?", limit, skip)
	} else {
		like := "%" + s + "%"
		rows, err = q.db.QueryContext(ctx,
			"SELECT "+notifierCols+" FROM notifiers WHERE LOWER(name) LIKE ? OR LOWER(url) LIKE ? OR LOWER(COALESCE(description, '')) LIKE ? ORDER BY created_at DESC LIMIT ? OFFSET ?",
			like, like, like, limit, skip)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []notifications.Notifier{}
	for rows.Next() {
		item, err := scanNotifierRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (q *Queue) GetNotifier(ctx context.Context, id int64) (*notifications.Notifier, error) {
	row := q.db.QueryRowContext(ctx, "SELECT "+notifierCols+" FROM notifiers WHERE id = ?", id)
	item, err := scanNotifierRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &item, nil
}

func encodeJSONNoEscape(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimRight(buf.String(), "\n"), nil
}

func (q *Queue) CreateNotifier(ctx context.Context, in notifications.CreateInput) (notifications.Notifier, error) {
	if _, err := q.GetNotificationTemplate(ctx, in.TemplateID); err != nil {
		return notifications.Notifier{}, err
	}
	events := in.Events
	if events == nil {
		events = []string{"new_release"}
	}
	eventsJSON, err := encodeJSONNoEscape(events)
	if err != nil {
		return notifications.Notifier{}, err
	}
	now := time.Now().UTC().Format("2006-01-02T15:04:05.000000")
	enabled := 0
	if in.Enabled {
		enabled = 1
	}
	lang := notifications.NormalizeLanguage(in.Language)
	var id int64
	err = q.transaction(ctx, func(tx *sql.Tx) error {
		var existing int64
		if err := tx.QueryRowContext(ctx, "SELECT id FROM notifiers WHERE name = ?", in.Name).Scan(&existing); err == nil {
			return fmt.Errorf("%w: Notifier '%s' already exists", notifications.ErrNameExists, in.Name)
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		res, err := tx.ExecContext(ctx,
			"INSERT INTO notifiers (name, type, url, events, enabled, language, description, created_at, updated_at, template_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
			in.Name, in.Type, in.URL, eventsJSON, enabled, lang, in.Description, now, now, in.TemplateID)
		if err != nil {
			lower := strings.ToLower(err.Error())
			if strings.Contains(lower, "notification_template_not_found") {
				return templates.ErrNotFound
			}
			if strings.Contains(lower, "unique") {
				return fmt.Errorf("%w: Notifier '%s' already exists", notifications.ErrNameExists, in.Name)
			}
			return err
		}
		id, err = res.LastInsertId()
		return err
	})
	if err != nil {
		return notifications.Notifier{}, err
	}
	item, err := q.GetNotifier(ctx, id)
	if err != nil || item == nil {
		return notifications.Notifier{}, err
	}
	return *item, nil
}

func (q *Queue) UpdateNotifier(ctx context.Context, id int64, in notifications.UpdateInput) (notifications.Notifier, error) {
	if in.HasTemplateID {
		if _, err := q.GetNotificationTemplate(ctx, in.TemplateID); err != nil {
			return notifications.Notifier{}, err
		}
	}
	now := time.Now().UTC().Format("2006-01-02T15:04:05.000000")
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		var curName string
		if err := tx.QueryRowContext(ctx, "SELECT name FROM notifiers WHERE id = ?", id).Scan(&curName); errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: Notifier with id %d not found", notifications.ErrNotFound, id)
		} else if err != nil {
			return err
		}
		if in.HasName && in.Name != curName {
			var existing int64
			if err := tx.QueryRowContext(ctx, "SELECT id FROM notifiers WHERE name = ?", in.Name).Scan(&existing); err == nil {
				return fmt.Errorf("%w: Notifier name '%s' already exists", notifications.ErrNameExists, in.Name)
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		sets := []string{"updated_at = ?"}
		args := []any{now}
		if in.HasName {
			sets = append(sets, "name = ?")
			args = append(args, in.Name)
		}
		if in.HasType {
			sets = append(sets, "type = ?")
			args = append(args, in.Type)
		}
		if in.HasURL {
			sets = append(sets, "url = ?")
			args = append(args, in.URL)
		}
		if in.HasEvents {
			evJSON, err := encodeJSONNoEscape(in.Events)
			if err != nil {
				return err
			}
			sets = append(sets, "events = ?")
			args = append(args, evJSON)
		}
		if in.HasEnabled {
			v := 0
			if in.Enabled {
				v = 1
			}
			sets = append(sets, "enabled = ?")
			args = append(args, v)
		}
		if in.HasTemplateID {
			sets = append(sets, "template_id = ?")
			args = append(args, in.TemplateID)
		}
		if in.HasLanguage {
			sets = append(sets, "language = ?")
			args = append(args, notifications.NormalizeLanguage(in.Language))
		}
		if in.HasDescription {
			sets = append(sets, "description = ?")
			args = append(args, in.Description)
		}
		args = append(args, id)
		_, err := tx.ExecContext(ctx, "UPDATE notifiers SET "+strings.Join(sets, ", ")+" WHERE id = ?", args...)
		if err != nil {
			lower := strings.ToLower(err.Error())
			if strings.Contains(lower, "notification_template_not_found") {
				return templates.ErrNotFound
			}
			if strings.Contains(lower, "unique") {
				return fmt.Errorf("%w: Notifier name '%s' already exists", notifications.ErrNameExists, in.Name)
			}
		}
		return err
	})
	if err != nil {
		return notifications.Notifier{}, err
	}
	item, err := q.GetNotifier(ctx, id)
	if err != nil {
		return notifications.Notifier{}, err
	}
	if item == nil {
		return notifications.Notifier{}, fmt.Errorf("%w: Notifier with id %d not found", notifications.ErrNotFound, id)
	}
	return *item, nil
}

func (q *Queue) DeleteNotifier(ctx context.Context, id int64) error {
	return q.transaction(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, "DELETE FROM notifiers WHERE id = ?", id)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return fmt.Errorf("%w: Notifier with id %d not found", notifications.ErrNotFound, id)
		}
		return nil
	})
}

// --- Release Notification Outbox ---

func (q *Queue) EnqueueReleaseOutbox(ctx context.Context, notifierIDs []int64, event, dedupeKey, payload string, now float64) (int, error) {
	var inserted int
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		var err error
		inserted, err = enqueueReleaseTx(ctx, tx, notifierIDs, event, dedupeKey, payload, now)
		return err
	})
	return inserted, err
}

func enqueueReleaseTx(ctx context.Context, tx *sql.Tx, notifierIDs []int64, event, dedupeKey, payload string, now float64) (int, error) {
	inserted := 0
	for _, nid := range notifierIDs {
		res, err := tx.ExecContext(ctx,
			"INSERT OR IGNORE INTO release_notification_outbox (notifier_id,event,dedupe_key,release,available_at,created_at) VALUES (?,?,?,?,?,?)",
			nid, event, dedupeKey, payload, now, now)
		if err != nil {
			return 0, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, err
		}
		inserted += int(n)
	}
	return inserted, nil
}

func (q *Queue) ClaimReleaseOutbox(ctx context.Context, now float64, maxAttempts int, lease float64) (*notifications.ReleaseOutboxRow, error) {
	var claimed *notifications.ReleaseOutboxRow
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			"UPDATE release_notification_outbox SET status=CASE WHEN attempts>=? THEN 'failed' ELSE 'pending' END WHERE status='sending' AND available_at<=?",
			maxAttempts, now); err != nil {
			return err
		}
		var r notifications.ReleaseOutboxRow
		err := tx.QueryRowContext(ctx,
			"SELECT id,notifier_id,event,dedupe_key,release,attempts FROM release_notification_outbox WHERE status='pending' AND available_at<=? ORDER BY id LIMIT 1",
			now).Scan(&r.ID, &r.NotifierID, &r.Event, &r.DedupeKey, &r.Release, &r.Attempts)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			"UPDATE release_notification_outbox SET status='sending',attempts=attempts+1,available_at=? WHERE id=?",
			now+lease, r.ID); err != nil {
			return err
		}
		claimed = &r
		return nil
	})
	return claimed, err
}

func (q *Queue) SettleReleaseOutbox(ctx context.Context, id int64, status string, availableAt float64, deliveredAt *float64) error {
	return q.transaction(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			"UPDATE release_notification_outbox SET status=?,available_at=?,delivered_at=? WHERE id=?",
			status, availableAt, deliveredAt, id)
		return err
	})
}

// --- Executor Notification Intents & Outbox ---

// WriteExecutorNotificationIntentTx persists one intent inside an existing business transaction.
// It performs no notifier lookup, no network I/O, and never commits the caller's transaction.
func WriteExecutorNotificationIntentTx(ctx context.Context, tx *sql.Tx, payload map[string]any, notifyHealthResult bool, tzName string, now float64) error {
	cp := map[string]any{}
	for k, v := range payload {
		cp[k] = v
	}
	if cp["started_at"] == nil || cp["started_at"] == "" {
		var startedRaw string
		err := tx.QueryRowContext(ctx, "SELECT started_at FROM executor_run_history WHERE id=?", cp["run_id"]).Scan(&startedRaw)
		if errors.Is(err, sql.ErrNoRows) {
			return errors.New("notification_run_missing")
		}
		if err != nil {
			return err
		}
		loc := time.UTC
		if tzName != "" {
			if loaded, lErr := time.LoadLocation(tzName); lErr == nil {
				loc = loaded
			}
		}
		var parsed time.Time
		var ok bool
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.999999", "2006-01-02T15:04:05", "2006-01-02 15:04:05"} {
			if t, pErr := time.ParseInLocation(layout, strings.TrimSpace(startedRaw), loc); pErr == nil {
				parsed, ok = t, true
				break
			}
		}
		if ok {
			cp["started_at"] = parsed.UTC().Format(time.RFC3339Nano)
		} else {
			cp["started_at"] = startedRaw
		}
	}
	safe := templates.SanitizePayload(cp)
	raw, err := encodeJSONNoEscape(safe)
	if err != nil {
		return err
	}
	notifyFlag := 0
	if notifyHealthResult {
		notifyFlag = 1
	}
	_, err = tx.ExecContext(ctx,
		"INSERT OR IGNORE INTO executor_notification_intents (run_id,final_result,payload,notify_health_result,available_at,created_at) VALUES (?,?,?,?,?,?)",
		safe["run_id"], notifications.NotificationResultKey(safe), raw, notifyFlag, now, now)
	return err
}

func (q *Queue) RecoverExecutorSending(ctx context.Context, now float64, maxAttempts int) error {
	return q.transaction(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			"UPDATE executor_notification_outbox SET status=CASE WHEN attempts >= ? THEN 'failed' ELSE 'pending' END, available_at=? WHERE status='sending'",
			maxAttempts, now)
		return err
	})
}

func (q *Queue) PeekExecutorIntent(ctx context.Context, now float64) (*notifications.ExecutorIntentRow, error) {
	var r notifications.ExecutorIntentRow
	var notifyHealth int
	err := q.db.QueryRowContext(ctx,
		"SELECT id,run_id,final_result,payload,notify_health_result,attempts FROM executor_notification_intents WHERE status='pending' AND available_at<=? ORDER BY id LIMIT 1",
		now).Scan(&r.ID, &r.RunID, &r.FinalResult, &r.Payload, &notifyHealth, &r.Attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r.NotifyHealthResult = notifyHealth != 0
	return &r, nil
}

func (q *Queue) CompleteExecutorIntent(ctx context.Context, intentID, runID int64, finalResult string, items []notifications.ExpandedOutboxItem, now float64) error {
	return q.transaction(ctx, func(tx *sql.Tx) error {
		for _, item := range items {
			if _, err := tx.ExecContext(ctx,
				"INSERT OR IGNORE INTO executor_notification_outbox (run_id,notifier_id,event,final_result,payload,available_at,created_at) VALUES (?,?,?,?,?,?,?)",
				runID, item.NotifierID, item.Event, finalResult, item.Payload, now, now); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx,
			"UPDATE executor_notification_intents SET status='expanded',expanded_at=? WHERE id=?",
			now, intentID)
		return err
	})
}

func (q *Queue) DeferExecutorIntent(ctx context.Context, intentID int64, availableAt float64) error {
	return q.transaction(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			"UPDATE executor_notification_intents SET attempts=attempts+1,available_at=? WHERE id=?",
			availableAt, intentID)
		return err
	})
}

func (q *Queue) EnqueueExecutorOutbox(ctx context.Context, runID int64, finalResult string, items []notifications.ExpandedOutboxItem, now float64) error {
	return q.transaction(ctx, func(tx *sql.Tx) error {
		for _, item := range items {
			if _, err := tx.ExecContext(ctx,
				"INSERT OR IGNORE INTO executor_notification_outbox (run_id,notifier_id,event,final_result,payload,available_at,created_at) VALUES (?,?,?,?,?,?,?)",
				runID, item.NotifierID, item.Event, finalResult, item.Payload, now, now); err != nil {
				return err
			}
		}
		return nil
	})
}

func (q *Queue) ClaimExecutorOutbox(ctx context.Context, now float64, maxAttempts int, lease float64) (*notifications.ExecutorOutboxRow, error) {
	var claimed *notifications.ExecutorOutboxRow
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			"UPDATE executor_notification_outbox SET status=CASE WHEN attempts >= ? THEN 'failed' ELSE 'pending' END WHERE status='sending' AND available_at<=?",
			maxAttempts, now); err != nil {
			return err
		}
		var r notifications.ExecutorOutboxRow
		err := tx.QueryRowContext(ctx,
			"SELECT id,run_id,notifier_id,event,final_result,payload,attempts FROM executor_notification_outbox WHERE status='pending' AND available_at<=? ORDER BY id LIMIT 1",
			now).Scan(&r.ID, &r.RunID, &r.NotifierID, &r.Event, &r.FinalResult, &r.Payload, &r.Attempts)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			"UPDATE executor_notification_outbox SET status='sending',attempts=attempts+1,available_at=? WHERE id=?",
			now+lease, r.ID); err != nil {
			return err
		}
		claimed = &r
		return nil
	})
	return claimed, err
}

func (q *Queue) SettleExecutorOutbox(ctx context.Context, id int64, status string, availableAt float64, deliveredAt *float64) error {
	return q.transaction(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			"UPDATE executor_notification_outbox SET status=?,available_at=?,delivered_at=? WHERE id=?",
			status, availableAt, deliveredAt, id)
		return err
	})
}

// --- Deployment Admission Events & Outbox ---

// WriteAdmissionEventTx persists a deployment admission event inside the caller's plan transaction.
func WriteAdmissionEventTx(ctx context.Context, tx *sql.Tx, planID int64, event string, payload map[string]any, now float64) error {
	raw, err := encodeJSONNoEscape(payload)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx,
		"INSERT OR IGNORE INTO deployment_admission_events (plan_id,event,payload,created_at,attempts,due_at) VALUES (?,?,?,?,0,?)",
		planID, event, raw, now, now)
	return err
}

func (q *Queue) PeekAdmissionEvent(ctx context.Context, now float64) (*notifications.AdmissionEventRow, error) {
	var r notifications.AdmissionEventRow
	err := q.db.QueryRowContext(ctx,
		"SELECT id,plan_id,event,payload,attempts FROM deployment_admission_events WHERE expanded_at IS NULL AND due_at<=? ORDER BY id LIMIT 1",
		now).Scan(&r.ID, &r.PlanID, &r.Event, &r.Payload, &r.Attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (q *Queue) CompleteAdmissionEvent(ctx context.Context, eventID int64, eventName string, items []notifications.ExpandedOutboxItem, now float64) error {
	return q.transaction(ctx, func(tx *sql.Tx) error {
		for _, item := range items {
			if _, err := tx.ExecContext(ctx,
				"INSERT OR IGNORE INTO deployment_admission_notification_outbox (admission_event_id,notifier_id,event,payload,status,attempts,available_at,created_at) VALUES (?,?,?,?, 'pending', 0, ?, ?)",
				eventID, item.NotifierID, eventName, item.Payload, now, now); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx,
			"UPDATE deployment_admission_events SET expanded_at=? WHERE id=?",
			now, eventID)
		return err
	})
}

func (q *Queue) DeferAdmissionEvent(ctx context.Context, eventID int64, attempts int, dueAt float64) error {
	return q.transaction(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			"UPDATE deployment_admission_events SET attempts=?,due_at=? WHERE id=?",
			attempts, dueAt, eventID)
		return err
	})
}

func (q *Queue) ClaimAdmissionOutbox(ctx context.Context, now float64, maxAttempts int, lease float64) (*notifications.AdmissionOutboxRow, error) {
	var claimed *notifications.AdmissionOutboxRow
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx,
			"UPDATE deployment_admission_notification_outbox SET status=CASE WHEN attempts>=? THEN 'failed' ELSE 'pending' END WHERE status='sending' AND available_at<=?",
			maxAttempts, now); err != nil {
			return err
		}
		var r notifications.AdmissionOutboxRow
		err := tx.QueryRowContext(ctx,
			"SELECT id,admission_event_id,notifier_id,event,payload,attempts FROM deployment_admission_notification_outbox WHERE status='pending' AND available_at<=? ORDER BY id LIMIT 1",
			now).Scan(&r.ID, &r.AdmissionEventID, &r.NotifierID, &r.Event, &r.Payload, &r.Attempts)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			"UPDATE deployment_admission_notification_outbox SET status='sending',attempts=attempts+1,available_at=? WHERE id=?",
			now+lease, r.ID); err != nil {
			return err
		}
		claimed = &r
		return nil
	})
	return claimed, err
}

func (q *Queue) SettleAdmissionOutbox(ctx context.Context, id int64, status string, availableAt float64, deliveredAt *float64) error {
	return q.transaction(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			"UPDATE deployment_admission_notification_outbox SET status=?,available_at=?,delivered_at=? WHERE id=?",
			status, availableAt, deliveredAt, id)
		return err
	})
}
