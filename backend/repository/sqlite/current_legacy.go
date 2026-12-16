package sqlite

import (
	"context"
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
	"strings"
)

// Read only the columns named by internal SQL; all dynamic selectors are bound values.
func (p projectionReader) readFields(ctx context.Context, query string, args ...any) ([]fields, error) {
	rs, e := p.db.QueryContext(ctx, query, args...)
	if e != nil {
		return nil, e
	}
	defer rs.Close()
	names, e := rs.Columns()
	if e != nil {
		return nil, e
	}
	rows := []fields{}
	for rs.Next() {
		vs := make([]any, len(names))
		ps := make([]any, len(names))
		for i := range ps {
			ps[i] = &vs[i]
		}
		if e = rs.Scan(ps...); e != nil {
			return nil, e
		}
		m := fields{}
		for i, k := range names {
			m[k] = vs[i]
		}
		rows = append(rows, m)
	}
	return rows, rs.Err()
}
func aliasMatches(col channelColumn, kind string, tag string, pre bool) (bool, error) {
	if col.Type != nil && (kind == "" || discovery.IsGit(kind)) && (*col.Type == "release" && pre || *col.Type == "prerelease" && !pre) {
		return false, nil
	}
	if col.ruleErr != nil {
		return false, nil
	}
	return col.rules.Accepts(tag)
}
func legacyChannel(gs []displayGroup, col channelColumn, bound bool) (*observation, error) {
	var eligible []observation
	for _, g := range gs {
		found := false
		for _, c := range g.cs {
			if bound && c.snap.SourceID != col.Source {
				continue
			}
			for _, a := range c.aliases {
				ok, e := aliasMatches(col, c.snap.SourceType, a, c.contrib["prerelease"] == true)
				if e != nil {
					return nil, nil // An evaluation failure cannot select a different alias.
				}
				if ok {
					found = true
					break
				}
			}
		}
		if found {
			eligible = append(eligible, g.first)
		}
	}
	// Eligibility was checked against current source aliases; rank the original release, not a fabricated alias.
	col.Type = nil
	return bestObservation(eligible, &col, true)
}
func (p projectionReader) legacyGroups(ctx context.Context, id int64, proj projection) ([]displayGroup, error) {
	rows, e := p.readFields(ctx, `SELECT c.tracker_release_history_id,c.identity_key,c.version,c.digest,c.published_at,c.name,c.tag_name,c.prerelease,c.url,c.changelog_url,c.body,c.projected_at,s.id AS sid,s.source_key,s.source_type,h.id AS source_release_history_id,h.commit_sha,json_extract(h.raw_payload,'$.channel_name') AS channel_name,json_extract(h.raw_payload,'$.chartVersion') AS chart_version,json_extract(h.raw_payload,'$.appVersion') AS app_version FROM tracker_current_releases c JOIN tracker_release_history t ON t.id=c.tracker_release_history_id JOIN source_release_history h ON h.id=t.primary_source_release_history_id JOIN aggregate_tracker_sources s ON s.id=h.tracker_source_id WHERE c.aggregate_tracker_id=? ORDER BY c.published_at DESC,c.id DESC`, id)
	if e != nil {
		return nil, e
	}
	gs := []displayGroup{}
	for _, r := range rows {
		r["prerelease"] = r["prerelease"] == int64(1)
		visible := false
		enabled := false
		for _, col := range proj.cols {
			if col.Source != proj.runtimeSource || !col.Enabled {
				continue
			}
			enabled = true
			ok, e := aliasMatches(col, "", str(r["tag_name"]), r["prerelease"] == true)
			if e != nil {
				continue // A sibling channel may still match this display row.
			}
			visible = visible || ok
		}
		if enabled && !visible {
			continue
		}
		r["primary_source"] = pick(r, "source_key source_type source_release_history_id")
		o := observation{summary: pick(r, summaryFields), contrib: r, snap: snapshotRow{Updated: str(r["projected_at"]), SourceID: r["sid"].(int64), SourceKey: str(r["source_key"]), SourceType: str(r["source_type"]), State: "ready"}}
		cs, e := p.historyContributions(ctx, r["tracker_release_history_id"])
		if e != nil {
			return nil, e
		}
		gs = append(gs, displayGroup{first: o, keys: []string{}, cs: cs})
	}
	for _, c := range proj.cols {
		if c.Source != proj.runtimeSource || !c.Enabled {
			continue
		}
		w, e := legacyChannel(gs, c, false)
		if e != nil {
			return nil, e
		}
		if w == nil {
			continue
		}
		for i := range gs {
			if gs[i].first.summary["identity_key"] != w.summary["identity_key"] {
				continue
			}
			for _, display := range proj.cols {
				if display.Enabled && display.Key == c.Name {
					gs[i].keys = union(gs[i].keys, display.Key)
				}
			}
		}
	}
	return gs, nil
}
func (p projectionReader) historyContributions(ctx context.Context, hid any) ([]observation, error) {
	id := hid.(int64)
	m, e := p.contributionGroups(ctx, []int64{id})
	return m[id], e
}
func (p projectionReader) contributionGroups(ctx context.Context, ids []int64) (map[int64][]observation, error) {
	groups := map[int64][]observation{}
	if len(ids) == 0 {
		return groups, nil
	}
	b, e := json.Marshal(ids)
	if e != nil {
		return nil, e
	}
	rows, e := p.readFields(ctx, `SELECT t.id AS hid,s.id AS sid,s.source_key,h.id AS source_release_history_id,h.source_type,x.contribution_kind,h.version,h.tag_name,h.published_at,h.url,h.changelog_url,h.prerelease,h.body,h.digest,h.raw_payload,h.first_observed_at,
 CASE WHEN h.source_type='container' THEN (SELECT json_group_array(a.alias ORDER BY a.normalized_alias) FROM source_release_aliases a WHERE a.source_release_history_id=h.id AND a.id=(SELECT z.id FROM source_release_aliases z WHERE z.tracker_source_id=a.tracker_source_id AND z.normalized_alias=a.normalized_alias ORDER BY z.last_observed_at DESC,z.id DESC LIMIT 1)) ELSE (SELECT json_group_array(a.alias ORDER BY a.last_observed_at DESC,a.normalized_alias) FROM source_release_aliases a WHERE a.source_release_history_id=h.id) END AS alias_json
 FROM tracker_release_history_sources x JOIN tracker_release_history t ON t.id=x.tracker_release_history_id JOIN source_release_history h ON h.id=x.source_release_history_id JOIN aggregate_tracker_sources s ON s.id=h.tracker_source_id AND s.aggregate_tracker_id=t.aggregate_tracker_id WHERE t.id IN (SELECT value FROM json_each(?)) ORDER BY t.id,CASE WHEN x.contribution_kind='primary' THEN 0 ELSE 1 END,h.published_at DESC,h.id DESC`, string(b))
	if e != nil {
		return nil, e
	}
	for _, r := range rows {
		sid, hid := r["sid"].(int64), r["hid"].(int64)
		delete(r, "sid")
		delete(r, "hid")
		kind := str(r["source_type"])
		names := []string{}
		if e = json.Unmarshal([]byte(str(r["alias_json"])), &names); e != nil {
			return nil, e
		}
		delete(r, "alias_json")
		if len(names) == 0 && kind == "container" {
			continue
		}
		raw := fields{}
		if e = json.Unmarshal([]byte(str(r["raw_payload"])), &raw); e != nil {
			return nil, e
		}
		delete(r, "raw_payload")
		for _, k := range strings.Fields("artifact_created_at registry_pushed_at registry_created_at registry_modified_at source_created_at channel_name") {
			r[k] = scalar(raw[k])
		}
		r["aliases"] = names
		r["app_version"] = scalar(raw["appVersion"])
		r["chart_version"] = scalar(raw["chartVersion"])
		r["observed_at"] = r["first_observed_at"]
		r["prerelease"] = r["prerelease"] == int64(1)
		r["published_at_source"] = "unknown"
		if r["published_at"] != nil && (raw["published_at_source"] == "source" || raw["published_at_source"] == "upstream_release") {
			r["published_at_source"] = "upstream_release"
		}
		groups[hid] = append(groups[hid], observation{contrib: r, aliases: names, snap: snapshotRow{SourceID: sid, SourceType: kind, SourceKey: str(r["source_key"])}})
	}
	return groups, nil
}
func scalar(v any) any {
	if s, ok := v.(string); ok {
		return s
	}
	return nil
}
