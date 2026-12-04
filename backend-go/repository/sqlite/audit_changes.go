package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
)

func auditHistoryKey(kind string, c selection.Candidate) (string, error) {
	v := strings.TrimSpace(c.Version)
	if kind == "helm" {
		if c.AppVersion == nil || strings.TrimSpace(*c.AppVersion) == "" {
			return "", errors.New("missing_app_version")
		}
		v = strings.TrimSpace(*c.AppVersion)
		if c.ChartVersion != nil && strings.TrimSpace(*c.ChartVersion) != "" {
			v = strings.TrimSpace(*c.ChartVersion)
		}
	}
	if v == "" || c.Tag == "" {
		return "", errors.New("missing_release_version")
	}
	if c.Commit != nil && strings.TrimSpace(*c.Commit) != "" {
		v = strings.TrimSpace(*c.Commit)
	}
	return strings.ToLower(v), nil
}

func sameOptional(a, b *string) bool { return a == b || a != nil && b != nil && *a == *b }
func auditArtifact(c selection.Candidate) *string {
	if c.Digest != nil && *c.Digest != "" {
		return c.Digest
	}
	return c.Commit
}

func historyQuota(ctx context.Context, tx *sql.Tx) (int, error) {
	var raw string
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT value FROM settings WHERE key='system.release_history_retention_count'),'')`).Scan(&raw); err != nil {
		return 0, err
	}
	quota, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || quota < 1 || quota > 1000 {
		return 20, nil
	}
	return quota, nil
}

// Read the pre-fetch ledger: calling this after saveCandidates hides real artifact changes.
func auditChanges(ctx context.Context, tx *sql.Tx, source int64, kind string, in []selection.Candidate) ([]selection.Candidate, error) {
	quota, err := historyQuota(ctx, tx)
	if err != nil {
		return nil, err
	}
	var pruned bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tracker_release_history_tombstones h WHERE h.aggregate_tracker_id=s.aggregate_tracker_id AND h.retention_count=?) FROM aggregate_tracker_sources s WHERE s.id=? AND s.source_type=?`, quota, source, kind).Scan(&pruned); err != nil {
		return nil, err
	}
	out := make([]selection.Candidate, 0, len(in))
	for _, c := range in {
		key, err := auditHistoryKey(kind, c)
		if err != nil {
			return nil, err
		}
		if pruned {
			var known bool
			var payload *string
			var confirmed sql.NullBool
			err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM source_release_history WHERE tracker_source_id=? AND immutable_key=?),p.payload,p.confirmed FROM (SELECT 1) LEFT JOIN source_current_candidates p ON p.tracker_source_id=? AND p.tag_name=?`, source, key, source, c.Tag).Scan(&known, &payload, &confirmed)
			if err != nil {
				return nil, err
			}
			if !known && payload != nil && confirmed.Bool {
				var previous selection.Candidate
				if err = json.Unmarshal([]byte(*payload), &previous); err != nil || previous.Kind != kind || previous.Tag != c.Tag || previous.Version == "" {
					return nil, errors.New("invalid_candidate")
				}
				if previous.Version == c.Version && sameOptional(previous.ChartVersion, c.ChartVersion) && sameOptional(auditArtifact(previous), auditArtifact(c)) {
					continue
				}
			}
		}
		out = append(out, c)
	}
	return out, nil
}
