package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/version"
)

// The fetch transaction owns this ledger and its subsequent channel decisions together.
// A nil list means no complete inventory was obtained, not that all aliases vanished.
func saveCandidates(ctx context.Context, tx *sql.Tx, id int64, kind string, listed []string, items []selection.Candidate, stamp string) error {
	if listed != nil && kind != "container" {
		return errors.New("unexpected_tag_inventory")
	}
	if listed != nil {
		if _, err := tx.ExecContext(ctx, `UPDATE source_current_candidates SET listed=0 WHERE tracker_source_id=?`, id); err != nil {
			return err
		}
		for _, tag := range listed {
			if tag == "" {
				return errors.New("missing_tag")
			}
			v, _ := version.Parse(tag)
			c := selection.Candidate{Release: discovery.Release{Tag: tag, Name: tag, Version: tag, Prerelease: v.Prerelease()}, Kind: kind, Aliases: []string{}, Created: stamp}
			payload, err := json.Marshal(c)
			if err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO source_current_candidates(tracker_source_id,tag_name,payload,listed,updated_at) VALUES(?,?,?,1,?) ON CONFLICT(tracker_source_id,tag_name) DO UPDATE SET listed=1`, id, tag, string(payload), stamp); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM source_current_candidates WHERE tracker_source_id=? AND listed=0`, id); err != nil {
			return err
		}
	}
	var listedAt any
	if listed != nil {
		listedAt = stamp
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO source_inventory_scans(tracker_source_id,origin,listed_at,updated_at) VALUES(?,'observed',?,?) ON CONFLICT(tracker_source_id) DO UPDATE SET origin='observed',updated_at=excluded.updated_at,listed_at=COALESCE(excluded.listed_at,source_inventory_scans.listed_at)`, id, listedAt, stamp); err != nil {
		return err
	}
	for _, c := range items {
		if c.Tag == "" || strings.TrimSpace(c.Version) == "" {
			return errors.New("missing_release_version")
		}
		c.Kind = kind
		c.Version = strings.TrimSpace(c.Version)
		if c.Created == "" {
			c.Created = stamp
		}
		if c.Aliases == nil {
			c.Aliases = []string{}
		}
		if kind == "helm" {
			if c.AppVersion == nil || strings.TrimSpace(*c.AppVersion) == "" {
				return errors.New("missing_app_version")
			}
			c.Version = strings.TrimSpace(*c.AppVersion)
			c.AppVersion = &c.Version
			if c.ChartVersion != nil && strings.TrimSpace(*c.ChartVersion) != "" {
				c.Tag = strings.TrimSpace(*c.ChartVersion)
				c.ChartVersion = &c.Tag
			}
		} else {
			c.AppVersion = nil
			c.ChartVersion = nil
		}
		if (kind == "container" || kind == "helm") && (c.Digest == nil || *c.Digest == "") && c.Commit != nil {
			if digest := strings.ToLower(strings.TrimSpace(*c.Commit)); digest != "" {
				c.Digest = &digest
			}
		}
		tags := []string{c.Tag}
		if kind == "container" {
			tags = append(tags, c.Aliases...)
			slices.Sort(tags)
			tags = slices.Compact(tags)
			c.Published = nil
			c.PublishedSource = nil
		}
		for _, tag := range tags {
			if tag == "" {
				return errors.New("missing_tag")
			}
			c.Tag = tag
			if kind == "container" {
				c.Version = tag
			}
			data, err := json.Marshal(c)
			if err != nil {
				return err
			}
			if kind == "container" && c.Identity() == "" {
				if _, err = tx.ExecContext(ctx, `INSERT INTO source_current_candidates(tracker_source_id,tag_name,payload,listed,updated_at,confirmed) VALUES(?,?,?,1,?,0) ON CONFLICT DO NOTHING`, id, tag, string(data), stamp); err != nil {
					return err
				}
				if c.Confirmed != nil && !*c.Confirmed {
					if _, err = tx.ExecContext(ctx, `UPDATE source_current_candidates SET confirmed=0 WHERE tracker_source_id=? AND tag_name=?`, id, tag); err != nil {
						return err
					}
				}
				continue
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO source_current_candidates(tracker_source_id,tag_name,payload,listed,updated_at,confirmed) VALUES(?,?,?,1,?,1) ON CONFLICT(tracker_source_id,tag_name) DO UPDATE SET payload=excluded.payload,listed=1,updated_at=excluded.updated_at,confirmed=1`, id, tag, string(data), stamp); err != nil {
				return err
			}
		}
	}
	return nil
}
