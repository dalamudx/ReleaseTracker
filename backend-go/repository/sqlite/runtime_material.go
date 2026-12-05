package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"io"
	"strings"
)

type rowQuery func(context.Context, string, ...any) *sql.Row

// RuntimeMaterial resolves the explicitly bound credential within the connection's own SELECT snapshot.
// It is only adapter input: transport validation, remote identity and write admission are separate.
func (q *Queue) RuntimeMaterial(ctx context.Context, id int64) (runtimeconn.Material, error) {
	return q.runtimeMaterial(ctx, q.db.QueryRowContext, id)
}
func (q *Queue) runtimeMaterial(ctx context.Context, query rowQuery, id int64) (runtimeconn.Material, error) {
	var m runtimeconn.Material
	var enabled bool
	var config string
	var inline, credentialKind, token, nested *string
	e := query(ctx, `SELECT r.id,r.type,r.enabled,r.config,r.secrets,r.credential_id,c.type,c.token,c.secrets FROM runtime_connections r LEFT JOIN credentials c ON c.id=r.credential_id WHERE r.id=?`, id).Scan(&m.ID, &m.Kind, &enabled, &config, &inline, &m.CredentialID, &credentialKind, &token, &nested)
	if e != nil {
		return runtimeconn.Material{}, e
	}
	if !enabled {
		return runtimeconn.Material{}, runtimeconn.ErrDisabled
	}
	allowed := map[string]string{"docker": "docker_runtime", "podman": "podman_runtime", "kubernetes": "kubernetes_runtime", "portainer": "portainer_runtime", "ssh": "ssh"}
	required, ok := allowed[m.Kind]
	if !ok {
		return runtimeconn.Material{}, runtimeconn.ErrMaterial
	}
	raw := inline
	if m.CredentialID != nil {
		if credentialKind == nil {
			return runtimeconn.Material{}, runtimeconn.ErrMissingCredential
		}
		if *credentialKind != required && !(m.Kind == "podman" && *credentialKind == "docker_runtime") {
			return runtimeconn.Material{}, runtimeconn.ErrCredentialType
		}
		raw = nested
	}
	m.Config, e = materialJSON(&config)
	if e != nil {
		return runtimeconn.Material{}, e
	}
	if m.CredentialID == nil {
		token = nil
	}
	m.Secrets, e = q.runtimeSecrets(raw, token)
	if e != nil {
		return runtimeconn.Material{}, e
	}
	return m, nil
}
func (q *Queue) runtimeSecrets(raw, token *string) (map[string]any, error) {
	s, e := materialJSON(raw)
	if e != nil {
		return nil, e
	}
	if _, e = q.decodeMaterial(s); e != nil {
		return nil, e
	}
	if token != nil && *token != "" {
		v, e := q.decodeMaterial(*token)
		if e != nil {
			return nil, e
		}
		if _, ok := s["token"]; !ok {
			s["token"] = v
		}
	}
	return s, nil
}
func materialJSON(s *string) (map[string]any, error) {
	m := map[string]any{}
	if s == nil || *s == "" {
		return m, nil
	}
	d := json.NewDecoder(strings.NewReader(*s))
	d.UseNumber()
	if d.Decode(&m) != nil || m == nil || !errors.Is(d.Decode(new(any)), io.EOF) {
		return nil, runtimeconn.ErrMaterial
	}
	return m, nil
}
func (q *Queue) decodeMaterial(v any) (any, error) {
	switch x := v.(type) {
	case map[string]any:
		for k, value := range x {
			decoded, e := q.decodeMaterial(value)
			if e != nil {
				return nil, e
			}
			x[k] = decoded
		}
	case []any:
		for i, value := range x {
			decoded, e := q.decodeMaterial(value)
			if e != nil {
				return nil, e
			}
			x[i] = decoded
		}
	case string:
		if strings.HasPrefix(x, "gAAAAA") {
			b, e := decryptFernet(x, q.key)
			if e != nil {
				return nil, runtimeconn.ErrMaterial
			}
			return string(b), nil
		}
	}
	return v, nil
}
