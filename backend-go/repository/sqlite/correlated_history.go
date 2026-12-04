package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
)

// A canonical observation can outlive the audit rows that used to support it.
type correlatedHistory struct {
	Key     string              `json:"canonical_key"`
	Release selection.Candidate `json:"release"`
	Primary int64               `json:"primary_source_history_id"`
	History []int64             `json:"source_history_ids"`
	Sources []int64             `json:"tracker_source_ids"`
}

func correlatedHistoryCandidates(ctx context.Context, tx *sql.Tx, tracker int64) ([]correlatedHistory, error) {
	rows, err := tx.QueryContext(ctx, `SELECT cr.id,cr.canonical_key,cr.version,cr.name,cr.tag_name,cr.published_at,cr.url,cr.prerelease,cr.body,
 x.contribution_kind,s.id,s.source_type,s.aggregate_tracker_id,o.commit_sha,CASE WHEN json_valid(o.raw_payload) THEN json_extract(o.raw_payload,'$.channel_name') END,
 h.id,h.digest,a.alias
 FROM canonical_releases cr JOIN canonical_release_observations x ON x.canonical_release_id=cr.id
 JOIN source_release_observations o ON o.id=x.source_release_observation_id JOIN aggregate_tracker_sources s ON s.id=o.tracker_source_id
 LEFT JOIN source_release_history h ON h.id=coalesce(
   (SELECT id FROM source_release_history WHERE tracker_source_id=s.id AND digest=o.commit_sha ORDER BY id DESC LIMIT 1),
   (SELECT id FROM source_release_history WHERE tracker_source_id=s.id AND source_release_key=o.source_release_key ORDER BY id DESC LIMIT 1))
 LEFT JOIN source_release_aliases a ON a.source_release_history_id=h.id
 WHERE cr.aggregate_tracker_id=? ORDER BY cr.id,CASE x.contribution_kind WHEN 'primary' THEN 0 ELSE 1 END,s.source_rank,o.id`, tracker)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []correlatedHistory{}
	var group *correlatedHistory
	var last int64
	var aliases, digests map[string]bool
	flush := func() {
		if group == nil || len(group.History) == 0 {
			return
		}
		if group.Primary == 0 {
			group.Primary = group.History[0]
		}
		if len(digests) == 1 {
			for d := range digests {
				group.Release.Digest = &d
			}
		}
		group.Release.Aliases = make([]string, 0, len(aliases))
		for a := range aliases {
			group.Release.Aliases = append(group.Release.Aliases, a)
		}
		slices.Sort(group.Release.Aliases)
		result = append(result, *group)
	}
	for rows.Next() {
		var id, source, parent int64
		var history *int64
		var key, role string
		var c selection.Candidate
		var at, digest, alias *string
		if err = rows.Scan(&id, &key, &c.Version, &c.Name, &c.Tag, &at, &c.URL, &c.Prerelease, &c.Body, &role, &source, &c.Kind, &parent, &c.Commit, &c.Channel, &history, &digest, &alias); err != nil {
			return nil, err
		}
		if parent != tracker {
			return nil, errors.New("history_source_mismatch")
		}
		if group == nil || last != id {
			flush()
			last = id
			c.Tracker = strconv.FormatInt(tracker, 10)
			if at != nil && c.Kind != "container" {
				t := published(*at)
				if t.IsZero() {
					return nil, errors.New("invalid_history_timestamp")
				}
				c.Published = &t
				provenance := "upstream_release"
				c.PublishedSource = &provenance
			}
			group = &correlatedHistory{Key: key, Release: c}
			aliases, digests = map[string]bool{}, map[string]bool{}
		}
		if !slices.Contains(group.Sources, source) {
			group.Sources = append(group.Sources, source)
		}
		if history == nil {
			continue
		}
		if !slices.Contains(group.History, *history) {
			group.History = append(group.History, *history)
		}
		if role == "primary" {
			group.Primary = *history
		}
		if d := strings.ToLower(normalized(digest)); d != "" {
			digests[d] = true
		}
		if alias != nil {
			aliases[*alias] = true
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	flush()
	return result, nil
}
