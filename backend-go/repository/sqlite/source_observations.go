package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
)

// Replace a source's current observations, not its audit history or channel inventory.
func replaceSourceObservations(ctx context.Context, tx *sql.Tx, parent, source int64, items []selection.Candidate, observed, stamp string) ([]int64, error) {
	var key, kind string
	if err := tx.QueryRowContext(ctx, `SELECT source_key,source_type FROM aggregate_tracker_sources WHERE id=? AND aggregate_tracker_id=?`, source, parent).Scan(&key, &kind); err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(items))
	for _, c := range items {
		if c.Kind != "" && c.Kind != kind {
			return nil, errors.New("history_source_mismatch")
		}
		v, tag, pub, raw, times := observationFields(parent, key, kind, c)
		if v == "" {
			return nil, errors.New("missing_release_version")
		}
		for k, t := range times {
			raw[k] = t
		}
		var id int64
		var oldV, oldJSON string
		var oldPub, oldCommit *string
		err := tx.QueryRowContext(ctx, `SELECT id,version,published_at,commit_sha,raw_payload FROM source_release_observations WHERE tracker_source_id=? AND source_release_key=?`, source, tag).Scan(&id, &oldV, &oldPub, &oldCommit, &oldJSON)
		newRow := errors.Is(err, sql.ErrNoRows)
		if err != nil && !newRow {
			return nil, err
		}
		if !newRow {
			old, new := normalized(oldCommit), normalized(c.Commit)
			same := old != "" && old == new
			if v == oldV && oldPub != nil && *oldPub != "" && (same || kind == "container" && (old == "" || new == "")) {
				pub = oldPub
			}
			if same && kind == "container" {
				var prev fields
				if err = json.Unmarshal([]byte(oldJSON), &prev); err != nil {
					return nil, err
				}
				for _, k := range []string{"artifact_created_at", "registry_pushed_at", "registry_created_at", "registry_modified_at", "source_created_at"} {
					if val, ok := prev[k]; ok && val != nil && (k == "artifact_created_at" || raw[k] == nil) {
						raw[k] = val
					}
				}
			}
		}
		meta, err := json.Marshal(raw)
		if err != nil {
			return nil, err
		}
		if newRow {
			err = tx.QueryRowContext(ctx, `INSERT INTO source_release_observations(tracker_source_id,source_release_key,name,tag_name,version,published_at,url,changelog_url,prerelease,body,commit_sha,raw_payload,observed_at,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) RETURNING id`, source, tag, c.Name, tag, v, pub, c.URL, c.Changelog, c.Prerelease, c.Body, c.Commit, string(meta), observed, observed, observed).Scan(&id)
		} else {
			_, err = tx.ExecContext(ctx, `UPDATE source_release_observations SET name=?,tag_name=?,version=?,published_at=?,url=?,changelog_url=?,prerelease=?,body=?,commit_sha=?,raw_payload=?,observed_at=?,updated_at=? WHERE id=?`, c.Name, tag, v, pub, c.URL, c.Changelog, c.Prerelease, c.Body, c.Commit, string(meta), observed, observed, id)
		}
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	data, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM source_release_observations WHERE tracker_source_id=? AND id NOT IN (SELECT value FROM json_each(?))`, source, string(data)); err != nil {
		return nil, err
	}
	if err = rebuildCanonical(ctx, tx, parent, stamp); err != nil {
		return nil, err
	}
	return ids, nil
}
