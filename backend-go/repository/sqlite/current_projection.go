package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/version"
)

var errInventoryBackfill = errors.New("source_inventory_backfill_required")

// Publish only the checked sources, and only if every run in this check succeeded.
// The coordinator must supply the entire run set and guard lease/config before calling;
// a successful projection alone never authorizes an executor write.
func publishCheckedProjection(ctx context.Context, tx *sql.Tx, parent int64, runs map[int64]int64, stamp string) (bool, error) {
	if len(runs) == 0 {
		return false, errors.New("missing_source_runs")
	}
	complete := true
	for source, id := range runs {
		var status string
		err := tx.QueryRowContext(ctx, `SELECT r.status FROM source_fetch_runs r JOIN aggregate_tracker_sources s ON s.id=r.tracker_source_id JOIN aggregate_trackers a ON a.id=s.aggregate_tracker_id WHERE r.id=? AND s.id=? AND a.id=? AND a.enabled=1 AND s.enabled=1 AND NOT EXISTS (SELECT 1 FROM source_fetch_runs newer WHERE newer.tracker_source_id=s.id AND newer.id>r.id)`, id, source, parent).Scan(&status)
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
	for _, id := range slices.Sorted(maps.Keys(runs)) {
		if err := refreshSourceSelections(ctx, tx, id, stamp); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return false, errInventoryBackfill
			}
			return false, err
		}
	}

	if err := projectCurrentHistory(ctx, tx, parent, stamp); err != nil {
		return false, err
	}
	err := publishBoundExecutors(ctx, tx, parent, stamp)
	return err == nil, err
}

// Coalesce only the display winners; bound deployment decisions stay source-specific.
func displayWinners(rows []snapshotRow) ([]selection.Candidate, error) {
	var winners []selection.Candidate
	for _, row := range rows {
		if !row.Enabled || row.Payload == nil {
			continue
		}
		b, e := json.Marshal(row.Payload)
		if e != nil {
			return nil, e
		}
		var c selection.Candidate
		if e = json.Unmarshal(b, &c); e != nil {
			return nil, e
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
	return winners, nil
}

func projectCurrentHistory(ctx context.Context, tx *sql.Tx, parent int64, stamp string) error {
	rows, err := loadSelections(ctx, parent, tx.QueryContext)
	if err != nil {
		return err
	}
	winners, err := displayWinners(rows)
	if err != nil {
		return err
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
