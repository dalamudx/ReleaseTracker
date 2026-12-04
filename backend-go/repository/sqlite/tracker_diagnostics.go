package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/channelrule"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/currentview"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/trackermgmt"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/version"
	"golang.org/x/text/cases"
	"strings"
)

func listedSourceCandidates(ctx context.Context, tx *sql.Tx, id int64, kind string) ([]selection.Candidate, []string, error) {
	rows, e := tx.QueryContext(ctx, `SELECT payload,confirmed FROM source_current_candidates WHERE tracker_source_id=? AND listed=1 ORDER BY tag_name`, id)
	if e != nil {
		return nil, nil, e
	}
	defer rows.Close()
	var candidates []selection.Candidate
	var payloads []string
	for rows.Next() {
		var raw string
		var confirmed bool
		if e = rows.Scan(&raw, &confirmed); e != nil {
			return nil, nil, e
		}
		var c selection.Candidate
		if json.Unmarshal([]byte(raw), &c) != nil || c.Tag == "" || c.Kind != kind {
			return nil, nil, errors.New("invalid_candidate")
		}
		c.Confirmed = &confirmed
		candidates = append(candidates, c)
		payloads = append(payloads, raw)
	}
	return candidates, payloads, rows.Err()
}
func (p *Preview) TrackerDiagnostics(ctx context.Context, name string, id int64, key string, offset, limit int, search string) (fields, error) {
	tx, e := p.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	var tracker int64
	if e = tx.QueryRowContext(ctx, `SELECT id FROM aggregate_trackers WHERE name=?`, name).Scan(&tracker); e == sql.ErrNoRows {
		return nil, currentview.ErrTrackerNotFound
	} else if e != nil {
		return nil, e
	}
	var label, raw, kind string
	if e = tx.QueryRowContext(ctx, `SELECT source_key,source_config,source_type FROM aggregate_tracker_sources WHERE aggregate_tracker_id=? AND id=? AND enabled=1`, tracker, id).Scan(&label, &raw, &kind); e == sql.ErrNoRows {
		return nil, trackermgmt.ErrSourceNotFound
	} else if e != nil {
		return nil, e
	}
	cols, e := channelColumns(raw, id)
	if e != nil {
		return nil, e
	}
	if len(cols) == 0 {
		typ := "release"
		c := channelColumn{Name: "stable", Enabled: true, Key: "default"}
		if kind != "container" {
			c.Type = &typ
		}
		cols = []channelColumn{c}
	}
	for _, ch := range cols {
		if !ch.Enabled || ch.Key != key {
			continue
		}
		if ch.ruleErr != nil {
			return nil, ch.ruleErr
		}
		rules := ch.rules
		pin := version.PinnedAlias(ch.Include)
		items, _, e := listedSourceCandidates(ctx, tx, id, kind)
		if e != nil {
			return nil, e
		}
		var cs []version.Candidate
		for _, c := range items {
			ok, e := rules.Accepts(c.Tag)
			if e != nil {
				return nil, e
			}
			if ok && selection.Eligible(kind, normalized(ch.Type), pin, c.Tag, c.Prerelease) {
				cs = append(cs, version.Candidate{Kind: kind, Tag: c.Tag, Version: c.Version, ChartVersion: normalized(c.ChartVersion), Source: id, Identity: c.Identity(), Name: c.Name})
			}
		}
		d, e := version.Diagnose(cs, rules.Include, pin)
		if e != nil {
			return nil, e
		}
		fold := cases.Fold()
		s := fold.String(strings.TrimSpace(search))
		filtered := []version.DiagnosticRow{}
		for _, row := range d.Rows {
			if strings.Contains(fold.String(row.Tag), s) {
				filtered = append(filtered, row)
			}
		}
		start := min(len(filtered), max(0, offset))
		end := start + min(len(filtered)-start, max(0, limit))
		pattern := func(s string) any {
			if s == "" {
				return nil
			}
			return channelrule.Normalize(s)
		}
		return fields{"source_label": label, "channel_name": ch.Name, "include_pattern": pattern(ch.Include), "exclude_pattern": pattern(ch.Exclude), "candidate_count": len(cs), "affected_count": len(d.Rows), "reason": d.Reason, "ordering_basis": d.Basis, "conflicting_families": d.Families, "items": filtered[start:end], "total": len(filtered)}, nil
	}
	return nil, trackermgmt.ErrChannelNotFound
}
