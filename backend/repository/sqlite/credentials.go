package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/usecase/credentials"
)

func (q *Queue) scanCredential(row interface{ Scan(...any) error }) (credentials.Credential, error) {
	var c credentials.Credential
	var tok, sec, desc, created, updated sql.NullString
	if err := row.Scan(&c.ID, &c.Name, &c.Type, &tok, &sec, &desc, &created, &updated); err != nil {
		return credentials.Credential{}, err
	}
	if tok.Valid && tok.String != "" {
		plain, err := q.decryptSecret(tok.String)
		if err != nil {
			return credentials.Credential{}, err
		}
		c.Token = plain
	}
	c.Secrets = map[string]any{}
	if sec.Valid && sec.String != "" {
		var rawObj any
		if err := json.Unmarshal([]byte(sec.String), &rawObj); err == nil && rawObj != nil {
			dec, err := q.decryptNestedStrings(rawObj)
			if err != nil {
				return credentials.Credential{}, err
			}
			if m, ok := dec.(map[string]any); ok {
				c.Secrets = m
			}
		}
	}
	if c.Token != "" {
		if _, exists := c.Secrets["token"]; !exists {
			c.Secrets["token"] = c.Token
		}
	}
	if desc.Valid {
		d := desc.String
		c.Description = &d
	}
	if created.Valid && created.String != "" {
		if _, norm, err := legacyTime(created.String); err == nil {
			c.CreatedAt = norm
		} else {
			c.CreatedAt = created.String
		}
	}
	if updated.Valid && updated.String != "" {
		if _, norm, err := legacyTime(updated.String); err == nil {
			c.UpdatedAt = norm
		} else {
			c.UpdatedAt = updated.String
		}
	}
	return c, nil
}

func (q *Queue) CountCredentials(ctx context.Context) (int, error) {
	var total int
	err := q.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM credentials`).Scan(&total)
	return total, err
}

func (q *Queue) ListCredentialsPaginated(ctx context.Context, skip, limit int) ([]credentials.Credential, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT id,name,type,token,secrets,description,created_at,updated_at FROM credentials ORDER BY created_at DESC LIMIT ? OFFSET ?`, limit, skip)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []credentials.Credential{}
	for rows.Next() {
		c, err := q.scanCredential(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (q *Queue) GetCredential(ctx context.Context, id int64) (*credentials.Credential, error) {
	row := q.db.QueryRowContext(ctx, `SELECT id,name,type,token,secrets,description,created_at,updated_at FROM credentials WHERE id=?`, id)
	c, err := q.scanCredential(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (q *Queue) GetCredentialByName(ctx context.Context, name string) (*credentials.Credential, error) {
	row := q.db.QueryRowContext(ctx, `SELECT id,name,type,token,secrets,description,created_at,updated_at FROM credentials WHERE name=?`, name)
	c, err := q.scanCredential(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func getCredentialReferencesQuery(ctx context.Context, db interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, c credentials.Credential) (credentials.References, error) {
	refs := credentials.References{
		DeploymentEnvironments:  []map[string]any{},
		AggregateTrackerSources: []map[string]any{},
		Trackers:                []map[string]any{},
	}
	if rows, err := db.QueryContext(ctx, `SELECT id,name,type FROM deployment_environments WHERE credential_id=? ORDER BY name`, c.ID); err == nil {
		for rows.Next() {
			var id int64
			var name, typ string
			if err := rows.Scan(&id, &name, &typ); err != nil {
				rows.Close()
				return refs, err
			}
			refs.DeploymentEnvironments = append(refs.DeploymentEnvironments, map[string]any{"id": id, "name": name, "type": typ})
		}
		rows.Close()
	}
	if rows, err := db.QueryContext(ctx, `SELECT ats.id,ats.source_key,ats.source_type,ats.aggregate_tracker_id,at.name FROM aggregate_tracker_sources ats JOIN aggregate_trackers at ON at.id=ats.aggregate_tracker_id WHERE ats.credential_name=? ORDER BY at.name,ats.source_rank,ats.source_key`, c.Name); err == nil {
		for rows.Next() {
			var id, tid int64
			var key, typ, tname string
			if err := rows.Scan(&id, &key, &typ, &tid, &tname); err != nil {
				rows.Close()
				return refs, err
			}
			refs.AggregateTrackerSources = append(refs.AggregateTrackerSources, map[string]any{
				"id": id, "name": key, "type": typ, "tracker_id": tid, "tracker_name": tname,
			})
		}
		rows.Close()
	}
	if rows, err := db.QueryContext(ctx, `SELECT name,type FROM trackers WHERE credential_name=? ORDER BY name`, c.Name); err == nil {
		for rows.Next() {
			var name, typ string
			if err := rows.Scan(&name, &typ); err != nil {
				rows.Close()
				return refs, err
			}
			refs.Trackers = append(refs.Trackers, map[string]any{"name": name, "type": typ})
		}
		rows.Close()
	}
	return refs, nil
}

func (q *Queue) GetCredentialReferences(ctx context.Context, c credentials.Credential) (credentials.References, error) {
	return getCredentialReferencesQuery(ctx, q.db, c)
}

func (q *Queue) GetDeploymentEnvironmentCountsByCredentialIDs(ctx context.Context, ids []int64) (map[int64]int, error) {
	out := map[int64]int{}
	if len(ids) == 0 {
		return out, nil
	}
	ph := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		ph[i] = "?"
		args[i] = id
	}
	rows, err := q.db.QueryContext(ctx, `SELECT credential_id,COUNT(*) FROM deployment_environments WHERE credential_id IN (`+strings.Join(ph, ",")+`) GROUP BY credential_id`, args...)
	if err != nil {
		return out, nil
	}
	defer rows.Close()
	for rows.Next() {
		var cid int64
		var cnt int
		if err := rows.Scan(&cid, &cnt); err != nil {
			return nil, err
		}
		out[cid] = cnt
	}
	return out, rows.Err()
}

func (q *Queue) CreateCredential(ctx context.Context, c credentials.Credential) (int64, error) {
	if !credentials.IsValidType(c.Type) {
		return 0, credentials.BadInput("Invalid credential type")
	}
	credentials.NormalizeTokenSecret(&c)
	if err := credentials.ValidateRepository(&c, nil); err != nil {
		return 0, err
	}
	if c.Type == "ssh" {
		if err := credentials.ValidateSSHSecrets(c.Secrets); err != nil {
			return 0, err
		}
	}
	encTok, err := q.encryptSecret(c.Token)
	if err != nil {
		return 0, err
	}
	encSecObj, err := q.encryptNestedStrings(c.Secrets)
	if err != nil {
		return 0, err
	}
	encSecBytes, err := json.Marshal(encSecObj)
	if err != nil {
		return 0, err
	}
	var id int64
	err = q.transaction(ctx, func(tx *sql.Tx) error {
		var dup int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM credentials WHERE name=?`, c.Name).Scan(&dup); err != nil {
			return err
		}
		if dup > 0 {
			return credentials.ErrNameExists
		}
		now := time.Now().Local().Format("2006-01-02T15:04:05.000000")
		res, err := tx.ExecContext(ctx, `INSERT INTO credentials(name,type,token,secrets,description,created_at,updated_at) VALUES(?,?,?,?,?,?,?)`,
			c.Name, c.Type, encTok, string(encSecBytes), c.Description, now, now)
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		return err
	})
	return id, err
}

func (q *Queue) UpdateCredential(ctx context.Context, id int64, patch credentials.UpdatePatch) (string, error) {
	var updatedName string
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		row := tx.QueryRowContext(ctx, `SELECT id,name,type,token,secrets,description,created_at,updated_at FROM credentials WHERE id=?`, id)
		existing, err := q.scanCredential(row)
		if errors.Is(err, sql.ErrNoRows) {
			return credentials.ErrNotFound
		}
		if err != nil {
			return err
		}
		nextType := existing.Type
		if patch.Type != nil {
			if !credentials.IsValidType(*patch.Type) {
				return credentials.BadInput("Invalid credential type")
			}
			nextType = *patch.Type
		}
		if existing.Type == "ssh" && nextType != "ssh" {
			refs, err := getCredentialReferencesQuery(ctx, tx, existing)
			if err != nil {
				return err
			}
			if refs.HasAny() {
				return credentials.BadInput("Referenced SSH credentials cannot change type")
			}
		}
		nextToken := existing.Token
		if patch.HasToken && patch.Token != nil && *patch.Token != "" {
			nextToken = *patch.Token
		}
		nextSecrets := existing.Secrets
		if patch.HasSecrets && patch.Secrets != nil {
			if existing.Type == "ssh" {
				merged := make(map[string]any, len(existing.Secrets)+len(patch.Secrets))
				for k, v := range existing.Secrets {
					merged[k] = v
				}
				for k, v := range patch.Secrets {
					if s, ok := v.(string); ok && s == "" {
						continue
					}
					merged[k] = v
				}
				if merged["auth_method"] == "password" {
					delete(merged, "private_key")
					delete(merged, "passphrase")
				} else {
					delete(merged, "password")
				}
				nextSecrets = merged
			} else if credentials.HasInstance(existing.Type) || existing.Type == "github" {
				nextSecrets = make(map[string]any, len(existing.Secrets)+len(patch.Secrets))
				maps.Copy(nextSecrets, existing.Secrets)
				maps.Copy(nextSecrets, patch.Secrets)
				if instance, changed := patch.Secrets["instance"].(string); existing.Type == "gitlab" && changed && patch.Secrets["registry"] == nil {
					if base, err := credentials.RepositoryBase("gitlab", instance, true); err == nil && base != existing.Secrets["instance"] {
						delete(nextSecrets, "registry")
					}
				}
			} else {
				nextSecrets = patch.Secrets
			}
		}
		nextDesc := existing.Description
		if patch.HasDescription {
			nextDesc = patch.Description
		}
		next := credentials.Credential{
			ID:          existing.ID,
			Name:        existing.Name,
			Type:        nextType,
			Token:       nextToken,
			Secrets:     nextSecrets,
			Description: nextDesc,
		}
		credentials.NormalizeTokenSecret(&next)
		if err := credentials.ValidateRepository(&next, &existing); err != nil {
			return err
		}
		if next.Type == "ssh" {
			if err := credentials.ValidateSSHSecrets(next.Secrets); err != nil {
				return err
			}
		}
		encTok, err := q.encryptSecret(next.Token)
		if err != nil {
			return err
		}
		encSecObj, err := q.encryptNestedStrings(next.Secrets)
		if err != nil {
			return err
		}
		encSecBytes, err := json.Marshal(encSecObj)
		if err != nil {
			return err
		}
		if credentials.HasInstance(next.Type) && patch.HasSecrets && next.Secrets["instance"] != nil {
			if err := q.checkCredentialReferences(ctx, tx, next, string(encSecBytes)); err != nil {
				return err
			}
		}
		now := time.Now().Local().Format("2006-01-02T15:04:05.000000")
		if _, err := tx.ExecContext(ctx, `UPDATE credentials SET type=?,token=?,secrets=?,description=?,updated_at=? WHERE id=?`,
			next.Type, encTok, string(encSecBytes), next.Description, now, id); err != nil {
			return err
		}
		updatedName = existing.Name
		return nil
	})
	return updatedName, err
}

func (q *Queue) DeleteCredential(ctx context.Context, id int64) (string, error) {
	var name string
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		row := tx.QueryRowContext(ctx, `SELECT id,name,type,token,secrets,description,created_at,updated_at FROM credentials WHERE id=?`, id)
		existing, err := q.scanCredential(row)
		if errors.Is(err, sql.ErrNoRows) {
			return credentials.ErrNotFound
		}
		if err != nil {
			return err
		}
		refs, err := getCredentialReferencesQuery(ctx, tx, existing)
		if err != nil {
			return err
		}
		if refs.HasAny() {
			return &credentials.InUseError{References: refs, Counts: refs.Counts()}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM credentials WHERE id=?`, id); err != nil {
			return err
		}
		name = existing.Name
		return nil
	})
	return name, err
}
