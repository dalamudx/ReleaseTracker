package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/currentview"
	"math"
	"strings"
)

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
	sources, e := r.readFields(ctx, `SELECT id,source_type,source_config FROM aggregate_tracker_sources WHERE aggregate_tracker_id=? AND enabled ORDER BY source_rank,id`, id)
	if e != nil {
		return nil, e
	}
	var cols []channelColumn
	kinds := map[int64]string{}
	for _, s := range sources {
		sid := s["id"].(int64)
		kinds[sid] = str(s["source_type"])
		list, e := channelColumns(str(s["source_config"]), sid)
		if e != nil {
			return nil, e
		}
		for _, c := range list {
			if c.Enabled {
				cols = append(cols, c)
			}
		}
	}
	query := `SELECT t.id AS tracker_release_history_id,t.identity_key,coalesce(nullif(h.version,''),t.version) AS version,t.digest,t.created_at,h.name,h.tag_name,json_extract(h.raw_payload,'$.appVersion') AS app_version,json_extract(h.raw_payload,'$.chartVersion') AS chart_version,h.published_at,h.url,h.changelog_url,h.prerelease,h.body,json_extract(h.raw_payload,'$.channel_name') AS channel_name,h.commit_sha,h.id AS source_release_history_id,h.source_type,s.source_key FROM tracker_release_history t JOIN source_release_history h ON h.id=t.primary_source_release_history_id JOIN aggregate_tracker_sources s ON h.tracker_source_id=s.id AND s.aggregate_tracker_id=t.aggregate_tracker_id WHERE t.aggregate_tracker_id=? AND t.merged_into_tracker_release_history_id IS NULL`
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
				ok, e := aliasMatches(c, kinds[c.Source], str(v["tag_name"]), pre)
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
		v["primary_source"] = pick(v, "source_key source_type source_release_history_id")
		delete(v, "source_key")
		delete(v, "source_type")
		delete(v, "source_release_history_id")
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
