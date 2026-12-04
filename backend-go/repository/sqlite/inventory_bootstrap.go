package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/selection"
)

// A newer observation with no digest invalidates an older pointer too; rank before filtering.
const bootstrapPointers = `WITH pointers AS (SELECT a.source_release_history_id,a.alias,a.channel_name,a.normalized_alias,a.last_observed_at,h.digest,row_number() OVER (PARTITION BY a.normalized_alias ORDER BY a.last_observed_at DESC,a.id DESC) AS n FROM source_release_aliases a JOIN source_release_history h ON h.id=a.source_release_history_id AND h.tracker_source_id=a.tracker_source_id WHERE a.tracker_source_id=?) `

func confirmBootstrapPointers(ctx context.Context, tx *sql.Tx, id int64) error {
	_, err := tx.ExecContext(ctx, bootstrapPointers+`UPDATE source_current_candidates AS c SET confirmed=EXISTS(SELECT 1 FROM pointers p WHERE n=1 AND p.alias=c.tag_name AND p.digest!='' AND p.digest=coalesce(nullif(json_extract(c.payload,'$.artifact_digest'),''),json_extract(c.payload,'$.commit_sha'))) WHERE c.tracker_source_id=?`, id, id)
	return err
}

const auditInputRows = `SELECT id,name,tag_name,version,url,prerelease,body,commit_sha,changelog_url,published_at,digest,created_at,first_observed_at,raw_payload FROM source_release_history WHERE tracker_source_id=? ORDER BY published_at DESC,id DESC`

func scanAuditCandidate(history *sql.Rows) (int64, selection.Candidate, error) {
	var h int64
	var c selection.Candidate
	var pub *string
	var raw string
	if err := history.Scan(&h, &c.Name, &c.Tag, &c.Version, &c.URL, &c.Prerelease, &c.Body, &c.Commit, &c.Changelog, &pub, &c.Digest, &c.Created, &c.FirstObserved, &raw); err != nil {
		return 0, c, err
	}
	// Raw payload is source metadata, not authority to override stored identity or audit fields.
	var meta struct {
		App   *string `json:"appVersion"`
		Chart *string `json:"chartVersion"`
		selection.Candidate
	}
	if err := json.Unmarshal([]byte(raw), &meta); err != nil {
		return 0, c, err
	}
	c.AppVersion, c.ChartVersion, c.Channel = meta.App, meta.Chart, meta.Channel
	c.ArtifactCreated, c.RegistryPushed, c.RegistryCreated, c.RegistryModified, c.SourceCreated = meta.ArtifactCreated, meta.RegistryPushed, meta.RegistryCreated, meta.RegistryModified, meta.SourceCreated
	c.OCIVersion, c.OCIRevision, c.OCISource, c.PublishedSource = meta.OCIVersion, meta.OCIRevision, meta.OCISource, meta.PublishedSource
	if pub != nil && *pub != "" {
		v, _, err := legacyTime(*pub)
		if err != nil {
			return 0, c, err
		}
		c.Published = &v
	}
	if c.Digest != nil {
		v := strings.ToLower(strings.TrimSpace(*c.Digest))
		c.Digest = &v
	}
	return h, c, nil
}

// Bootstrap is not a fetch: it creates no runs, audit rows, or registry LIST timestamp.
func bootstrapInventory(ctx context.Context, tx *sql.Tx, id int64, kind, stamp string) error {
	var partial bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM source_current_candidates WHERE tracker_source_id=?) OR EXISTS(SELECT 1 FROM tracker_channel_selections WHERE tracker_source_id=?)`, id, id).Scan(&partial); err != nil {
		return err
	}
	if partial {
		return errInventoryBackfill
	}
	type alias struct {
		tag     string
		channel *string
	}
	refs := map[int64][]alias{}
	latest := map[string]string{}
	rows, err := tx.QueryContext(ctx, bootstrapPointers+`SELECT source_release_history_id,alias,channel_name,n,digest FROM pointers ORDER BY source_release_history_id,last_observed_at DESC,normalized_alias`, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var h, rank int64
		var a alias
		var d *string
		if err = rows.Scan(&h, &a.tag, &a.channel, &rank, &d); err != nil {
			return err
		}
		refs[h] = append(refs[h], a)
		if rank == 1 && d != nil && *d != "" {
			latest[a.tag] = *d
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	rows.Close()
	history, err := tx.QueryContext(ctx, auditInputRows, id)
	if err != nil {
		return err
	}
	defer history.Close()
	var items []selection.Candidate
	for history.Next() {
		h, c, err := scanAuditCandidate(history)
		if err != nil {
			return err
		}
		if len(refs[h]) == 0 {
			items = append(items, c)
			continue
		}
		for _, a := range refs[h] {
			c.Aliases = append(c.Aliases, a.tag)
		}
		for _, a := range refs[h] {
			if (kind == "container" || kind == "helm") && latest[a.tag] != c.Identity() {
				continue
			}
			c.Tag, c.Version, c.Name, c.Channel = a.tag, a.tag, a.tag, a.channel
			items = append(items, c)
		}
	}
	if err = history.Err(); err != nil {
		return err
	}
	history.Close()
	if len(items) == 0 {
		rs, err := tx.QueryContext(ctx, `SELECT name,tag_name,version,url,prerelease,body,commit_sha,published_at,json_extract(raw_payload,'$.appVersion'),json_extract(raw_payload,'$.chartVersion') FROM source_release_observations WHERE tracker_source_id=? ORDER BY published_at DESC,id DESC`, id)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var c selection.Candidate
			var pub *string
			if err = rs.Scan(&c.Name, &c.Tag, &c.Version, &c.URL, &c.Prerelease, &c.Body, &c.Commit, &pub, &c.AppVersion, &c.ChartVersion); err != nil {
				return err
			}
			if pub != nil && *pub != "" {
				v, _, err := legacyTime(*pub)
				if err != nil {
					return err
				}
				c.Published = &v
			}
			items = append(items, c)
		}
		if err = rs.Err(); err != nil {
			return err
		}
		rs.Close()
	}
	if err = saveCandidates(ctx, tx, id, kind, nil, items, stamp); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE source_inventory_scans SET origin='bootstrap' WHERE tracker_source_id=?`, id)
	return err
}
