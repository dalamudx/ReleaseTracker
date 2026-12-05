package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	domain "github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
)

// ProbeMaterial authenticates against the live database, resolves form overrides and decrypts the selected credential in one transaction. Network I/O begins only after commit.
func (q *Queue) ProbeMaterial(ctx context.Context, token, kind string, body []byte) (domain.Material, error) {
	var m domain.Material
	e := q.transaction(ctx, func(tx *sql.Tx) error {
		if _, e := (identity.Access{Reader: sessionQueries{tx}, Key: []byte(q.jwtSecret)}).Read(ctx, token, true); e != nil {
			return e
		}
		var draft *domain.ProbeDraft
		if json.Unmarshal(body, &draft) != nil || draft == nil {
			return domain.ErrMaterial
		}
		if kind != "kubernetes" && kind != "portainer" {
			return domain.ErrMaterial
		}
		m.Kind = kind
		config := "{}"
		if draft.ID != nil {
			m.ID = *draft.ID
			if e := tx.QueryRowContext(ctx, `SELECT type,config,credential_id FROM runtime_connections WHERE id=?`, m.ID).Scan(&m.Kind, &config, &m.CredentialID); errors.Is(e, sql.ErrNoRows) {
				return domain.ErrConnectionMissing
			} else if e != nil {
				return e
			}
		} else if kind == "kubernetes" && draft.Kind == nil {
			return domain.ErrMaterial
		}
		if draft.Kind != nil {
			m.Kind = *draft.Kind
		}
		if m.Kind != kind {
			return domain.ErrMaterial
		}
		if draft.Config != nil {
			config = string(draft.Config)
		}
		var e error
		m.Config, e = materialJSON(&config)
		if e != nil {
			return e
		}
		if draft.Credential != nil {
			m.CredentialID = nil
			if json.Unmarshal(draft.Credential, &m.CredentialID) != nil {
				return domain.ErrMaterial
			}
		}
		// The release treats null optional strings as absent (including an unset kubeconfig context).
		for _, k := range []string{"namespace", "context", "endpoint_name"} {
			if (kind == "kubernetes" && k != "endpoint_name" || kind == "portainer" && k == "endpoint_name") && m.Config[k] == nil {
				delete(m.Config, k)
			}
		}
		if e = domain.ValidateProbe(m); e != nil {
			return e
		}
		m.Secrets = map[string]any{}
		if m.CredentialID == nil {
			return nil
		}
		var typ string
		var nested, legacy *string
		e = tx.QueryRowContext(ctx, `SELECT type,secrets,token FROM credentials WHERE id=?`, *m.CredentialID).Scan(&typ, &nested, &legacy)
		if errors.Is(e, sql.ErrNoRows) {
			return domain.ErrMissingCredential
		}
		if e != nil {
			return e
		}
		if typ != kind+"_runtime" {
			return domain.ErrCredentialType
		}
		m.Secrets, e = q.runtimeSecrets(nested, legacy)
		return e
	})
	if e != nil {
		return domain.Material{}, e
	}
	return m, nil
}
