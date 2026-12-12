package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/currentview"
	"math"
	"strings"
)

const historyColumns = `t.id AS tracker_release_history_id,t.identity_key,coalesce(nullif(h.version,''),t.version) AS version,
	t.digest,t.created_at,h.name,h.tag_name,json_extract(h.raw_payload,'$.appVersion') AS app_version,
	json_extract(h.raw_payload,'$.chartVersion') AS chart_version,h.published_at,h.url,h.changelog_url,h.prerelease,h.body,
	json_extract(h.raw_payload,'$.channel_name') AS channel_name,h.commit_sha,h.id AS source_release_history_id,h.source_type,s.source_key`
const historyFrom = ` FROM tracker_release_history t
	JOIN source_release_history h ON h.id=t.primary_source_release_history_id
	JOIN aggregate_tracker_sources s ON h.tracker_source_id=s.id AND s.aggregate_tracker_id=t.aggregate_tracker_id`

func setHistoryPrimarySource(v fields) {
	v["primary_source"] = pick(v, "source_key source_type source_release_history_id")
	delete(v, "source_key")
	delete(v, "source_type")
	delete(v, "source_release_history_id")
}

type historyChannel struct {
	channelColumn
	kind string
}

func (r projectionReader) historyChannels(ctx context.Context, names ...string) (map[string][]historyChannel, error) {
	encoded, err := json.Marshal(names)
	if err != nil {
		return nil, err
	}
	sources, err := r.readFields(ctx, `SELECT a.name,s.id,s.source_type,s.source_config FROM aggregate_tracker_sources s
		JOIN aggregate_trackers a ON a.id=s.aggregate_tracker_id
		WHERE a.name IN (SELECT value FROM json_each(?)) AND s.enabled ORDER BY s.source_rank,s.id`, string(encoded))
	if err != nil {
		return nil, err
	}
	cols := map[string][]historyChannel{}
	for _, s := range sources {
		list, err := channelColumns(str(s["source_config"]), s["id"].(int64))
		if err != nil {
			return nil, err
		}
		for _, c := range list {
			if c.Enabled {
				name := str(s["name"])
				cols[name] = append(cols[name], historyChannel{c, str(s["source_type"])})
			}
		}
	}
	return cols, nil
}

func (p *Preview) TrackerHistory(ctx context.Context, name string, skip, limit int, search string, prerelease *bool) (fields, error) {
	tx, e := p.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	var id int64
	if e = tx.QueryRowContext(ctx, `SELECT id FROM aggregate_trackers WHERE name=?`, name).Scan(&id); errors.Is(e, sql.ErrNoRows) {
		return nil, currentview.ErrTrackerNotFound
	} else if e != nil {
		return nil, e
	}
	r := projectionReader{tx}
	channels, e := r.historyChannels(ctx, name)
	if e != nil {
		return nil, e
	}
	cols := channels[name]
	query := `SELECT ` + historyColumns + historyFrom + ` WHERE t.aggregate_tracker_id=? AND t.merged_into_tracker_release_history_id IS NULL`
	args := []any{id}
	if prerelease != nil {
		query += " AND h.prerelease=?"
		args = append(args, *prerelease)
	}
	rows, e := r.readFields(ctx, query+" ORDER BY h.published_at DESC,t.id DESC", args...)
	if e != nil {
		return nil, e
	}
	items := []fields{}
	ids := []int64{}
	needle := strings.ToLower(strings.TrimSpace(search))
	for _, v := range rows {
		if needle != "" {
			matched := false
			for _, k := range []string{"name", "tag_name", "version", "identity_key"} {
				matched = matched || strings.Contains(strings.ToLower(str(v[k])), needle)
			}
			if !matched {
				continue
			}
		}
		pre := v["prerelease"] == int64(1)
		v["prerelease"] = pre
		if len(cols) > 0 && str(v["channel_name"]) == "" {
			for _, c := range cols {
				ok, e := aliasMatches(c.channelColumn, c.kind, str(v["tag_name"]), pre)
				if e != nil {
					return nil, e
				}
				if ok {
					v["channel_name"] = c.Name
					break
				}
			}
			if str(v["channel_name"]) == "" {
				continue
			}
		}
		v["tracker_name"] = name
		setHistoryPrimarySource(v)
		items = append(items, v)
		ids = append(ids, v["tracker_release_history_id"].(int64))
	}
	cs, e := r.contributionGroups(ctx, ids)
	if e != nil {
		return nil, e
	}
	kept := items[:0]
	for _, v := range items {
		if len(cs[v["tracker_release_history_id"].(int64)]) > 0 {
			kept = append(kept, v)
		}
	}
	limit = min(limit, 100)
	total := len(kept)
	index := func(i int) int {
		if i < 0 {
			i = total + i
		}
		return min(total, max(i, 0))
	}
	stop := skip + limit
	if limit > 0 && skip > math.MaxInt-limit {
		stop = math.MaxInt
	} else if limit < 0 && skip < math.MinInt-limit {
		stop = math.MinInt
	}
	start := index(skip)
	page := kept[start:max(start, index(stop))]
	for _, v := range page {
		addContributions(v, cs[v["tracker_release_history_id"].(int64)])
	}
	return fields{"tracker": name, "items": page, "total": total, "skip": skip, "limit": limit}, nil
}
