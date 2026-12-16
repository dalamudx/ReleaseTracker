package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/domain/channelrule"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/domain/currentview"
	"github.com/dalamudx/ReleaseTracker/backend/domain/version"
)

type fields = map[string]any

func pick(m fields, keys string) fields {
	out := fields{}
	for _, k := range strings.Fields(keys) {
		out[k] = m[k]
	}
	return out
}
func firstValue(values ...any) any {
	for _, v := range values {
		if v != nil && v != "" {
			return v
		}
	}
	return nil
}
func str(v any) string { s, _ := v.(string); return s }
func strList(v any) ([]string, error) {
	a, ok := v.([]any)
	if !ok && v != nil {
		return nil, errors.New("invalid aliases")
	}
	r := []string{}
	for _, item := range a {
		s, ok := item.(string)
		if !ok {
			return nil, errors.New("invalid alias")
		}
		r = append(r, s)
	}
	return r, nil
}
func union(dst []string, src ...string) []string {
	for _, v := range src {
		if !slices.Contains(dst, v) {
			dst = append(dst, v)
		}
	}
	return dst
}

const publicPayload = "id selection_revision selection_source_id logical_version candidate_confirmed tracker_name tracker_type name tag_name version app_version chart_version published_at published_at_source artifact_created_at registry_pushed_at registry_created_at registry_modified_at source_created_at first_observed_at last_observed_at url changelog_url prerelease body channel_name commit_sha artifact_digest oci_version oci_revision oci_source republish_count created_at"
const summaryFields = "tracker_release_history_id identity_key version digest published_at name tag_name channel_name prerelease url changelog_url body primary_source"
const artifactTimes = "published_at artifact_created_at source_created_at registry_pushed_at registry_created_at registry_modified_at first_observed_at"

type channelColumn struct {
	Key     string  `json:"release_channel_key"`
	Name    string  `json:"name"`
	Type    *string `json:"type"`
	Enabled bool    `json:"enabled"`
	Source  int64   `json:"-"`
	Include string  `json:"include_pattern"`
	Exclude string  `json:"exclude_pattern"`
	rules   channelrule.Rules
	ruleErr *channelrule.Error
}

// Read the same projection from a frozen preview or the caller's immediate transaction.
type projectionReader struct {
	db interface {
		QueryContext(context.Context, string, ...any) (*sql.Rows, error)
		QueryRowContext(context.Context, string, ...any) *sql.Row
	}
}

func (p projectionReader) columns(ctx context.Context, id int64) ([]channelColumn, error) {
	rows, e := p.db.QueryContext(ctx, `SELECT id,source_config FROM aggregate_tracker_sources WHERE aggregate_tracker_id=? AND enabled=1 ORDER BY source_rank,id`, id)
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	cols := []channelColumn{}
	for rows.Next() {
		var sid int64
		var raw string
		if e = rows.Scan(&sid, &raw); e != nil {
			return nil, e
		}
		src, e := channelColumns(raw, sid)
		if e != nil {
			return nil, e
		}
		cols = append(cols, src...)
	}
	return cols, rows.Err()
}

type observation struct {
	summary, contrib fields
	snap             snapshotRow
	aliases          []string
}

// A snapshot is still current without an audit row. Use the same correlation for display and retention.
func snapshotAuditReference(ctx context.Context, query func(context.Context, string, ...any) *sql.Row, tracker int64, r snapshotRow) (source, history *int64, identity string, err error) {
	rawVersion := str(r.Payload["version"])
	if rawVersion == "" || str(r.Payload["tag_name"]) == "" {
		return nil, nil, "", errors.New("invalid release payload")
	}
	v := rawVersion
	if r.SourceType == "helm" {
		v = str(firstValue(r.Payload["chart_version"], r.Payload["app_version"]))
	}
	identity = strings.ToLower(strings.TrimSpace(str(firstValue(r.Payload["commit_sha"], v))))
	err = query(ctx, `SELECT id FROM source_release_history WHERE tracker_source_id=? AND immutable_key=?`, r.SourceID, identity).Scan(&source)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, identity, nil
	}
	if err != nil {
		return nil, nil, "", err
	}
	var key string
	err = query(ctx, `SELECT h.id,h.identity_key FROM tracker_release_history h
 WHERE h.aggregate_tracker_id=? AND h.merged_into_tracker_release_history_id IS NULL
 AND (h.primary_source_release_history_id=? OR EXISTS(SELECT 1 FROM tracker_release_history_sources x WHERE x.tracker_release_history_id=h.id AND x.source_release_history_id=?))
 ORDER BY EXISTS(SELECT 1 FROM source_release_history p WHERE p.id=h.primary_source_release_history_id AND p.source_type IN ('github','gitlab','gitea','forgejo','gitee','gitcode','cnb')) DESC,(h.version=?) DESC,h.id DESC LIMIT 1`, tracker, *source, *source, rawVersion).Scan(&history, &key)
	if errors.Is(err, sql.ErrNoRows) {
		return source, nil, identity, nil
	}
	return source, history, key, err
}
func (p projectionReader) observation(ctx context.Context, id int64, r snapshotRow) (observation, error) {
	v := pick(r.Payload, publicPayload)
	for _, x := range v {
		switch x.(type) {
		case nil, string, bool, float64:
		default:
			return observation{}, errors.New("invalid nested release field")
		}
	}
	tag := str(v["tag_name"])
	rawVersion := str(v["version"])
	if tag == "" || rawVersion == "" {
		return observation{}, errors.New("invalid release payload")
	}
	sh, h, identity, e := snapshotAuditReference(ctx, p.db.QueryRowContext, id, r)
	if e != nil {
		return observation{}, e
	}
	d := firstValue(v["artifact_digest"], v["commit_sha"])
	aliases, e := strList(r.Payload["aliases"])
	if e != nil {
		return observation{}, e
	}
	v["aliases"] = aliases
	v["version"] = firstValue(v["logical_version"], rawVersion)
	v["alias_references"] = []fields{{"tracker_source_id": r.SourceID, "source_type": r.SourceType, "alias": tag, "prerelease": v["prerelease"], "digest": d, "published_at": nil, "is_current": true}}
	v["source_release_history_id"] = sh
	v["source_key"] = r.SourceKey
	v["source_type"] = r.SourceType
	v["digest"] = d
	v["contribution_kind"] = "primary"
	v["observed_at"] = firstValue(v["last_observed_at"], r.Updated)
	s := pick(v, summaryFields)
	s["tracker_release_history_id"] = h
	s["identity_key"] = identity
	s["primary_source"] = pick(v, "source_key source_type source_release_history_id")
	return observation{s, v, r, aliases}, nil
}
func sameVersion(a, b string) bool {
	if a == b {
		return true
	}
	av, ok := version.Parse(a)
	bv, ok2 := version.Parse(b)
	return ok && ok2 && av.Compare(bv) == 0
}

type displayGroup struct {
	first observation
	keys  []string
	cs    []observation
}

func groups(obs []observation) []displayGroup {
	gs := []displayGroup{}
	for _, o := range obs {
		idx := slices.IndexFunc(gs, func(g displayGroup) bool {
			return sameVersion(str(g.first.summary["version"]), str(o.summary["version"]))
		})
		if idx < 0 {
			gs = append(gs, displayGroup{o, []string{o.snap.Key}, []observation{o}})
			continue
		}
		g := &gs[idx]
		g.keys = union(g.keys, o.snap.Key)
		sort.Strings(g.keys)
		if g.first.summary["digest"] == nil && o.contrib["artifact_digest"] != nil {
			g.first.summary = pick(g.first.summary, summaryFields)
			g.first.summary["digest"] = o.summary["digest"]
		}
		if !slices.ContainsFunc(g.cs, func(x observation) bool {
			return x.snap.SourceKey == o.snap.SourceKey && x.contrib["tag_name"] == o.contrib["tag_name"] && x.contrib["digest"] == o.contrib["digest"]
		}) {
			g.cs = append(g.cs, o)
		}
	}
	return gs
}
func (g displayGroup) matrixRow(cols []channelColumn) fields {
	r := pick(g.first.summary, "tracker_release_history_id identity_key version digest published_at primary_source")
	r["selection_state"] = g.first.snap.State
	r["selection_reason"] = g.first.snap.Reason
	r["selection_revision"] = g.first.snap.Revision
	if g.first.snap.Revision == "" {
		r["selection_revision"] = nil
	}
	r["channel_keys"] = g.keys
	r["matched_channel_count"] = len(g.keys)
	cells := fields{}
	for _, c := range cols {
		if c.Enabled {
			cells[c.Key] = nil
			if slices.Contains(g.keys, c.Key) {
				cells[c.Key] = fields{"channel_key": c.Key, "channel_type": c.Type, "selected": true}
			}
		}
	}
	r["cells"] = cells
	addContributions(r, g.cs)
	return r
}
func addContributions(r fields, obs []observation) {
	aliases := []string{}
	artifacts := []fields{}
	cs := []fields{}
	for _, o := range obs {
		v := o.contrib
		cs = append(cs, v)
		aliases = union(aliases, o.aliases...)
		kind := o.snap.SourceType
		d := strings.ToLower(strings.TrimSpace(str(v["digest"])))
		if d == "" || (kind != "container" && kind != "helm") {
			continue
		}
		t := "container_image"
		ver := v["version"]
		if kind == "helm" {
			t = "helm_chart"
			ver = v["chart_version"]
			if len(d) == 64 && strings.Trim(d, "0123456789abcdef") == "" {
				d = "sha256:" + d
			}
		}
		idx := slices.IndexFunc(artifacts, func(a fields) bool { return a["digest"] == d && a["artifact_type"] == t })
		if idx < 0 {
			a := pick(v, artifactTimes)
			a["artifact_type"] = t
			a["digest"] = d
			a["version"] = ver
			a["aliases"] = []string{}
			a["source_keys"] = []string{}
			idx = len(artifacts)
			artifacts = append(artifacts, a)
		}
		a := artifacts[idx]
		a["aliases"] = union(a["aliases"].([]string), o.aliases...)
		a["source_keys"] = union(a["source_keys"].([]string), o.snap.SourceKey)
	}
	r["source_contributions"] = cs
	r["artifacts"] = artifacts
	r["aliases"] = aliases
}

type projection struct {
	snapshots        []snapshotRow
	legacy           []displayGroup
	cols             []channelColumn
	obs              []observation
	selections       []fields
	lastCheck, issue *string
	runtimeSource    int64
}

func (p projectionReader) projection(ctx context.Context, name string) (projection, error) {
	var id int64
	var proj projection
	e := p.db.QueryRowContext(ctx, `SELECT t.id,s.last_check,s.error,COALESCE(t.primary_changelog_source_id,(SELECT a.id FROM aggregate_tracker_sources a WHERE a.aggregate_tracker_id=t.id ORDER BY a.enabled DESC,a.source_rank,a.id LIMIT 1),0) FROM aggregate_trackers t LEFT JOIN tracker_status s ON s.name=t.name WHERE t.name=?`, name).Scan(&id, &proj.lastCheck, &proj.issue, &proj.runtimeSource)
	if e == sql.ErrNoRows {
		return proj, currentview.ErrTrackerNotFound
	}
	if e != nil {
		return proj, e
	}
	proj.cols, e = p.columns(ctx, id)
	if e != nil {
		return proj, e
	}
	ss, e := loadSelections(ctx, id, p.db.QueryContext)
	if e != nil {
		return proj, e
	}
	proj.snapshots = ss
	proj.selections = []fields{}
	for _, s := range ss {
		proj.selections = append(proj.selections, fields{"tracker_source_id": s.SourceID, "channel_key": s.Key, "channel_name": s.Name, "state": s.State, "reason": s.Reason, "revision": s.Revision})
		if s.Enabled && s.Payload != nil {
			o, e := p.observation(ctx, id, s)
			if e != nil {
				return proj, e
			}
			proj.obs = append(proj.obs, o)
		}
	}
	for _, col := range proj.cols {
		if col.Enabled && col.ruleErr != nil && !slices.ContainsFunc(ss, func(s snapshotRow) bool { return col.Source == s.SourceID && col.Key == s.Key }) {
			proj.selections = append(proj.selections, fields{"tracker_source_id": col.Source, "channel_key": col.Key, "channel_name": col.Name, "state": "pending", "reason": col.ruleErr.Reason(), "revision": nil})
		}
	}
	if len(ss) == 0 {
		var legacy bool
		e = p.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tracker_current_releases WHERE aggregate_tracker_id=?) AND NOT EXISTS(SELECT 1 FROM source_inventory_scans i JOIN aggregate_tracker_sources s ON i.tracker_source_id=s.id WHERE s.aggregate_tracker_id=?)`, id, id).Scan(&legacy)
		if e != nil {
			return proj, e
		}
		if legacy {
			proj.legacy, e = p.legacyGroups(ctx, id, proj)
			if e != nil {
				return proj, e
			}
		}
	}
	return proj, nil
}
func (g projection) col(key string) *channelColumn {
	for i, c := range g.cols {
		if c.Key == key {
			return &g.cols[i]
		}
	}
	return nil
}

func bestObservation(obs []observation, col *channelColumn, matchedAliases bool) (*observation, error) {
	var rules channelrule.Rules
	var pin string
	if col != nil {
		if col.ruleErr != nil {
			return nil, nil
		}
		rules = col.rules
		pin = version.PinnedAlias(col.Include)
	}
	cs := []version.Candidate{}
	eligible := []observation{}
	for _, o := range obs {
		v := o.contrib
		tag := str(v["tag_name"])
		if !matchedAliases {
			ok, e := rules.Accepts(tag)
			if e != nil {
				return nil, nil
			}
			if !ok {
				continue
			}
		}
		if col != nil && col.Type != nil && ((*col.Type == "release" && v["prerelease"] == true) || (*col.Type == "prerelease" && v["prerelease"] == false)) {
			continue
		}
		cs = append(cs, version.Candidate{Tag: tag, Version: str(o.summary["version"]), ChartVersion: str(v["chart_version"]), Kind: o.snap.SourceType, Name: str(v["name"]), Identity: str(o.summary["digest"]), Source: o.snap.SourceID})
		eligible = append(eligible, o)
	}
	idx, _, e := version.Rank(cs, rules.Include, pin)
	if e != nil {
		return nil, nil
	}
	if idx < 0 {
		return nil, nil
	}
	w := eligible[idx]
	if col != nil {
		w.summary = pick(w.summary, summaryFields)
		w.summary["channel_name"] = col.Name
	}
	return &w, nil
}
func (proj projection) winner(gs []displayGroup) (*observation, error) {
	obs := make([]observation, len(gs))
	for i, g := range gs {
		obs[i] = g.first
	}
	var winners []observation
	enabled := false
	for _, col := range proj.cols {
		if col.Source != proj.runtimeSource || !col.Enabled {
			continue
		}
		enabled = true
		w, e := bestObservation(obs, &col, false)
		if e != nil {
			return nil, e
		}
		if w != nil {
			winners = append(winners, *w)
		}
	}
	if !enabled {
		return bestObservation(obs, nil, false)
	}
	if len(winners) == 1 {
		return &winners[0], nil
	}
	return bestObservation(winners, nil, false)
}
func (p *Preview) Current(ctx context.Context, name string, channel *string) (fields, error) {
	proj, e := (projectionReader{p.db}).projection(ctx, name)
	if e != nil {
		return nil, e
	}
	if channel != nil && proj.col(*channel) == nil {
		return nil, currentview.ErrChannelNotFound
	}
	columns := []fields{}
	for i, c := range proj.cols {
		columns = append(columns, fields{"channel_key": c.Key, "channel_name": c.Name, "channel_rank": i, "channel_type": c.Type, "enabled": c.Enabled, "tracker_source_id": c.Source})
	}
	gs := proj.legacy
	if gs == nil {
		gs = groups(proj.obs)
	}
	rows := []fields{}
	for _, g := range gs {
		rows = append(rows, g.matrixRow(proj.cols))
	}
	var latest fields
	var ver, updated any
	w, e := proj.winner(gs)
	if e != nil {
		return nil, e
	}
	if w != nil {
		latest = w.summary
		ver = latest["version"]
		updated = w.snap.Updated
	}
	return fields{"tracker": fields{"name": name}, "status": fields{"error": proj.issue, "last_check": proj.lastCheck, "last_version": ver}, "latest_release": latest, "matrix": fields{"rows": rows, "columns": columns}, "projected_at": updated, "channel_selections": proj.selections}, nil
}
func published(s any) time.Time {
	v := str(s)
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999"} {
		if t, e := time.Parse(layout, v); e == nil {
			return t
		}
	}
	return time.Time{}
}
func (p *Preview) Latest(ctx context.Context, f currentview.Filter) ([]fields, error) {
	names := []string{}
	if f.Tracker != nil {
		names = append(names, *f.Tracker)
	} else {
		rs, e := p.db.QueryContext(ctx, `SELECT name FROM aggregate_trackers ORDER BY name`)
		if e != nil {
			return nil, e
		}
		for rs.Next() {
			var n string
			if e = rs.Scan(&n); e != nil {
				rs.Close()
				return nil, e
			}
			names = append(names, n)
		}
		e = rs.Err()
		rs.Close()
		if e != nil {
			return nil, e
		}
	}
	out := []fields{}
	for _, name := range names {
		proj, e := (projectionReader{p.db}).projection(ctx, name)
		if errors.Is(e, currentview.ErrTrackerNotFound) {
			continue
		}
		if e != nil {
			return nil, e
		}
		obs := proj.obs
		var col *channelColumn
		if f.Channel != nil {
			col = proj.col(*f.Channel)
			if col == nil {
				return nil, currentview.ErrChannelNotFound
			}
			obs = nil
			if col.Enabled {
				for _, o := range proj.obs {
					if o.snap.SourceID == col.Source && o.snap.Key == col.Key {
						obs = append(obs, o)
					}
				}
			}
		}
		gs := proj.legacy
		if gs == nil {
			gs = groups(obs)
		}
		var w *observation
		if col != nil {
			if proj.legacy != nil && col.Enabled {
				w, e = legacyChannel(gs, *col, true)
				if e != nil {
					return nil, e
				}
			} else if len(obs) == 1 {
				w = &obs[0]
			}
		} else {
			w, e = proj.winner(gs)
			if e != nil {
				return nil, e
			}
		}
		if w == nil {
			continue
		}
		r := pick(w.summary, summaryFields)
		if f.Channel == nil {
			r["channel_name"] = w.contrib["channel_name"]
		}
		r["tracker_name"] = name
		r["primary_source_type"] = w.snap.SourceType
		r["projected_at"] = w.snap.Updated
		r["channel_type"] = nil
		if col == nil {
			for i, c := range proj.cols {
				if c.Enabled && c.Name == str(r["channel_name"]) {
					col = &proj.cols[i]
					break
				}
			}
		}
		if col != nil {
			r["channel_name"] = firstValue(r["channel_name"], col.Name)
			r["channel_type"] = col.Type
		}
		if f.Prerelease != nil && r["prerelease"] != *f.Prerelease {
			continue
		}
		if f.Search != nil {
			term := strings.ToLower(strings.TrimSpace(*f.Search))
			if !slices.ContainsFunc(strings.Fields("tracker_name identity_key version digest name tag_name"), func(k string) bool { return strings.Contains(strings.ToLower(str(r[k])), term) }) {
				continue
			}
		}
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool {
		for _, k := range []string{"published_at", "projected_at"} {
			a, b := published(out[i][k]), published(out[j][k])
			if !a.Equal(b) {
				return a.After(b)
			}
		}
		return str(out[i]["tracker_name"]) < str(out[j]["tracker_name"])
	})
	return out[:min(len(out), max(1, min(100, f.Limit)))], nil
}
