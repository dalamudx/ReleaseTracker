package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/version"
)

type auditItem struct {
	version.Candidate
	id                          int64
	group, artifact, appVersion string
	pre, protected              bool
}
type auditHistory struct {
	auditItem
	aliases []auditItem
}
type quotaChannel struct {
	channelColumn
	kind string
}

func currentAuditIDs(ctx context.Context, tx *sql.Tx, tracker int64) (map[int64]bool, error) {
	ids := map[int64]bool{}
	selections, err := loadSelections(ctx, tracker, tx.QueryContext)
	if err != nil {
		return nil, err
	}
	if len(selections) > 0 {
		for _, s := range selections {
			if !s.Enabled || s.Payload == nil {
				continue
			}
			_, id, _, err := snapshotAuditReference(ctx, tx.QueryRowContext, tracker, s)
			if err != nil {
				return nil, err
			}
			if id != nil {
				ids[*id] = true
			}
		}
		return ids, nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT c.tracker_release_history_id FROM tracker_current_releases c WHERE c.aggregate_tracker_id=? AND NOT EXISTS(SELECT 1 FROM source_inventory_scans i JOIN aggregate_tracker_sources s ON s.id=i.tracker_source_id WHERE s.aggregate_tracker_id=c.aggregate_tracker_id)`, tracker)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		ids[id] = true
	}
	return ids, rows.Err()
}

// Both queries deliberately preserve the release's stable input order for tied ranks.
func readAuditHistory(ctx context.Context, tx *sql.Tx, tracker int64) ([]auditHistory, error) {
	current, err := currentAuditIDs(ctx, tx, tracker)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT h.id,s.tracker_source_id,s.source_type,s.tag_name,s.version,
 coalesce(json_extract(s.raw_payload,'$.chartVersion'),''),coalesce(json_extract(s.raw_payload,'$.appVersion'),''),
 coalesce(json_extract(s.raw_payload,'$.channel_name'),''),s.prerelease,coalesce(s.commit_sha,''),
 coalesce(nullif(lower(trim(h.digest)),''),s.commit_sha,''),
 EXISTS(SELECT 1 FROM tracker_release_history m WHERE m.merged_into_tracker_release_history_id=h.id)
 FROM tracker_release_history h JOIN source_release_history s ON s.id=h.primary_source_release_history_id
 WHERE h.aggregate_tracker_id=? AND h.merged_into_tracker_release_history_id IS NULL ORDER BY h.created_at DESC,h.id DESC`, tracker)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []auditHistory
	index := map[int64]int{}
	for rows.Next() {
		var h auditHistory
		if err = rows.Scan(&h.id, &h.Source, &h.Kind, &h.Tag, &h.Version, &h.ChartVersion, &h.appVersion, &h.group, &h.pre, &h.Identity, &h.artifact, &h.protected); err != nil {
			return nil, err
		}
		h.protected = h.protected || current[h.id]
		index[h.id] = len(items)
		items = append(items, h)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	rows, err = tx.QueryContext(ctx, `SELECT h.id,a.tracker_source_id,s.source_type,a.alias,s.prerelease,coalesce(lower(trim(s.digest)),'')
 FROM tracker_release_history h JOIN tracker_release_history_sources l ON l.tracker_release_history_id=h.id
 JOIN source_release_aliases a ON a.source_release_history_id=l.source_release_history_id
 JOIN source_release_history s ON s.id=a.source_release_history_id
 WHERE h.aggregate_tracker_id=? AND h.merged_into_tracker_release_history_id IS NULL ORDER BY a.last_observed_at DESC,a.normalized_alias ASC`, tracker)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var a auditItem
		if err = rows.Scan(&a.id, &a.Source, &a.Kind, &a.Tag, &a.pre, &a.Identity); err != nil {
			return nil, err
		}
		i, ok := index[a.id]
		if !ok {
			return nil, errors.New("missing primary audit history")
		}
		a.Version = a.Tag
		a.appVersion = items[i].appVersion
		if a.Kind == "helm" {
			a.ChartVersion = a.Tag
		}
		items[i].aliases = append(items[i].aliases, a)
	}
	return items, rows.Err()
}
func retentionChannels(ctx context.Context, tx *sql.Tx, tracker int64) ([]quotaChannel, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id,source_type,source_config FROM aggregate_tracker_sources WHERE aggregate_tracker_id=? AND enabled=1 ORDER BY source_rank,id`, tracker)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cols []quotaChannel
	for rows.Next() {
		var id int64
		var kind, raw string
		if err = rows.Scan(&id, &kind, &raw); err != nil {
			return nil, err
		}
		cs, err := channelColumns(raw, id)
		if err != nil {
			return nil, err
		}
		for _, c := range cs {
			if c.Enabled {
				cols = append(cols, quotaChannel{c, kind})
			}
		}
	}
	return cols, rows.Err()
}

type rankedAudit struct {
	auditItem
	key version.OrderKey
}

var auditDockerTag = regexp.MustCompile(`^([0-9]+)\.([0-9]+)(?:\.([0-9]+))?([.\-].*)?$`)

func displayPriority(c version.Candidate) int {
	tag := version.NormalizeTag(c.Tag)
	m := auditDockerTag.FindStringSubmatch(tag)
	n := 0
	if m != nil {
		if m[3] != "" {
			n += 2
		}
		if m[4] == "" {
			n++
		}
	}
	if tag == version.NormalizeTag(c.Version) {
		return 12 + n
	}
	switch strings.ToLower(c.Tag) {
	case "latest", "stable", "edge", "nightly", "main":
		return 4
	}
	if m != nil {
		return 8 + n
	}
	return 0
}
func retainedTop(items []rankedAudit, limit int) ([]rankedAudit, error) {
	unique := make([]rankedAudit, 0, len(items))
	seen := map[string]int{}
	for _, c := range items {
		key := strings.TrimSpace(c.Identity)
		v := strings.TrimSpace(c.Version)
		if c.Kind == "helm" {
			v = strings.TrimSpace(c.appVersion)
			if v == "" {
				return nil, errors.New("missing audit app version")
			}
			if c.ChartVersion != "" {
				v = strings.TrimSpace(c.ChartVersion)
			}
		}
		if v == "" {
			return nil, errors.New("missing audit version")
		}
		if key == "" {
			key = v
		}
		key = strings.ToLower(key)
		if i, ok := seen[key]; ok {
			if c.Kind != "container" || displayPriority(c.Candidate) >= displayPriority(unique[i].Candidate) {
				unique[i] = c
			}
			continue
		}
		seen[key] = len(unique)
		unique = append(unique, c)
	}
	slices.SortStableFunc(unique, func(a, b rankedAudit) int { return b.key.CompareHistory(a.key) })
	return unique[:min(limit, len(unique))], nil
}

type quotaBucket struct {
	Source int64
	Key    string
	Count  int
}
type quotaPlan struct {
	Remove    []int64
	Channels  []quotaBucket
	Protected int
}

func planAuditQuota(history []auditHistory, cols []quotaChannel, refs taskReferences, limit int) (quotaPlan, error) {
	var plan quotaPlan
	if limit < 1 || limit > 1000 || refs.ids == nil || refs.artifacts == nil {
		return plan, errors.New("missing or invalid retention policy")
	}
	keep := map[int64]bool{}
	quota := map[int64]bool{}
	for _, h := range history {
		if h.protected || refs.ids[h.id] || refs.artifacts[h.artifact] {
			keep[h.id] = true
		}
	}
	if len(history) == 0 {
		return plan, nil
	}
	for _, c := range cols {
		var bucket []rankedAudit
		for _, h := range history {
			var best *rankedAudit
			matchedSource := false
			consider := func(a auditItem) error {
				if a.Source != c.Source {
					return nil
				}
				matchedSource = true
				if c.ruleErr != nil {
					keep[h.id] = true
					return nil
				}
				ok, err := aliasMatches(c.channelColumn, c.kind, a.Tag, a.pre)
				if err != nil || !ok {
					return err
				}
				key, err := a.AuditKey(c.rules.Include)
				if err != nil {
					return err
				}
				if best == nil || key.CompareHistory(best.key) > 0 {
					best = &rankedAudit{a, key}
				}
				return nil
			}
			for _, a := range h.aliases {
				if err := consider(a); err != nil {
					return plan, err
				}
			}
			if !matchedSource {
				if err := consider(h.auditItem); err != nil {
					return plan, err
				}
			}
			if best != nil {
				bucket = append(bucket, *best)
			}
		}
		top, err := retainedTop(bucket, limit)
		if err != nil {
			return plan, err
		}
		for _, item := range top {
			quota[item.id] = true
			keep[item.id] = true
		}
		plan.Channels = append(plan.Channels, quotaBucket{c.Source, c.Key, len(top)})
	}
	if len(cols) == 0 {
		type group struct {
			source int64
			name   string
		}
		groups := map[group][]rankedAudit{}
		for _, h := range history {
			name := strings.TrimSpace(h.group)
			if name == "" {
				name = "__default__"
			}
			k := group{h.Source, name}
			groups[k] = append(groups[k], rankedAudit{h.auditItem, h.LegacyAuditKey()})
		}
		for _, bucket := range groups {
			top, err := retainedTop(bucket, limit)
			if err != nil {
				return plan, err
			}
			for _, c := range top {
				keep[c.id] = true
			}
		}
	}
	plan.Protected = len(keep) - len(quota)
	for _, h := range history {
		if !keep[h.id] {
			plan.Remove = append(plan.Remove, h.id)
		}
	}
	return plan, nil
}
