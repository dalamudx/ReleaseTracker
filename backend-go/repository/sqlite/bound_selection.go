package sqlite

import (
	"context"
	"database/sql"
	"errors"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/version"
)

// boundSelection distinguishes a pre-inventory legacy source from an initialized source with no target.
// All evidence is read in the caller's single database snapshot; this is not permission to deploy.
func boundSelection(ctx context.Context, tx *sql.Tx, sourceID int64, channel string) (fields, bool, error) {
	var tracker int64
	var initialized bool
	var config string
	err := tx.QueryRowContext(ctx, `SELECT a.id,s.source_config,EXISTS(SELECT 1 FROM source_inventory_scans i WHERE i.tracker_source_id=s.id) FROM aggregate_tracker_sources s JOIN aggregate_trackers a ON a.id=s.aggregate_tracker_id WHERE s.id=? AND a.enabled=1 AND s.enabled=1`, sourceID).Scan(&tracker, &config, &initialized)
	if err != nil {
		return nil, false, err
	}
	rows, err := loadSelections(ctx, tracker, tx.QueryContext)
	if err != nil {
		return nil, false, err
	}
	// No inventory yet: an invalid configured channel must not fall back to an older history target.
	if !initialized {
		cols, e := channelColumns(config, sourceID)
		if e != nil {
			return nil, false, e
		}
		for _, c := range cols {
			if c.Enabled && (channel == "" || channel == c.Name) && c.ruleErr != nil {
				return nil, true, nil
			}
		}
	}
	var payloads []fields
	var keys []version.Candidate
	for _, s := range rows {
		if s.SourceID != sourceID {
			continue
		}
		initialized = true
		if s.InventoryStale {
			return nil, true, nil
		}
		if channel != "" && channel != s.Name {
			continue
		}
		if s.State != "ready" {
			return nil, true, nil
		}
		p := s.Payload
		if p == nil {
			continue
		}
		tag := str(p["tag_name"])
		if tag == "" || str(p["version"]) == "" || str(p["tracker_type"]) != s.SourceType {
			return nil, true, errors.New("invalid_selection_payload")
		}
		p["selection_revision"] = s.Revision
		payloads = append(payloads, p)
		keys = append(keys, version.Candidate{Tag: tag, Version: str(p["version"]), Name: str(p["name"]), ChartVersion: str(p["chart_version"]), Kind: s.SourceType, Source: sourceID, Identity: str(firstValue(p["artifact_digest"], p["commit_sha"]))})
	}
	if len(payloads) == 1 {
		return payloads[0], true, nil
	}
	if len(payloads) > 1 {
		i, _, err := version.Rank(keys, nil, "")
		if err != nil {
			return nil, true, err
		}
		if i >= 0 {
			return payloads[i], true, nil
		}
	}
	return nil, initialized, nil
}
