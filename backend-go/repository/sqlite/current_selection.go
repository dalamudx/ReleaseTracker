package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/channelrule"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
)

// snapshotRow is internal: config hashes, stored payload and inventory are not public DTO fields.
type snapshotRow struct {
	SourceID                            int64
	Key, Name, State, Revision, Updated string
	Reason                              *string
	SourceKey, SourceType               string
	Enabled                             bool
	Payload                             map[string]any
	InventoryStale                      bool
}

func channelColumns(raw string, id int64) ([]channelColumn, error) {
	var cfg struct {
		Channels []json.RawMessage `json:"release_channels"`
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return nil, err
	}
	var cols []channelColumn
	for _, v := range cfg.Channels {
		c := channelColumn{Enabled: true, Source: id}
		if err := json.Unmarshal(v, &c); err != nil {
			return nil, err
		}
		c.Key = strings.TrimSpace(c.Key)
		if c.Key != "" {
			var err error
			c.rules, err = channelrule.Compile(c.Include, c.Exclude)
			if err != nil && !errors.As(err, &c.ruleErr) {
				return nil, err
			}
			cols = append(cols, c)
		}
	}
	return cols, nil
}

// The hash is over the normalized TrackerSource model, not the JSON text on disk.
func sourceHash(id, tracker, rank int64, key, kind string, enabled bool, credential *string, raw string) (string, error) {
	m, err := sourceModel(id, tracker, rank, key, kind, enabled, credential, raw)
	if err != nil {
		return "", err
	}
	return selection.Hash(m)
}
func sourceModel(id, tracker, rank int64, key, kind string, enabled bool, credential *string, raw string) (fields, error) {
	var cfg map[string]any
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil || cfg == nil {
		return nil, errors.New("invalid source config")
	}
	channels := []any{}
	if value, ok := cfg["release_channels"]; ok {
		var valid bool
		channels, valid = value.([]any)
		if !valid {
			return nil, errors.New("invalid release channels")
		}
		delete(cfg, "release_channels")
	}
	if err := normalizeSourceChannels(channels); err != nil {
		return nil, err
	}
	if kind == "container" {
		for _, k := range []string{"published_at_mode", "metadata_credential_name", "version_format"} {
			delete(cfg, k)
		}
	}
	var cred any
	if credential != nil {
		cred = strings.TrimSpace(*credential)
	}
	return fields{"aggregate_tracker_id": tracker, "id": id, "source_key": strings.TrimSpace(key), "source_type": kind, "enabled": enabled, "credential_name": cred, "source_config": cfg, "source_rank": rank, "release_channels": channels}, nil
}

func normalizeSourceChannels(channels []any) error {
	for _, raw := range channels {
		c, ok := raw.(map[string]any)
		if !ok {
			return errors.New("invalid release channel")
		}
		k, ok := c["release_channel_key"].(string)
		if !ok || strings.TrimSpace(k) == "" {
			return errors.New("invalid channel key")
		}
		c["release_channel_key"] = strings.TrimSpace(k)
		if _, ok := c["enabled"]; !ok {
			c["enabled"] = true
		}
		for _, p := range []string{"include_pattern", "exclude_pattern"} {
			if pattern, ok := c[p].(string); ok {
				c[p] = channelrule.Normalize(pattern)
			} else if c[p] != nil {
				return errors.New("invalid channel pattern")
			} else {
				c[p] = nil
			}
		}
		if _, ok := c["type"]; !ok {
			c["type"] = nil
		}
	}
	return nil
}

// readSelections does not discard an observation when its write evidence has expired.
func (p *Preview) readSelections(ctx context.Context, trackerID int64) ([]snapshotRow, error) {
	return loadSelections(ctx, trackerID, p.db.QueryContext)
}

func loadSelections(ctx context.Context, trackerID int64, query func(context.Context, string, ...any) (*sql.Rows, error)) ([]snapshotRow, error) {
	rows, err := query(ctx, `SELECT c.tracker_source_id,c.channel_key,c.channel_name,c.state,c.reason,c.revision,c.updated_at,c.inventory_revision,c.config_hash,c.release_payload,i.updated_at,i.origin,s.aggregate_tracker_id,s.source_key,s.source_type,s.enabled,s.credential_name,s.source_rank,s.source_config,
 CASE WHEN i.origin='bootstrap' AND s.source_type='container' AND c.state='ready' THEN coalesce((SELECT a.alias=json_extract(c.release_payload,'$.tag_name') AND h.digest!='' AND h.digest=coalesce(nullif(json_extract(c.release_payload,'$.artifact_digest'),''),json_extract(c.release_payload,'$.commit_sha'))
 FROM source_release_aliases a JOIN source_release_history h ON h.id=a.source_release_history_id AND h.tracker_source_id=a.tracker_source_id WHERE a.tracker_source_id=c.tracker_source_id AND a.normalized_alias=(SELECT k.normalized_alias FROM source_release_aliases k WHERE k.tracker_source_id=c.tracker_source_id AND k.alias=json_extract(c.release_payload,'$.tag_name') LIMIT 1) ORDER BY a.last_observed_at DESC,a.id DESC LIMIT 1),0) ELSE 1 END
 FROM tracker_channel_selections c JOIN aggregate_tracker_sources s ON s.id=c.tracker_source_id LEFT JOIN source_inventory_scans i ON i.tracker_source_id=c.tracker_source_id WHERE c.aggregate_tracker_id=? ORDER BY c.tracker_source_id,c.channel_key`, trackerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []snapshotRow{}
	var previousID int64
	var columns []channelColumn
	var hash string
	for rows.Next() {
		var r snapshotRow
		var evidence selection.Snapshot
		var payload, inventory, origin, credential *string
		var pointerValid bool
		var parent, rank int64
		var cfg string
		if err = rows.Scan(&r.SourceID, &r.Key, &r.Name, &evidence.State, &evidence.Reason, &evidence.Revision, &r.Updated, &evidence.Inventory, &evidence.ConfigHash, &payload, &inventory, &origin, &parent, &r.SourceKey, &r.SourceType, &r.Enabled, &credential, &rank, &cfg, &pointerValid); err != nil {
			return nil, err
		}
		if parent != trackerID {
			return nil, errors.New("selection tracker mismatch")
		}
		if len(result) == 0 || previousID != r.SourceID {
			hash, err = sourceHash(r.SourceID, parent, rank, r.SourceKey, r.SourceType, r.Enabled, credential, cfg)
			if err != nil {
				return nil, err
			}
			columns, err = channelColumns(cfg, r.SourceID)
			if err != nil {
				return nil, err
			}
			previousID = r.SourceID
		}
		if payload != nil && *payload != "" {
			if err = json.Unmarshal([]byte(*payload), &r.Payload); err != nil || r.Payload == nil {
				return nil, errors.New("invalid selection payload")
			}
		}
		evidence.Key = r.Key
		r.Revision = evidence.Revision
		var generation string
		if origin != nil {
			generation = *origin
		}
		r.InventoryStale = inventory == nil || evidence.Inventory != *inventory
		r.State, r.Reason, err = evidence.Status(hash, inventory, generation, r.Payload)
		if err != nil {
			return nil, err
		}
		if !pointerValid && r.State == "ready" {
			reason := "awaiting_check"
			r.State, r.Reason = "pending", &reason
		}
		for _, c := range columns {
			if c.Key != r.Key {
				continue
			}
			if c.ruleErr != nil {
				reason := c.ruleErr.Reason()
				r.State, r.Reason = "pending", &reason
			}
			break
		}
		result = append(result, r)
	}
	return result, rows.Err()
}
