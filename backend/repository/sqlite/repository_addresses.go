package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/dalamudx/ReleaseTracker/backend/usecase/credentials"
	uc "github.com/dalamudx/ReleaseTracker/backend/usecase/trackermgmt"
)

func addressKey(kind string) string {
	switch kind {
	case "container":
		return "registry"
	case "helm":
		return "repo"
	default:
		return "instance"
	}
}

func sourceBase(kind, value string, authenticated bool) (string, error) {
	if value == "" {
		switch kind {
		case "gitlab":
			value = "https://gitlab.com"
		case "gitea":
			value = "https://gitea.com"
		case "forgejo":
			value = "https://codeberg.org"
		}
	}
	return credentials.RepositoryBase(kind, value, authenticated)
}

// Only decrypt the address fields. The directory never reads token or password values.
func (q *Queue) repositoryOption(kind, raw string) (credentials.RepositoryOption, error) {
	out := credentials.RepositoryOption{Type: kind}
	if raw == "" || (!credentials.HasInstance(kind) && kind != "github") {
		return out, nil
	}
	var fields struct{ Instance, Registry string }
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		return out, err
	}
	if fields.Instance != "" && credentials.HasInstance(kind) {
		plain, err := q.decryptSecret(fields.Instance)
		if err != nil {
			return out, err
		}
		out.Instance, err = credentials.RepositoryBase(kind, plain, true)
		if err != nil {
			return out, err
		}
	}
	if fields.Registry != "" && (kind == "gitlab" || kind == "github") {
		plain, err := q.decryptSecret(fields.Registry)
		if err != nil {
			return out, err
		}
		out.Registry, err = credentials.RepositoryBase("container", plain, true)
		if err != nil {
			return out, err
		}
	}
	return out, nil
}

func (q *Queue) RepositoryDirectory(ctx context.Context) (credentials.RepositoryDirectory, error) {
	out := credentials.RepositoryDirectory{Items: []credentials.RepositoryOption{}, Addresses: []credentials.RepositoryAddress{}}
	rows, err := q.db.QueryContext(ctx, `SELECT id,name,type,secrets FROM credentials WHERE type IN ('github','github_enterprise','gitlab','gitea','forgejo','gitee','gitcode','cnb','docker','helm') ORDER BY name`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name, kind string
		var raw sql.NullString
		if err := rows.Scan(&id, &name, &kind, &raw); err != nil {
			return out, err
		}
		item, err := q.repositoryOption(kind, raw.String)
		if err != nil {
			return out, err
		}
		item.ID, item.Name = id, name
		out.Items = append(out.Items, item)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	rows, err = q.db.QueryContext(ctx, `SELECT source_type,coalesce(CASE source_type WHEN 'container' THEN json_extract(source_config,'$.registry') WHEN 'helm' THEN json_extract(source_config,'$.repo') ELSE json_extract(source_config,'$.instance') END,''),count(*) FROM aggregate_tracker_sources WHERE source_type IN ('github','gitlab','gitea','forgejo','container','helm') AND json_valid(source_config) GROUP BY 1,2 ORDER BY 3 DESC,2`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	seen := map[[2]string]int{}
	for rows.Next() {
		var a credentials.RepositoryAddress
		if err := rows.Scan(&a.Type, &a.Address, &a.Count); err != nil {
			return out, err
		}
		a.Address, err = sourceBase(a.Type, a.Address, false)
		if err != nil {
			continue
		}
		key := [2]string{a.Type, a.Address}
		if i, ok := seen[key]; ok {
			out.Addresses[i].Count += a.Count
			continue
		}
		seen[key] = len(out.Addresses)
		out.Addresses = append(out.Addresses, a)
	}
	return out, rows.Err()
}

func (q *Queue) checkSourceCredential(source, address, kind, secrets string) error {
	invalid := &uc.Invalid{Path: "credential_name", Problem: "missing or incompatible source credential"}
	if !uc.AcceptsCredential(source, kind) && !(source == "github" && kind == "github_enterprise") {
		return invalid
	}
	option, err := q.repositoryOption(kind, secrets)
	if err != nil {
		return invalid
	}
	bound := option.Instance
	if source == "github" {
		if kind == "github" {
			bound = "https://github.com"
		} else if bound == "" || bound == "https://github.com" {
			return invalid
		}
	}
	if source == "container" && kind != "docker" {
		bound = option.Registry
		if option.Instance != "" && bound == "" {
			return invalid
		}
	}
	if bound == "" {
		return nil
	}
	base, err := sourceBase(source, address, true)
	if err != nil || base != bound {
		return &uc.Invalid{Path: "credential_name", Problem: "credential does not match the repository address"}
	}
	return nil
}

func (q *Queue) checkCredentialReferences(ctx context.Context, tx *sql.Tx, c credentials.Credential, encrypted string) error {
	rows, err := tx.QueryContext(ctx, `SELECT source_type,source_config FROM aggregate_tracker_sources WHERE credential_name=?`, c.Name)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var kind, raw, address string
		if err := rows.Scan(&kind, &raw); err != nil {
			return err
		}
		var cfg map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
			return err
		}
		_ = json.Unmarshal(cfg[addressKey(kind)], &address)
		if q.checkSourceCredential(kind, address, c.Type, encrypted) != nil {
			return credentials.BadInput("Address conflicts with an existing tracker source")
		}
	}
	return rows.Err()
}
