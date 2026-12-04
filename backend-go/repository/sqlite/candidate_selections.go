package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/channelrule"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/version"
)

// Refresh only the source selected by the caller, within its publication transaction.
func refreshSourceSelections(ctx context.Context, tx *sql.Tx, id int64, selectedAt string) error {
	var parent, rank int64
	var name, key, kind, raw, stamp, origin string
	var cred *string
	err := tx.QueryRowContext(ctx, `SELECT a.id,a.name,s.source_key,s.source_type,s.source_rank,s.credential_name,s.source_config,coalesce(i.updated_at,''),coalesce(i.origin,'') FROM aggregate_tracker_sources s JOIN aggregate_trackers a ON a.id=s.aggregate_tracker_id LEFT JOIN source_inventory_scans i ON i.tracker_source_id=s.id WHERE s.id=? AND a.enabled=1 AND s.enabled=1`, id).Scan(&parent, &name, &key, &kind, &rank, &cred, &raw, &stamp, &origin)
	if err != nil {
		return err
	}
	if origin == "" {
		if err := bootstrapInventory(ctx, tx, id, kind, selectedAt); err != nil {
			return err
		}
		origin, stamp = "bootstrap", selectedAt
	}
	if origin == "bootstrap" && kind == "container" {
		if err := confirmBootstrapPointers(ctx, tx, id); err != nil {
			return err
		}
	}
	hash, err := sourceHash(id, parent, rank, key, kind, true, cred, raw)
	if err != nil {
		return err
	}
	var cfg struct {
		Channels []json.RawMessage `json:"release_channels"`
	}
	if err = json.Unmarshal([]byte(raw), &cfg); err != nil {
		return err
	}
	cols := []channelColumn{}
	if len(cfg.Channels) == 0 {
		c := channelColumn{Enabled: true, Key: "default", Name: "stable"}
		if kind != "container" {
			v := "release"
			c.Type = &v
		}
		cols = append(cols, c)
	} else {
		for _, data := range cfg.Channels {
			c := channelColumn{Enabled: true}
			if err = json.Unmarshal(data, &c); err != nil {
				return err
			}
			c.Key = strings.TrimSpace(c.Key)
			if c.Enabled {
				cols = append(cols, c)
			}
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT payload,confirmed FROM source_current_candidates WHERE tracker_source_id=? AND listed=1 ORDER BY tag_name`, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	var candidates []selection.Candidate
	var payloads []string
	for rows.Next() {
		var payload string
		var confirmed bool
		if err = rows.Scan(&payload, &confirmed); err != nil {
			return err
		}
		var v selection.Candidate
		if json.Unmarshal([]byte(payload), &v) != nil || v.Tag == "" || v.Kind != kind {
			return errors.New("invalid_candidate")
		}
		v.Confirmed = &confirmed
		candidates = append(candidates, v)
		payloads = append(payloads, payload)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	rows.Close()
	oldRows, err := tx.QueryContext(ctx, `SELECT channel_key,release_payload FROM tracker_channel_selections WHERE tracker_source_id=? AND release_payload IS NOT NULL`, id)
	if err != nil {
		return err
	}
	defer oldRows.Close()
	prior := map[string]string{}
	for oldRows.Next() {
		var k, v string
		if err = oldRows.Scan(&k, &v); err != nil {
			return err
		}
		prior[k] = v
	}
	if err = oldRows.Err(); err != nil {
		return err
	}
	oldRows.Close()
	if _, err = tx.ExecContext(ctx, `DELETE FROM tracker_channel_selections WHERE tracker_source_id=?`, id); err != nil {
		return err
	}
	for _, col := range cols {
		typ := ""
		if col.Type != nil {
			typ = *col.Type
		}

		d, e := selection.Decide(candidates, kind, typ, col.Include, col.Exclude, origin == "bootstrap")
		var m fields
		var encoded *string
		if e != nil {
			var invalid *channelrule.Error
			if !errors.As(e, &invalid) {
				return e
			}
			d = selection.Decision{State: "pending", Reason: invalid.Reason(), Winner: -1}
			if prev := prior[col.Key]; prev != "" {
				if err = json.Unmarshal([]byte(prev), &m); err != nil {
					return err
				}
				encoded = &prev
			}
		}
		if d.Winner >= 0 {
			c := candidates[d.Winner]
			var previous fields
			if prev := prior[col.Key]; prev != "" {
				if err = json.Unmarshal([]byte(prev), &previous); err != nil {
					return err
				}
			}
			if prev := prior[col.Key]; prev != "" && d.State == "pending" {
				m = previous
				encoded = &prev
			} else {
				if err = json.Unmarshal([]byte(payloads[d.Winner]), &m); err != nil {
					return err
				}
				m["candidate_confirmed"] = *c.Confirmed
				m["aliases"] = d.Aliases
				m["selection_source_id"] = id
				m["tracker_name"] = name
				m["channel_name"] = col.Name
				if kind == "container" && version.PinnedAlias(col.Include) == "" {
					m["version"] = c.Tag
				}
				actual := str(m["version"])
				var display string
				if kind == "container" {
					identity, err := auditHistoryKey(kind, c)
					if err != nil {
						return err
					}
					e := tx.QueryRowContext(ctx, `SELECT h.version FROM source_release_history s JOIN tracker_release_history h ON h.aggregate_tracker_id=? AND (h.primary_source_release_history_id=s.id OR EXISTS(SELECT 1 FROM tracker_release_history_sources x WHERE x.tracker_release_history_id=h.id AND x.source_release_history_id=s.id)) WHERE s.tracker_source_id=? AND s.immutable_key=? AND h.merged_into_tracker_release_history_id IS NULL ORDER BY EXISTS(SELECT 1 FROM source_release_history p WHERE p.id=h.primary_source_release_history_id AND p.source_type IN ('github','gitlab','gitea')) DESC,(h.version=?) DESC,h.id DESC LIMIT 1`, parent, id, identity, actual).Scan(&display)
					if e != nil && !errors.Is(e, sql.ErrNoRows) {
						return e
					}
				}
				if selection.CompatibleDisplay(actual, display) {
					m["logical_version"] = display
				} else if previous["tag_name"] == c.Tag && previous["artifact_digest"] == m["artifact_digest"] && selection.CompatibleDisplay(actual, str(previous["logical_version"])) {
					m["logical_version"] = previous["logical_version"]
				}
				data, e := json.Marshal(m)
				if e != nil {
					return e
				}
				v := string(data)
				encoded = &v
			}
		}
		rev, e := selection.Revision(hash, col.Key, d.State, m)
		if e != nil {
			return e
		}
		var reason *string
		if d.Reason != "" {
			reason = &d.Reason
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO tracker_channel_selections(aggregate_tracker_id,tracker_source_id,channel_key,channel_name,state,reason,release_payload,config_hash,revision,updated_at,inventory_revision) VALUES(?,?,?,?,?,?,?,?,?,?,?)`, parent, id, col.Key, col.Name, d.State, reason, encoded, hash, rev, selectedAt, stamp); err != nil {
			return err
		}
	}
	return nil
}
