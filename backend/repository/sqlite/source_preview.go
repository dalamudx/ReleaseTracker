package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
	uc "github.com/dalamudx/ReleaseTracker/backend/usecase/trackermgmt"
)

// PreviewDiscoverySource resolves only the draft's named credential, never persisted tracker state.
func (q *Queue) PreviewDiscoverySource(ctx context.Context, c uc.Config) (discovery.Source, error) {
	draft := c.Sources[0]
	s := discovery.Source{Kind: draft.Kind, Key: draft.Key, Limit: c.Limit, Mode: c.Mode, FallbackTags: c.Fallback}
	var name, kind, token, secrets sql.NullString
	err := q.db.QueryRowContext(ctx, `SELECT c.name,c.type,c.token,c.secrets,COALESCE((SELECT value='true' FROM settings WHERE key='system.oci_registry_redirects_enabled'),0)
 FROM (SELECT ? AS credential_name) draft LEFT JOIN credentials c ON c.name=draft.credential_name`, draft.Credential).Scan(&name, &kind, &token, &secrets, &s.AllowRedirects)
	if err != nil {
		return discovery.Source{}, err
	}
	if draft.Credential != nil && !uc.AcceptsCredential(s.Kind, kind.String) {
		return discovery.Source{}, &uc.Invalid{Path: "credential_name", Problem: "missing or incompatible source credential"}
	}
	s.CredentialName = name.String
	config, err := json.Marshal(draft.Config)
	if err != nil {
		return discovery.Source{}, err
	}
	notes, err := json.Marshal(c.Notes)
	if err != nil {
		return discovery.Source{}, err
	}
	return q.configureSource(s, string(config), string(notes), c.Timeout, name, token, secrets)
}
