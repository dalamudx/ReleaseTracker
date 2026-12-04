package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/version"
)

var errInventoryBackfill = errors.New("source_inventory_backfill_required")

// Replays the 1.1.19 tracker-wide refresh after every requested run succeeded.
// The coordinator must supply the entire run set and guard lease/config before calling;
// a successful projection alone never authorizes an executor write.
func publishCheckedProjection(ctx context.Context, tx *sql.Tx, parent int64, runs map[int64]int64, stamp string) (bool, error) {
	if len(runs) == 0 {
		return false, errors.New("missing_source_runs")
	}
	complete := true
	for source, id := range runs {
		var status string
		err := tx.QueryRowContext(ctx, `SELECT r.status FROM source_fetch_runs r JOIN aggregate_tracker_sources s ON s.id=r.tracker_source_id WHERE r.id=? AND s.id=? AND s.aggregate_tracker_id=? AND s.enabled=1`, id, source, parent).Scan(&status)
		if err != nil {
			return false, err
		}
		if status != "success" {
			complete = false
		}
	}
	if !complete {
		return false, nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT s.id FROM aggregate_tracker_sources s JOIN aggregate_trackers a ON a.id=s.aggregate_tracker_id WHERE a.id=? AND a.enabled=1 AND s.enabled=1 ORDER BY s.id`, parent)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	var sources []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return false, err
		}
		sources = append(sources, id)
	}
	if err = rows.Err(); err != nil {
		return false, err
	}
	rows.Close()
	if len(sources) == 0 {
		return false, errors.New("no_active_sources")
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM tracker_channel_selections WHERE aggregate_tracker_id=? AND tracker_source_id NOT IN (SELECT id FROM aggregate_tracker_sources WHERE aggregate_tracker_id=? AND enabled=1)`, parent, parent); err != nil {
		return false, err
	}
	// Untouched sources can start empty, but an upgraded source with evidence needs a real backfill.
	if _, err = tx.ExecContext(ctx, `INSERT INTO source_inventory_scans(tracker_source_id,origin,updated_at)
		SELECT s.id,'bootstrap',? FROM aggregate_tracker_sources s WHERE s.aggregate_tracker_id=? AND s.enabled=1
		AND NOT EXISTS(SELECT 1 FROM source_inventory_scans WHERE tracker_source_id=s.id)
		AND NOT EXISTS(SELECT 1 FROM source_release_history WHERE tracker_source_id=s.id)
		AND NOT EXISTS(SELECT 1 FROM source_release_observations WHERE tracker_source_id=s.id)
		AND NOT EXISTS(SELECT 1 FROM source_current_candidates WHERE tracker_source_id=s.id)
		AND NOT EXISTS(SELECT 1 FROM tracker_channel_selections WHERE tracker_source_id=s.id)`, stamp, parent); err != nil {
		return false, err
	}
	for _, id := range sources {
		if err = refreshSourceSelections(ctx, tx, id, stamp); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return false, errInventoryBackfill
			}
			return false, err
		}
	}
	err = projectCurrentHistory(ctx, tx, parent, stamp)
	return err == nil, err
}

// Persist display winners, not per-source deployment targets.
func projectCurrentHistory(ctx context.Context, tx *sql.Tx, parent int64, stamp string) error {
	rows, err := loadSelections(ctx, parent, tx.QueryContext)
	if err != nil {
		return err
	}
	var winners []selection.Candidate
	for _, row := range rows {
		if !row.Enabled || row.Payload == nil {
			continue
		}
		b, e := json.Marshal(row.Payload)
		if e != nil {
			return e
		}
		var c selection.Candidate
		if e = json.Unmarshal(b, &c); e != nil {
			return e
		}
		if c.Logical != nil && *c.Logical != "" {
			c.Version = *c.Logical
		}
		idx := slices.IndexFunc(winners, func(v selection.Candidate) bool { return sameVersion(c.Version, v.Version) })
		if idx < 0 {
			winners = append(winners, c)
		} else if winners[idx].Digest == nil {
			winners[idx].Digest = c.Digest
		}
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM tracker_current_releases WHERE aggregate_tracker_id=?`, parent); err != nil {
		return err
	}
	pick := map[string]selection.Candidate{}
	var order []string
	priority := func(c selection.Candidate) int {
		return displayPriority(version.Candidate{Version: c.Version, Tag: c.Tag})
	}
	for _, c := range winners {
		k, e := auditHistoryKey(c.Kind, c)
		if e != nil {
			return e
		}
		prev, ok := pick[k]
		if !ok {
			order = append(order, k)
		}
		if !ok || c.Kind != "container" || priority(c) >= priority(prev) {
			pick[k] = c
		}
	}
	for _, key := range order {
		c := pick[key]
		digest := c.Digest
		if normalized(digest) == "" {
			digest, _ = historyDigest(c.Kind, c)
		}
		var pub *string
		if c.Published != nil {
			s := historyTime(*c.Published)
			pub = &s
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO tracker_current_releases(aggregate_tracker_id,identity_key,immutable_key,version,digest,tracker_release_history_id,name,tag_name,published_at,url,changelog_url,prerelease,body,projected_at,updated_at) SELECT aggregate_tracker_id,immutable_key,immutable_key,?,coalesce(?,digest),id,?,?,?,?,?,?,?,?,? FROM tracker_release_history WHERE aggregate_tracker_id=? AND immutable_key=? AND merged_into_tracker_release_history_id IS NULL`, c.Version, digest, c.Name, c.Tag, pub, c.URL, c.Changelog, c.Prerelease, c.Body, stamp, stamp, parent, key)
		if err != nil {
			return err
		}
	}
	return nil
}
