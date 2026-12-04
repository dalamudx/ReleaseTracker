package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/version"
)

// The caller owns the transaction through inventory, selection and run settlement.
func appendSourceHistory(ctx context.Context, tx *sql.Tx, source, run int64, items []selection.Candidate, stamp string) (map[string]int64, error) {
	var parent int64
	var key, kind string
	if err := tx.QueryRowContext(ctx, `SELECT s.aggregate_tracker_id,s.source_key,s.source_type FROM source_fetch_runs r JOIN aggregate_tracker_sources s ON s.id=r.tracker_source_id WHERE r.id=? AND s.id=? AND r.status='running'`, run, source).Scan(&parent, &key, &kind); err != nil {
		return nil, err
	}
	quota, err := historyQuota(ctx, tx)
	if err != nil {
		return nil, err
	}
	out := map[string]int64{}
	for _, c := range items {
		if c.Kind != "" && c.Kind != kind {
			return nil, errors.New("history_source_mismatch")
		}
		c.Version = strings.TrimSpace(c.Version)
		alias := strings.TrimSpace(c.Tag)
		if alias == "" {
			alias = c.Version
		}
		norm := strings.ToLower(version.NormalizeTag(alias))
		if norm == "" {
			return nil, errors.New("missing_release_alias")
		}
		c.Tag = alias
		identity, err := auditHistoryKey(kind, c)
		if err != nil {
			return nil, err
		}
		var removed bool
		if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tracker_release_history_tombstones WHERE aggregate_tracker_id=? AND identity_key=? AND retention_count>=?)`, parent, identity, quota).Scan(&removed); err != nil {
			return nil, err
		}
		if removed {
			continue
		}
		var id int64
		if kind == "container" && normalized(c.Commit) == "" {
			// A failed manifest lookup is another observation of the known tag, not a new artifact.
			err = tx.QueryRowContext(ctx, `SELECT id FROM source_release_history WHERE tracker_source_id=? AND tag_name=? AND commit_sha IS NOT NULL AND commit_sha!='' LIMIT 1`, source, alias).Scan(&id)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
		}
		if id == 0 {
			id, err = upsertSourceObservation(ctx, tx, parent, source, run, key, kind, identity, stamp, c)
			if err != nil {
				return nil, err
			}
		}
		var aliasID int64
		err = tx.QueryRowContext(ctx, `INSERT INTO source_release_aliases(source_release_history_id,tracker_source_id,alias,normalized_alias,channel_name,first_source_fetch_run_id,last_source_fetch_run_id,first_observed_at,last_observed_at,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(tracker_source_id,source_release_history_id,normalized_alias) DO UPDATE SET alias=excluded.alias,channel_name=excluded.channel_name,last_source_fetch_run_id=excluded.last_source_fetch_run_id,last_observed_at=excluded.last_observed_at,updated_at=excluded.updated_at RETURNING id`, id, source, alias, norm, c.Channel, run, run, stamp, stamp, stamp, stamp).Scan(&aliasID)
		if err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO source_release_alias_run_observations(source_fetch_run_id,source_release_alias_id,observed_at,created_at) VALUES(?,?,?,?)`, run, aliasID, stamp, stamp); err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO source_release_run_observations(source_fetch_run_id,source_release_history_id,observed_at,created_at) VALUES(?,?,?,?)`, run, id, stamp, stamp); err != nil {
			return nil, err
		}
		out[identity] = id
	}
	return out, nil
}
func normalized(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}
func historyTime(t time.Time) string {
	layout := "2006-01-02T15:04:05"
	if t.Nanosecond()/1000 != 0 {
		layout += ".000000"
	}
	return t.Format(layout + "-07:00")
}
func historyDigest(kind string, c selection.Candidate) (digest, algo *string) {
	if kind == "container" || kind == "helm" {
		if d := strings.ToLower(normalized(c.Commit)); d != "" {
			a := "sha256"
			return &d, &a
		}
	}
	return nil, nil
}
func observationFields(parent int64, key, kind string, c selection.Candidate) (v, tag string, pub *string, raw fields, meta map[string]string) {
	v, tag = strings.TrimSpace(c.Version), strings.TrimSpace(c.Tag)
	raw = fields{"aggregate_tracker_id": parent, "source_key": key, "source_type": kind, "channel_name": c.Channel, "published_at_source": c.PublishedSource}
	if kind == "helm" {
		v = normalized(c.AppVersion)
		raw["appVersion"] = v
		if chart := normalized(c.ChartVersion); chart != "" {
			tag = chart
			raw["chartVersion"] = tag
		}
	}
	if tag == "" {
		tag = v
	}
	if c.Published != nil {
		s := historyTime(*c.Published)
		pub = &s
	}
	meta = map[string]string{}
	for k, t := range map[string]*time.Time{"artifact_created_at": c.ArtifactCreated, "registry_pushed_at": c.RegistryPushed, "registry_created_at": c.RegistryCreated, "registry_modified_at": c.RegistryModified, "source_created_at": c.SourceCreated} {
		if t != nil {
			meta[k] = historyTime(t.UTC())
		}
	}
	return v, tag, pub, raw, meta
}
func upsertSourceObservation(ctx context.Context, tx *sql.Tx, parent, source, run int64, key, kind, identity, stamp string, c selection.Candidate) (int64, error) {
	digest, algo := historyDigest(kind, c)
	v, tag, pub, raw, meta := observationFields(parent, key, kind, c)
	for k, p := range map[string]*string{"oci_version": c.OCIVersion, "oci_revision": c.OCIRevision, "oci_source": c.OCISource} {
		if p != nil {
			meta[k] = *p
		}
	}
	for k, v := range meta {
		raw[k] = v
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return 0, err
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO source_release_history(tracker_source_id,first_source_fetch_run_id,source_type,source_release_key,version,digest,digest_algorithm,identity_key,immutable_key,name,tag_name,published_at,url,changelog_url,prerelease,body,commit_sha,raw_payload,first_observed_at,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(tracker_source_id,immutable_key) DO NOTHING`, source, run, kind, tag, v, digest, algo, identity, identity, c.Name, tag, pub, c.URL, c.Changelog, c.Prerelease, c.Body, c.Commit, string(data), stamp, stamp)
	if err != nil {
		return 0, err
	}
	if n, e := result.RowsAffected(); e != nil {
		return 0, e
	} else if n == 1 {
		return result.LastInsertId()
	}
	var id int64
	var oldVersion, oldTag, payload string
	var oldPub, oldCommit *string
	if err = tx.QueryRowContext(ctx, `SELECT id,version,tag_name,published_at,commit_sha,raw_payload FROM source_release_history WHERE tracker_source_id=? AND immutable_key=?`, source, identity).Scan(&id, &oldVersion, &oldTag, &oldPub, &oldCommit, &payload); err != nil {
		return 0, err
	}
	var old fields
	if err = json.Unmarshal([]byte(payload), &old); err != nil || old == nil {
		return 0, errors.New("invalid_source_history_metadata")
	}
	upgrade := kind == "container" && c.ArtifactCreated != nil && old["artifact_created_at"] == nil
	oldSHA, newSHA := normalized(oldCommit), normalized(c.Commit)
	if oldVersion == v && oldPub != nil && *oldPub != "" {
		same := oldSHA != "" && oldSHA == newSHA
		if kind == "container" {
			same = !upgrade && (newSHA == "" || oldSHA == "" || newSHA == oldSHA)
		}
		if same {
			pub = oldPub
		}
	}
	priority := func(ver, tag string) int { return displayPriority(version.Candidate{Version: ver, Tag: tag}) }
	if kind != "container" || priority(v, tag) >= priority(oldVersion, oldTag) {
		for _, k := range []string{"artifact_created_at", "registry_pushed_at", "registry_created_at", "registry_modified_at", "source_created_at", "oci_version", "oci_revision", "oci_source"} {
			if old[k] != nil && (raw[k] == nil || k == "artifact_created_at") {
				raw[k] = old[k]
			}
		}
		data, err = json.Marshal(raw)
		if err != nil {
			return 0, err
		}
		_, err = tx.ExecContext(ctx, `UPDATE source_release_history SET source_release_key=?,version=?,digest=?,digest_algorithm=?,name=?,tag_name=?,published_at=?,url=?,changelog_url=?,prerelease=?,body=?,commit_sha=?,raw_payload=? WHERE id=?`, tag, v, digest, algo, c.Name, tag, pub, c.URL, c.Changelog, c.Prerelease, c.Body, c.Commit, string(data), id)
	} else {
		changed := !sameOptional(pub, oldPub)
		for k, val := range meta {
			if k == "artifact_created_at" && old[k] != nil {
				continue
			}
			if old[k] != val {
				old[k] = val
				changed = true
			}
		}
		if changed {
			data, err = json.Marshal(old)
			if err != nil {
				return 0, err
			}
			_, err = tx.ExecContext(ctx, `UPDATE source_release_history SET published_at=?,raw_payload=? WHERE id=?`, pub, string(data), id)
		}
	}
	return id, err
}
