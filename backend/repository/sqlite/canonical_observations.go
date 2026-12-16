package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
	"github.com/dalamudx/ReleaseTracker/backend/domain/version"
)

type canonicalMember struct {
	id, rank                   int64
	kind, tag, version, commit string
	published                  time.Time
}

func (m canonicalMember) repo() bool {
	return discovery.IsGit(m.kind)
}
func (m canonicalMember) alias() string {
	if t := strings.TrimSpace(m.tag); t != "" {
		return t
	}
	return strings.TrimSpace(m.version)
}
func (m canonicalMember) precedes(n canonicalMember) bool {
	if m.repo() != n.repo() {
		return m.repo()
	}
	if m.rank != n.rank {
		return m.rank < n.rank
	}
	if !m.published.Equal(n.published) {
		return m.published.After(n.published)
	}
	return m.id < n.id
}

func canonicalGroups(members []canonicalMember) (map[string][]canonicalMember, error) {
	groups := map[string][]canonicalMember{}
	repoKeys := map[string]bool{}
	images := map[string][]canonicalMember{}
	for _, m := range members {
		key := strings.ToLower(strings.TrimSpace(m.commit))
		if key == "" {
			key = strings.ToLower(strings.TrimSpace(m.version))
		}
		if m.repo() {
			key = strings.ToLower(version.NormalizeTag(m.alias()))
			repoKeys[key] = true
		}
		if key == "" {
			return nil, errors.New("empty_canonical_identity")
		}
		if m.kind == "container" {
			images[key] = append(images[key], m)
		} else {
			groups[key] = append(groups[key], m)
		}
	}
	for digest, image := range images {
		matches := map[string]bool{}
		for _, m := range image {
			alias := m.alias()
			switch strings.ToLower(alias) {
			case "latest", "stable", "dev", "main", "master", "edge", "nightly":
				continue
			}
			key := strings.ToLower(version.NormalizeTag(alias))
			if repoKeys[key] {
				matches[key] = true
			}
		}
		key := digest
		if len(matches) == 1 {
			for k := range matches {
				key = k
			}
		}
		groups[key] = append(groups[key], image...)
	}
	return groups, nil
}
func rebuildCanonical(ctx context.Context, tx *sql.Tx, tracker int64, stamp string) error {
	rows, err := tx.QueryContext(ctx, `SELECT o.id,s.source_rank,s.source_type,o.tag_name,o.version,coalesce(o.commit_sha,''),o.published_at FROM source_release_observations o JOIN aggregate_tracker_sources s ON s.id=o.tracker_source_id WHERE s.aggregate_tracker_id=?`, tracker)
	if err != nil {
		return err
	}
	defer rows.Close()
	var members []canonicalMember
	for rows.Next() {
		var m canonicalMember
		var at *string
		if err = rows.Scan(&m.id, &m.rank, &m.kind, &m.tag, &m.version, &m.commit, &at); err != nil {
			return err
		}
		m.published = time.Unix(0, 0)
		if at != nil && *at != "" {
			m.published, _, err = legacyTime(*at)
			if err != nil {
				return err
			}
		}
		members = append(members, m)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	rows.Close()
	groups, err := canonicalGroups(members)
	if err != nil {
		return err
	}
	keys := slices.Sorted(maps.Keys(groups))
	list, err := json.Marshal(keys)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM canonical_releases WHERE aggregate_tracker_id=? AND canonical_key NOT IN (SELECT value FROM json_each(?))`, tracker, string(list)); err != nil {
		return err
	}
	for _, key := range keys {
		group := groups[key]
		primary := group[0]
		ids := make([]int64, 0, len(group))
		for _, m := range group {
			ids = append(ids, m.id)
			if m.precedes(primary) {
				primary = m
			}
		}
		v := primary.version
		normalized := version.NormalizeTag(v)
		if normalized == "" {
			return errors.New("empty_display_version")
		}
		if normalized == key {
			v = key
		}
		var id int64
		err = tx.QueryRowContext(ctx, `UPDATE canonical_releases SET (version,name,tag_name,published_at,url,changelog_url,prerelease,body,primary_observation_id,updated_at)=(SELECT ?,name,tag_name,published_at,url,changelog_url,coalesce(prerelease,0),body,id,updated_at FROM source_release_observations WHERE id=?) WHERE aggregate_tracker_id=? AND canonical_key=? RETURNING id`, v, primary.id, tracker, key).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			err = tx.QueryRowContext(ctx, `INSERT INTO canonical_releases(aggregate_tracker_id,canonical_key,version,name,tag_name,published_at,url,changelog_url,prerelease,body,primary_observation_id,created_at,updated_at) SELECT ?,?,?,name,tag_name,published_at,url,changelog_url,coalesce(prerelease,0),body,id,?,updated_at FROM source_release_observations WHERE id=? RETURNING id`, tracker, key, v, stamp, primary.id).Scan(&id)
		}
		if err != nil {
			return err
		}
		data, err := json.Marshal(ids)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM canonical_release_observations WHERE canonical_release_id=? AND source_release_observation_id NOT IN (SELECT value FROM json_each(?))`, id, string(data)); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO canonical_release_observations(canonical_release_id,source_release_observation_id,contribution_kind,created_at) SELECT ?,value,CASE WHEN value=? THEN 'primary' ELSE 'supporting' END,? FROM json_each(?) WHERE true ON CONFLICT(canonical_release_id,source_release_observation_id) DO UPDATE SET contribution_kind=excluded.contribution_kind`, id, primary.id, stamp, string(data)); err != nil {
			return err
		}
	}
	return nil
}
