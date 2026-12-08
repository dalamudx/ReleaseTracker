package notifications

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/templates"
)

const (
	MaxAttempts  = 4
	SendingLease = 120.0
)

var (
	ReleaseRetryDelays   = []float64{30, 120, 600, 1800}
	ExecutorRetryDelays  = []float64{30, 120, 600}
	AdmissionRetryDelays = []float64{30, 120, 600, 1800}
)

type ReleaseOutboxRow struct {
	ID         int64
	NotifierID int64
	Event      string
	DedupeKey  string
	Release    string
	Attempts   int
}

type ExecutorIntentRow struct {
	ID                 int64
	RunID              int64
	FinalResult        string
	Payload            string
	NotifyHealthResult bool
	Attempts           int
}

type ExecutorOutboxRow struct {
	ID          int64
	RunID       int64
	NotifierID  int64
	Event       string
	FinalResult string
	Payload     string
	Attempts    int
}

type AdmissionEventRow struct {
	ID       int64
	PlanID   int64
	Event    string
	Payload  string
	Attempts int
}

type AdmissionOutboxRow struct {
	ID               int64
	AdmissionEventID int64
	NotifierID       int64
	Event            string
	Payload          string
	Attempts         int
}

type OutboxStore interface {
	ListNotifiers(context.Context) ([]Notifier, error)
	GetNotifier(context.Context, int64) (*Notifier, error)
	GetNotificationTemplate(context.Context, *int64) (templates.Template, error)
	SystemTimezone(context.Context) (string, error)
	SystemBaseURL(context.Context) (string, error)

	// Release outbox
	EnqueueReleaseOutbox(ctx context.Context, notifierIDs []int64, event, dedupeKey, payload string, now float64) (int, error)
	ClaimReleaseOutbox(ctx context.Context, now float64, maxAttempts int, lease float64) (*ReleaseOutboxRow, error)
	SettleReleaseOutbox(ctx context.Context, id int64, status string, availableAt float64, deliveredAt *float64) error

	// Executor intents + outbox
	RecoverExecutorSending(ctx context.Context, now float64, maxAttempts int) error
	PeekExecutorIntent(ctx context.Context, now float64) (*ExecutorIntentRow, error)
	CompleteExecutorIntent(ctx context.Context, intentID, runID int64, finalResult string, items []ExpandedOutboxItem, now float64) error
	DeferExecutorIntent(ctx context.Context, intentID int64, availableAt float64) error
	EnqueueExecutorOutbox(ctx context.Context, runID int64, finalResult string, items []ExpandedOutboxItem, now float64) error
	ClaimExecutorOutbox(ctx context.Context, now float64, maxAttempts int, lease float64) (*ExecutorOutboxRow, error)
	SettleExecutorOutbox(ctx context.Context, id int64, status string, availableAt float64, deliveredAt *float64) error

	// Admission events + outbox
	PeekAdmissionEvent(ctx context.Context, now float64) (*AdmissionEventRow, error)
	CompleteAdmissionEvent(ctx context.Context, eventID int64, eventName string, items []ExpandedOutboxItem, now float64) error
	DeferAdmissionEvent(ctx context.Context, eventID int64, attempts int, dueAt float64) error
	ClaimAdmissionOutbox(ctx context.Context, now float64, maxAttempts int, lease float64) (*AdmissionOutboxRow, error)
	SettleAdmissionOutbox(ctx context.Context, id int64, status string, availableAt float64, deliveredAt *float64) error
}

type ExpandedOutboxItem struct {
	NotifierID int64
	Event      string
	Payload    string
}

type OutboxWorker struct {
	Store     OutboxStore
	Deliverer Deliverer
	Clock     func() float64
}

func (w *OutboxWorker) now() float64 {
	if w.Clock != nil {
		return w.Clock()
	}
	return float64(time.Now().UnixNano()) / 1e9
}

func retryDelay(delays []float64, attempts int) float64 {
	idx := attempts - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(delays) {
		idx = len(delays) - 1
	}
	return delays[idx]
}

// ReleaseDedupeKey matches 1.1.19 release_notification_outbox.release_dedupe_key.
func ReleaseDedupeKey(event string, releaseID *int64, trackerName, version, artifactDigest string) string {
	digest := strings.ToLower(strings.TrimSpace(artifactDigest))
	identity := "v:" + version
	if releaseID != nil {
		identity = fmt.Sprintf("id:%d", *releaseID)
	}
	return fmt.Sprintf("%s|%s|%s|%s", trackerName, event, identity, digest)
}

func (w *OutboxWorker) EnqueueReleaseNotification(ctx context.Context, event string, releaseID *int64, rel templates.ReleasePayload) (int, error) {
	key := ReleaseDedupeKey(event, releaseID, rel.TrackerName, rel.Version, rel.ArtifactDigest)
	raw, err := json.Marshal(releaseWireJSON(releaseID, rel))
	if err != nil {
		return 0, err
	}
	return w.enqueueRelease(ctx, event, key, string(raw))
}

func (w *OutboxWorker) EnqueueSystemAlert(ctx context.Context, dedupeKey string, payload map[string]any) (int, error) {
	cp := map[string]any{"_system": true}
	for k, v := range payload {
		cp[k] = v
	}
	raw, err := json.Marshal(cp)
	if err != nil {
		return 0, err
	}
	return w.enqueueRelease(ctx, "error", "system|"+dedupeKey, string(raw))
}

func (w *OutboxWorker) enqueueRelease(ctx context.Context, event, dedupeKey, payload string) (int, error) {
	notifiers, err := w.Store.ListNotifiers(ctx)
	if err != nil {
		return 0, err
	}
	var ids []int64
	for _, n := range notifiers {
		if n.Enabled && SupportedTypes[n.Type] && slices.Contains(n.Events, event) {
			ids = append(ids, n.ID)
		}
	}
	if len(ids) == 0 {
		return 0, nil
	}
	return w.Store.EnqueueReleaseOutbox(ctx, ids, event, dedupeKey, payload, w.now())
}

func releaseWireJSON(id *int64, rel templates.ReleasePayload) map[string]any {
	m := map[string]any{
		"tracker_name":    rel.TrackerName,
		"name":            rel.Name,
		"version":         rel.Version,
		"tag_name":        rel.TagName,
		"tracker_type":    rel.TrackerType,
		"channel_name":    rel.ChannelName,
		"prerelease":      rel.Prerelease,
		"published_at":    rel.PublishedAt,
		"url":             rel.URL,
		"body":            rel.Body,
		"artifact_digest": rel.ArtifactDigest,
	}
	if id != nil {
		m["id"] = *id
	}
	return m
}

func parseReleasePayload(raw string) (any, error) {
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil, err
	}
	if sys, _ := m["_system"].(bool); sys {
		delete(m, "_system")
		return m, nil
	}
	str := func(k string) string {
		s, _ := m[k].(string)
		return s
	}
	pre, _ := m["prerelease"].(bool)
	return templates.ReleasePayload{
		TrackerName:    str("tracker_name"),
		Name:           str("name"),
		Version:        str("version"),
		TagName:        str("tag_name"),
		TrackerType:    str("tracker_type"),
		ChannelName:    str("channel_name"),
		Prerelease:     pre,
		PublishedAt:    m["published_at"],
		URL:            str("url"),
		Body:           str("body"),
		ArtifactDigest: str("artifact_digest"),
	}, nil
}

func (w *OutboxWorker) DeliverOneRelease(ctx context.Context) (bool, error) {
	row, err := w.Store.ClaimReleaseOutbox(ctx, w.now(), MaxAttempts, SendingLease)
	if err != nil || row == nil {
		return false, err
	}
	status := "pending"
	item, err := w.Store.GetNotifier(ctx, row.NotifierID)
	if err == nil {
		if item == nil || !item.Enabled || !SupportedTypes[item.Type] || !slices.Contains(item.Events, row.Event) {
			status = "discarded"
		} else {
			tz, _ := w.Store.SystemTimezone(ctx)
			tpl, tplErr := w.Store.GetNotificationTemplate(ctx, item.TemplateID)
			if tplErr == nil {
				payload, pErr := parseReleasePayload(row.Release)
				if pErr == nil {
					sendCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
					ok, sendErr := w.Deliverer.Notify(sendCtx, *item, row.Event, payload, &tpl, "", tz)
					cancel()
					if ctx.Err() != nil {
						// Leave row in 'sending' for lease reclamation / restart recovery.
						return true, ctx.Err()
					}
					if sendErr == nil && ok {
						status = "delivered"
					}
				}
			}
		}
	}
	attempts := row.Attempts + 1
	if status == "pending" && attempts >= MaxAttempts {
		status = "failed"
	}
	done := w.now()
	var deliveredAt *float64
	if status == "delivered" {
		deliveredAt = &done
	}
	if err := w.Store.SettleReleaseOutbox(ctx, row.ID, status, done+retryDelay(ReleaseRetryDelays, attempts), deliveredAt); err != nil {
		return true, err
	}
	return true, nil
}

func (w *OutboxWorker) snapshotFor(ctx context.Context, item Notifier, event string, payload map[string]any) (string, error) {
	baseURL, _ := w.Store.SystemBaseURL(ctx)
	tz, _ := w.Store.SystemTimezone(ctx)
	tpl, err := w.Store.GetNotificationTemplate(ctx, item.TemplateID)
	if err != nil {
		return "", err
	}
	detailURL := ""
	if baseURL != "" {
		detailURL = strings.TrimRight(baseURL, "/") + "/executors"
	}
	prep, err := w.Deliverer.Prepare(ctx, item, event, payload, &tpl, detailURL, tz)
	if err != nil {
		return "", err
	}
	cp := map[string]any{}
	for k, v := range payload {
		cp[k] = v
	}
	cp["_prepared_notification"] = prep
	raw, err := json.Marshal(cp)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func (w *OutboxWorker) ExpandOneExecutorIntent(ctx context.Context) (bool, error) {
	intent, err := w.Store.PeekExecutorIntent(ctx, w.now())
	if err != nil || intent == nil {
		return false, err
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(intent.Payload), &payload); err != nil {
		delay := retryDelay(ExecutorRetryDelays, intent.Attempts+1)
		_ = w.Store.DeferExecutorIntent(ctx, intent.ID, w.now()+delay)
		return true, nil
	}
	notifiers, err := w.Store.ListNotifiers(ctx)
	if err != nil {
		delay := retryDelay(ExecutorRetryDelays, intent.Attempts+1)
		_ = w.Store.DeferExecutorIntent(ctx, intent.ID, w.now()+delay)
		return true, nil
	}
	var expanded []ExpandedOutboxItem
	for _, item := range notifiers {
		ev := SelectNotificationEvent(item, payload, intent.NotifyHealthResult)
		if ev == "" {
			continue
		}
		snap, snapErr := w.snapshotFor(ctx, item, ev, payload)
		if snapErr != nil {
			delay := retryDelay(ExecutorRetryDelays, intent.Attempts+1)
			_ = w.Store.DeferExecutorIntent(ctx, intent.ID, w.now()+delay)
			return true, nil
		}
		expanded = append(expanded, ExpandedOutboxItem{
			NotifierID: item.ID,
			Event:      ev,
			Payload:    snap,
		})
	}
	if err := w.Store.CompleteExecutorIntent(ctx, intent.ID, intent.RunID, intent.FinalResult, expanded, w.now()); err != nil {
		delay := retryDelay(ExecutorRetryDelays, intent.Attempts+1)
		_ = w.Store.DeferExecutorIntent(ctx, intent.ID, w.now()+delay)
		return true, nil
	}
	return true, nil
}

func (w *OutboxWorker) DeliverOneExecutor(ctx context.Context) (bool, error) {
	row, err := w.Store.ClaimExecutorOutbox(ctx, w.now(), MaxAttempts, SendingLease)
	if err != nil || row == nil {
		return false, err
	}
	status := "pending"
	item, err := w.Store.GetNotifier(ctx, row.NotifierID)
	if err == nil {
		if item == nil || !item.Enabled || !SupportedTypes[item.Type] || !slices.Contains(item.Events, row.Event) {
			status = "discarded"
		} else {
			var payload map[string]any
			if json.Unmarshal([]byte(row.Payload), &payload) == nil {
				tz, _ := w.Store.SystemTimezone(ctx)
				var tpl *templates.Template
				if _, hasPrep := payload["_prepared_notification"]; !hasPrep {
					if loaded, tErr := w.Store.GetNotificationTemplate(ctx, item.TemplateID); tErr == nil {
						tpl = &loaded
					}
				}
				sendCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
				ok, sendErr := w.Deliverer.Notify(sendCtx, *item, row.Event, payload, tpl, "", tz)
				cancel()
				if ctx.Err() != nil {
					return true, ctx.Err()
				}
				if sendErr == nil && ok {
					status = "delivered"
				}
			}
		}
	}
	attempts := row.Attempts + 1
	if status == "pending" && attempts >= MaxAttempts {
		status = "failed"
	}
	done := w.now()
	var deliveredAt *float64
	if status == "delivered" {
		deliveredAt = &done
	}
	if err := w.Store.SettleExecutorOutbox(ctx, row.ID, status, done+retryDelay(ExecutorRetryDelays, attempts), deliveredAt); err != nil {
		return true, err
	}
	return true, nil
}

func (w *OutboxWorker) ExpandOneAdmissionEvent(ctx context.Context) (bool, error) {
	evRow, err := w.Store.PeekAdmissionEvent(ctx, w.now())
	if err != nil || evRow == nil {
		return false, err
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(evRow.Payload), &payload); err != nil {
		attempts := evRow.Attempts + 1
		_ = w.Store.DeferAdmissionEvent(ctx, evRow.ID, attempts, w.now()+retryDelay(AdmissionRetryDelays, attempts))
		return true, nil
	}
	notifiers, err := w.Store.ListNotifiers(ctx)
	if err != nil {
		attempts := evRow.Attempts + 1
		_ = w.Store.DeferAdmissionEvent(ctx, evRow.ID, attempts, w.now()+retryDelay(AdmissionRetryDelays, attempts))
		return true, nil
	}
	var expanded []ExpandedOutboxItem
	for _, item := range notifiers {
		if !item.Enabled || !SupportedTypes[item.Type] || !slices.Contains(item.Events, evRow.Event) {
			continue
		}
		snap, snapErr := w.snapshotFor(ctx, item, evRow.Event, payload)
		if snapErr != nil {
			attempts := evRow.Attempts + 1
			_ = w.Store.DeferAdmissionEvent(ctx, evRow.ID, attempts, w.now()+retryDelay(AdmissionRetryDelays, attempts))
			return true, nil
		}
		expanded = append(expanded, ExpandedOutboxItem{
			NotifierID: item.ID,
			Event:      evRow.Event,
			Payload:    snap,
		})
	}
	if err := w.Store.CompleteAdmissionEvent(ctx, evRow.ID, evRow.Event, expanded, w.now()); err != nil {
		attempts := evRow.Attempts + 1
		_ = w.Store.DeferAdmissionEvent(ctx, evRow.ID, attempts, w.now()+retryDelay(AdmissionRetryDelays, attempts))
		return true, nil
	}
	return true, nil
}

func (w *OutboxWorker) DeliverOneAdmission(ctx context.Context) (bool, error) {
	row, err := w.Store.ClaimAdmissionOutbox(ctx, w.now(), MaxAttempts, SendingLease)
	if err != nil || row == nil {
		return false, err
	}
	status := "pending"
	item, err := w.Store.GetNotifier(ctx, row.NotifierID)
	if err == nil {
		if item == nil || !item.Enabled || !SupportedTypes[item.Type] || !slices.Contains(item.Events, row.Event) {
			status = "discarded"
		} else {
			var payload map[string]any
			if json.Unmarshal([]byte(row.Payload), &payload) == nil {
				tz, _ := w.Store.SystemTimezone(ctx)
				var tpl *templates.Template
				if _, hasPrep := payload["_prepared_notification"]; !hasPrep {
					if loaded, tErr := w.Store.GetNotificationTemplate(ctx, item.TemplateID); tErr == nil {
						tpl = &loaded
					}
				}
				sendCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
				ok, sendErr := w.Deliverer.Notify(sendCtx, *item, row.Event, payload, tpl, "", tz)
				cancel()
				if ctx.Err() != nil {
					return true, ctx.Err()
				}
				if sendErr == nil && ok {
					status = "delivered"
				}
			}
		}
	}
	attempts := row.Attempts + 1
	if status == "pending" && attempts >= MaxAttempts {
		status = "failed"
	}
	done := w.now()
	var deliveredAt *float64
	if status == "delivered" {
		deliveredAt = &done
	}
	if err := w.Store.SettleAdmissionOutbox(ctx, row.ID, status, done+retryDelay(AdmissionRetryDelays, attempts), deliveredAt); err != nil {
		return true, err
	}
	return true, nil
}
