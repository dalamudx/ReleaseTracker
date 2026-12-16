package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	w "github.com/dalamudx/ReleaseTracker/backend/domain/webhook"
	uc "github.com/dalamudx/ReleaseTracker/backend/usecase/webhook"
	"strings"
	"time"
)

func (q *Queue) RepositoryHook(ctx context.Context, id string) (uc.Hook, error) {
	h := uc.Hook{ID: id}
	var secret string
	e := q.db.QueryRowContext(ctx, `SELECT provider,auth_mode,generation,secret FROM repository_webhooks WHERE id=? AND enabled=1`, id).Scan(&h.Provider, &h.Mode, &h.Generation, &secret)
	if errors.Is(e, sql.ErrNoRows) {
		return h, uc.Missing
	}
	if e != nil {
		return h, e
	}
	if strings.HasPrefix(secret, "gAAAAA") {
		h.Secret, e = decryptFernet(secret, q.key)
	} else {
		h.Secret = []byte(secret)
	}
	return h, e
}
func (q *Queue) RecordDelivery(ctx context.Context, h uc.Hook, key, hash string, event w.Event, now time.Time) (uc.Receipt, error) {
	var out uc.Receipt
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		var config, source, kind string
		var sid, parent int64
		e := tx.QueryRowContext(ctx, `SELECT h.config,s.id,s.aggregate_tracker_id,s.source_config,s.source_type FROM repository_webhooks h JOIN aggregate_tracker_sources s ON s.id=h.tracker_source_id WHERE h.id=? AND h.generation=? AND h.enabled AND h.provider=? AND h.auth_mode=?`, h.ID, h.Generation, h.Provider, h.Mode).Scan(&config, &sid, &parent, &source, &kind)
		if errors.Is(e, sql.ErrNoRows) {
			return uc.Changed
		}
		if e != nil {
			return e
		}
		var repo struct{ Project, Repo, Instance string }
		if e = json.Unmarshal([]byte(source), &repo); e != nil {
			return e
		}
		name := repo.Repo
		if h.Provider == "gitlab" {
			name = repo.Project
		}
		if kind == "forgejo" && repo.Instance == "" {
			repo.Instance = "https://codeberg.org"
		}
		if !w.RepositoryMatches(h.Provider, repo.Instance, name, event.Repo) {
			return uc.Mismatch
		}
		var cfg w.Config
		if e = json.Unmarshal([]byte(config), &cfg); e != nil {
			return e
		}
		reason := cfg.Reason(event)
		stamp := epoch(now)
		var prior string
		e = tx.QueryRowContext(ctx, `SELECT id,payload_hash FROM webhook_deliveries WHERE webhook_id=? AND delivery_key=?`, h.ID, key).Scan(&out.ID, &prior)
		if e == nil && prior != hash {
			return uc.Conflict
		}
		if errors.Is(e, sql.ErrNoRows) {
			e = tx.QueryRowContext(ctx, `SELECT id FROM webhook_deliveries WHERE webhook_id=? AND payload_hash=? AND received_at>=? ORDER BY id DESC LIMIT 1`, h.ID, hash, stamp-30).Scan(&out.ID)
		}
		if e == nil {
			out.State = "duplicate"
			_, e = tx.ExecContext(ctx, `UPDATE webhook_deliveries SET duplicates=duplicates+1 WHERE id=?`, out.ID)
			return e
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		var pending int
		if e = tx.QueryRowContext(ctx, `SELECT count(*) FROM source_refresh_requests r JOIN webhook_deliveries d ON d.id=r.delivery_id WHERE d.webhook_id=? AND r.state IN ('pending','running','deferred')`, h.ID).Scan(&pending); e != nil {
			return e
		}
		if pending >= 1000 {
			return uc.Full
		}
		targets := []int64{sid}
		if event.Kind == "workflow" {
			targets = append(targets, cfg.Linked...)
		}
		type target struct {
			id       int64
			identity string
		}
		var active []target
		if reason == "" {
			for _, id := range targets {
				var rank int64
				var kind, key, raw string
				var cred *string
				e = tx.QueryRowContext(ctx, `SELECT s.source_rank,s.source_type,s.source_key,s.source_config,s.credential_name FROM aggregate_tracker_sources s JOIN aggregate_trackers a ON a.id=s.aggregate_tracker_id WHERE s.id=? AND a.id=? AND s.enabled AND a.enabled`, id, parent).Scan(&rank, &kind, &key, &raw, &cred)
				if errors.Is(e, sql.ErrNoRows) {
					continue
				}
				if e != nil {
					return e
				}
				identity, e := webhookSourceIdentity(id, parent, rank, key, kind, cred, raw)
				if e != nil {
					return e
				}
				active = append(active, target{id, identity})
			}
			if len(active) == 0 {
				reason = "source_disabled"
			}
		}
		out.State = "queued"
		if reason != "" {
			out.State = "ignored"
		}
		out.Reason = &reason
		summary, e := json.Marshal(event.Summary())
		if e != nil {
			return e
		}
		e = tx.QueryRowContext(ctx, `INSERT INTO webhook_deliveries(webhook_id,delivery_key,payload_hash,summary,state,reason,received_at) VALUES(?,CASE WHEN ? LIKE 'body:%' THEN ?||':'||lower(hex(randomblob(8))) ELSE ? END,?,?,?,?,?) RETURNING id`, h.ID, key, key, key, hash, string(summary), out.State, reason, stamp).Scan(&out.ID)
		if e != nil {
			return e
		}
		for _, t := range active {
			if _, e = tx.ExecContext(ctx, `INSERT INTO source_refresh_requests(delivery_id,tracker_source_id,webhook_generation,source_identity,due_at) VALUES(?,?,?,?,?)`, out.ID, t.id, h.Generation, t.identity, stamp+5); e != nil {
				return e
			}
		}
		return nil
	})
	if err != nil {
		return uc.Receipt{}, err
	}
	return out, nil
}
