package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/fernet/fernet-go"
	"golang.org/x/crypto/bcrypt"
)

const (
	settingAdminOIDCIssuer  = "system.admin_oidc_issuer"
	settingAdminOIDCSubject = "system.admin_oidc_subject"
	settingAdminUserID      = "system.admin_user_id"
	settingSystemBaseURL    = "system.base_url"
)

func (q *Queue) SystemBaseURL(ctx context.Context) (string, error) {
	var raw sql.NullString
	err := q.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=?`, settingSystemBaseURL).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) || !raw.Valid {
		return "", nil
	}
	return raw.String, err
}

func (q *Queue) PasswordResetRequired(ctx context.Context) (bool, error) {
	return (sessionQueries{q.db}).PasswordResetRequired(ctx)
}

func readAdminOIDCBinding(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (*identity.OIDCIdentity, error) {
	var iss, sub sql.NullString
	err := db.QueryRowContext(ctx, `SELECT (SELECT value FROM settings WHERE key=?),(SELECT value FROM settings WHERE key=?)`, settingAdminOIDCIssuer, settingAdminOIDCSubject).Scan(&iss, &sub)
	if err != nil {
		return nil, err
	}
	if !iss.Valid && !sub.Valid {
		return nil, nil
	}
	if !iss.Valid || !sub.Valid || strings.TrimSpace(iss.String) == "" || strings.TrimSpace(sub.String) == "" {
		return nil, errors.New("OIDC administrator binding is incomplete")
	}
	return &identity.OIDCIdentity{Issuer: iss.String, Subject: sub.String}, nil
}

func (q *Queue) GetAdminOIDCBinding(ctx context.Context) (*identity.OIDCIdentity, error) {
	return readAdminOIDCBinding(ctx, q.db)
}

func (q *Queue) UnbindAdminOIDCIdentity(ctx context.Context) error {
	return q.transaction(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM settings WHERE key IN (?,?)`, settingAdminOIDCIssuer, settingAdminOIDCSubject)
		return err
	})
}

func (q *Queue) VerifyAdminPasswordForReauth(ctx context.Context, userID int64, currentPassword string) (bool, error) {
	reset, err := (sessionQueries{q.db}).PasswordResetRequired(ctx)
	if err != nil {
		return false, err
	}
	if reset {
		return false, identity.ErrReset
	}
	var hash sql.NullString
	err = q.db.QueryRowContext(ctx, `SELECT password_hash FROM users WHERE id=?`, userID).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) || !hash.Valid || hash.String == "" {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return bcrypt.CompareHashAndPassword([]byte(hash.String), []byte(currentPassword)) == nil, nil
}

func (q *Queue) encryptSecret(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	tok, err := fernet.EncryptAndSign([]byte(plain), q.key)
	if err != nil {
		return "", err
	}
	return string(tok), nil
}

func (q *Queue) decryptSecret(enc string) (string, error) {
	if enc == "" {
		return "", nil
	}
	if strings.HasPrefix(enc, "gAAAAA") {
		plain, err := decryptFernet(enc, q.key)
		if err != nil {
			return "", err
		}
		return string(plain), nil
	}
	if plain, err := decryptFernet(enc, q.key); err == nil {
		return string(plain), nil
	}
	return enc, nil
}

func scanOIDCProvider(q *Queue, row interface{ Scan(...any) error }, decrypt bool) (identity.OIDCProvider, error) {
	var p identity.OIDCProvider
	var disc, en int
	var iss, sec, auth, tok, ui, jwks, scopes, icon, desc, created, updated sql.NullString
	if err := row.Scan(&p.ID, &p.Name, &p.Slug, &iss, &disc, &p.ClientID, &sec, &auth, &tok, &ui, &jwks, &scopes, &en, &icon, &desc, &created, &updated); err != nil {
		return identity.OIDCProvider{}, err
	}
	p.DiscoveryEnabled = disc != 0
	p.Enabled = en != 0
	strPtr := func(s sql.NullString) *string {
		if !s.Valid {
			return nil
		}
		v := s.String
		return &v
	}
	p.IssuerURL = strPtr(iss)
	p.AuthorizationURL = strPtr(auth)
	p.TokenURL = strPtr(tok)
	p.UserInfoURL = strPtr(ui)
	p.JWKSURI = strPtr(jwks)
	p.IconURL = strPtr(icon)
	p.Description = strPtr(desc)
	p.Scopes = "openid email profile"
	if scopes.Valid && scopes.String != "" {
		p.Scopes = scopes.String
	}
	if created.Valid && created.String != "" {
		if _, norm, err := legacyTime(created.String); err == nil {
			p.CreatedAt = &norm
		} else {
			v := created.String
			p.CreatedAt = &v
		}
	}
	if updated.Valid && updated.String != "" {
		if _, norm, err := legacyTime(updated.String); err == nil {
			p.UpdatedAt = &norm
		} else {
			v := updated.String
			p.UpdatedAt = &v
		}
	}
	if decrypt && sec.Valid && sec.String != "" {
		plain, err := q.decryptSecret(sec.String)
		if err != nil {
			return identity.OIDCProvider{}, err
		}
		p.ClientSecret = &plain
	}
	return p, nil
}

const oidcProviderCols = `id,name,slug,issuer_url,discovery_enabled,client_id,client_secret,authorization_url,token_url,userinfo_url,jwks_uri,scopes,enabled,icon_url,description,created_at,updated_at`

func (q *Queue) ListOIDCProviders(ctx context.Context, enabledOnly bool) ([]identity.OIDCProvider, error) {
	query := `SELECT ` + oidcProviderCols + ` FROM oauth_providers ORDER BY name`
	if enabledOnly {
		query = `SELECT ` + oidcProviderCols + ` FROM oauth_providers WHERE enabled=1 ORDER BY name`
	}
	rows, err := q.db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []identity.OIDCProvider{}
	for rows.Next() {
		p, err := scanOIDCProvider(q, rows, false)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (q *Queue) GetOIDCProviderBySlug(ctx context.Context, slug string, decrypt bool) (*identity.OIDCProvider, error) {
	row := q.db.QueryRowContext(ctx, `SELECT `+oidcProviderCols+` FROM oauth_providers WHERE slug=?`, slug)
	p, err := scanOIDCProvider(q, row, decrypt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (q *Queue) GetOIDCProviderByID(ctx context.Context, id int64, decrypt bool) (*identity.OIDCProvider, error) {
	row := q.db.QueryRowContext(ctx, `SELECT `+oidcProviderCols+` FROM oauth_providers WHERE id=?`, id)
	p, err := scanOIDCProvider(q, row, decrypt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (q *Queue) CreateOIDCProvider(ctx context.Context, p identity.OIDCProvider) (int64, error) {
	var encSecret any
	if p.ClientSecret != nil && *p.ClientSecret != "" {
		enc, err := q.encryptSecret(*p.ClientSecret)
		if err != nil {
			return 0, err
		}
		encSecret = enc
	}
	var id int64
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM oauth_providers`).Scan(&count); err != nil {
			return err
		}
		if count > 0 {
			return &identity.OIDCError{Kind: identity.ErrOIDCConflict, Detail: "Only one OIDC provider is allowed"}
		}
		var dup int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM oauth_providers WHERE slug=?`, p.Slug).Scan(&dup); err != nil {
			return err
		}
		if dup > 0 {
			return &identity.OIDCError{Kind: identity.ErrOIDCBadRequest, Detail: "Slug already exists"}
		}
		now := time.Now().Local().Format("2006-01-02T15:04:05.000000")
		disc, en := 0, 0
		if p.DiscoveryEnabled {
			disc = 1
		}
		if p.Enabled {
			en = 1
		}
		scopes := p.Scopes
		if scopes == "" {
			scopes = "openid email profile"
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO oauth_providers(name,slug,issuer_url,discovery_enabled,client_id,client_secret,authorization_url,token_url,userinfo_url,jwks_uri,scopes,enabled,icon_url,description,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			p.Name, p.Slug, p.IssuerURL, disc, p.ClientID, encSecret, p.AuthorizationURL, p.TokenURL, p.UserInfoURL, p.JWKSURI, scopes, en, p.IconURL, p.Description, now, now)
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		return err
	})
	return id, err
}

func (q *Queue) UpdateOIDCProvider(ctx context.Context, id int64, patch identity.OIDCProviderPatch) error {
	var encSecret *string
	if patch.ClientSecret != nil && *patch.ClientSecret != "" {
		enc, err := q.encryptSecret(*patch.ClientSecret)
		if err != nil {
			return err
		}
		encSecret = &enc
	}
	return q.transaction(ctx, func(tx *sql.Tx) error {
		row := tx.QueryRowContext(ctx, `SELECT `+oidcProviderCols+` FROM oauth_providers WHERE id=?`, id)
		existing, err := scanOIDCProvider(q, row, false)
		if errors.Is(err, sql.ErrNoRows) {
			return &identity.OIDCError{Kind: identity.ErrOIDCNotFound, Detail: "OIDC provider not found"}
		}
		if err != nil {
			return err
		}
		binding, err := readAdminOIDCBinding(ctx, tx)
		if err != nil {
			return err
		}
		if binding != nil && existing.IssuerURL != nil && binding.Issuer == *existing.IssuerURL {
			return &identity.OIDCError{Kind: identity.ErrOIDCConflict, Detail: "Unbind the OIDC administrator identity before changing its provider"}
		}
		if patch.Name != nil {
			existing.Name = *patch.Name
		}
		if patch.IssuerURL != nil {
			existing.IssuerURL = patch.IssuerURL
		}
		if patch.DiscoveryEnabled != nil {
			existing.DiscoveryEnabled = *patch.DiscoveryEnabled
		}
		if patch.ClientID != nil {
			existing.ClientID = *patch.ClientID
		}
		if patch.AuthorizationURL != nil {
			existing.AuthorizationURL = patch.AuthorizationURL
		}
		if patch.TokenURL != nil {
			existing.TokenURL = patch.TokenURL
		}
		if patch.UserInfoURL != nil {
			existing.UserInfoURL = patch.UserInfoURL
		}
		if patch.JWKSURI != nil {
			existing.JWKSURI = patch.JWKSURI
		}
		if patch.Scopes != nil {
			existing.Scopes = *patch.Scopes
		}
		if patch.Enabled != nil {
			existing.Enabled = *patch.Enabled
		}
		if patch.IconURL != nil {
			existing.IconURL = patch.IconURL
		}
		if patch.Description != nil {
			existing.Description = patch.Description
		}
		disc, en := 0, 0
		if existing.DiscoveryEnabled {
			disc = 1
		}
		if existing.Enabled {
			en = 1
		}
		now := time.Now().Local().Format("2006-01-02T15:04:05.000000")
		if encSecret != nil {
			_, err = tx.ExecContext(ctx, `UPDATE oauth_providers SET name=?,issuer_url=?,discovery_enabled=?,client_id=?,client_secret=?,authorization_url=?,token_url=?,userinfo_url=?,jwks_uri=?,scopes=?,enabled=?,icon_url=?,description=?,updated_at=? WHERE id=?`,
				existing.Name, existing.IssuerURL, disc, existing.ClientID, *encSecret, existing.AuthorizationURL, existing.TokenURL, existing.UserInfoURL, existing.JWKSURI, existing.Scopes, en, existing.IconURL, existing.Description, now, id)
		} else {
			_, err = tx.ExecContext(ctx, `UPDATE oauth_providers SET name=?,issuer_url=?,discovery_enabled=?,client_id=?,authorization_url=?,token_url=?,userinfo_url=?,jwks_uri=?,scopes=?,enabled=?,icon_url=?,description=?,updated_at=? WHERE id=?`,
				existing.Name, existing.IssuerURL, disc, existing.ClientID, existing.AuthorizationURL, existing.TokenURL, existing.UserInfoURL, existing.JWKSURI, existing.Scopes, en, existing.IconURL, existing.Description, now, id)
		}
		return err
	})
}

func (q *Queue) DeleteOIDCProvider(ctx context.Context, id int64) error {
	return q.transaction(ctx, func(tx *sql.Tx) error {
		row := tx.QueryRowContext(ctx, `SELECT `+oidcProviderCols+` FROM oauth_providers WHERE id=?`, id)
		existing, err := scanOIDCProvider(q, row, false)
		if errors.Is(err, sql.ErrNoRows) {
			return &identity.OIDCError{Kind: identity.ErrOIDCNotFound, Detail: "OIDC provider not found"}
		}
		if err != nil {
			return err
		}
		binding, err := readAdminOIDCBinding(ctx, tx)
		if err != nil {
			return err
		}
		if binding != nil && existing.IssuerURL != nil && binding.Issuer == *existing.IssuerURL {
			return &identity.OIDCError{Kind: identity.ErrOIDCConflict, Detail: "Unbind the OIDC administrator identity before deleting its provider"}
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM oauth_providers WHERE id=?`, id)
		return err
	})
}

func (q *Queue) SaveOAuthState(ctx context.Context, st identity.OAuthState) error {
	if st.FlowType != "login" && st.FlowType != "bind" {
		return errors.New("OAuth flow type must be login or bind")
	}
	if st.FlowType == "bind" && st.InitiatingAdminUserID == nil {
		return errors.New("Binding flow requires an initiating administrator")
	}
	if st.FlowType == "login" && st.InitiatingAdminUserID != nil {
		return errors.New("Login flow cannot have an initiating administrator")
	}
	if st.BrowserBindingHash == "" {
		return errors.New("OAuth browser binding hash is required")
	}
	expires := st.ExpiresAt
	if expires.IsZero() {
		expires = time.Now().Add(10 * time.Minute)
	}
	return q.transaction(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO oauth_states(state,provider_slug,code_verifier,nonce,flow_type,initiating_admin_user_id,browser_binding_hash,expires_at) VALUES(?,?,?,?,?,?,?,?)`,
			st.State, st.ProviderSlug, st.CodeVerifier, st.Nonce, st.FlowType, st.InitiatingAdminUserID, st.BrowserBindingHash, expires.Local().Format("2006-01-02T15:04:05.000000"))
		return err
	})
}

func (q *Queue) CleanupExpiredOAuthStates(ctx context.Context) error {
	now := time.Now().Local().Format("2006-01-02T15:04:05.000000")
	return q.transaction(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM oauth_states WHERE expires_at < ?`, now)
		return err
	})
}

func (q *Queue) ConsumeOAuthState(ctx context.Context, state, providerSlug, browserBindingHash string) (*identity.OAuthState, error) {
	now := time.Now().Local().Format("2006-01-02T15:04:05.000000")
	var out *identity.OAuthState
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		var st identity.OAuthState
		var adminID sql.NullInt64
		var expires string
		err := tx.QueryRowContext(ctx, `DELETE FROM oauth_states WHERE state=? AND provider_slug=? AND browser_binding_hash=? AND expires_at>=? RETURNING state,provider_slug,code_verifier,nonce,flow_type,initiating_admin_user_id,browser_binding_hash,expires_at`,
			state, providerSlug, browserBindingHash, now).Scan(&st.State, &st.ProviderSlug, &st.CodeVerifier, &st.Nonce, &st.FlowType, &adminID, &st.BrowserBindingHash, &expires)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if adminID.Valid {
			v := adminID.Int64
			st.InitiatingAdminUserID = &v
		}
		exp, _, err := legacyTime(expires)
		if err != nil {
			return err
		}
		st.ExpiresAt = exp
		out = &st
		return nil
	})
	return out, err
}

func (q *Queue) CompleteOIDCCallback(ctx context.Context, st identity.OAuthState, id identity.OIDCIdentity, agent, peer *string) (identity.LoginResult, error) {
	var out identity.LoginResult
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		s := sessionQueries{tx}
		reset, err := s.PasswordResetRequired(ctx)
		if err != nil {
			return err
		}
		if reset {
			return &identity.OIDCError{Kind: identity.ErrOIDCBadRequest, Detail: identity.ErrReset.Error()}
		}
		var rawAdmin sql.NullString
		err = tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=?`, settingAdminUserID).Scan(&rawAdmin)
		if errors.Is(err, sql.ErrNoRows) || !rawAdmin.Valid {
			return &identity.OIDCError{Kind: identity.ErrOIDCBadRequest, Detail: "Administrator identity is not configured"}
		}
		if err != nil {
			return err
		}
		adminID, err := strconv.ParseInt(strings.TrimSpace(rawAdmin.String), 10, 64)
		if err != nil || adminID <= 0 {
			return &identity.OIDCError{Kind: identity.ErrOIDCBadRequest, Detail: "Administrator identity is not configured"}
		}
		var status string
		err = tx.QueryRowContext(ctx, `SELECT COALESCE(NULLIF(status,''),'active') FROM users WHERE id=?`, adminID).Scan(&status)
		if errors.Is(err, sql.ErrNoRows) || status != "active" {
			return &identity.OIDCError{Kind: identity.ErrOIDCBadRequest, Detail: "Administrator account is unavailable"}
		}
		if err != nil {
			return err
		}
		binding, err := readAdminOIDCBinding(ctx, tx)
		if err != nil {
			return err
		}
		iss := strings.TrimSpace(id.Issuer)
		sub := strings.TrimSpace(id.Subject)
		if iss == "" || sub == "" {
			return &identity.OIDCError{Kind: identity.ErrOIDCBadRequest, Detail: "OIDC issuer and subject must be non-empty"}
		}
		if st.FlowType == "bind" {
			if st.InitiatingAdminUserID == nil || *st.InitiatingAdminUserID != adminID {
				return &identity.OIDCError{Kind: identity.ErrOIDCBadRequest, Detail: "OIDC binding administrator no longer matches"}
			}
			if binding != nil && (binding.Issuer != iss || binding.Subject != sub) {
				return &identity.OIDCError{Kind: identity.ErrOIDCBadRequest, Detail: "An OIDC administrator identity is already bound"}
			}
			if binding == nil {
				nowStr := time.Now().Local().Format("2006-01-02T15:04:05.000000")
				for _, kv := range [][2]string{{settingAdminOIDCIssuer, iss}, {settingAdminOIDCSubject, sub}} {
					if _, err := tx.ExecContext(ctx, `INSERT INTO settings(key,value,updated_at) VALUES(?,?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at`, kv[0], kv[1], nowStr); err != nil {
						return err
					}
				}
			}
		} else {
			if binding == nil || binding.Issuer != iss || binding.Subject != sub {
				return &identity.OIDCError{Kind: identity.ErrOIDCBadRequest, Detail: "OIDC identity is not bound to the administrator"}
			}
		}
		now := time.Now()
		pair, err := identity.NewPair([]byte(q.jwtSecret), strconv.FormatInt(adminID, 10), now)
		if err != nil {
			return err
		}
		key := identity.TokenHash(pair.Access)
		_, err = tx.ExecContext(ctx, `INSERT INTO sessions(user_id,token_hash,refresh_token_hash,user_agent,ip_address,expires_at,created_at) VALUES(?,?,?,?,?,?,?)`,
			adminID, key, identity.TokenHash(pair.Refresh), agent, peer, now.Add(time.Duration(pair.ExpiresIn)*time.Second).Local().Format("2006-01-02T15:04:05"), now.Local().Format("2006-01-02T15:04:05.000000"))
		if err != nil {
			return err
		}
		session, err := s.Session(ctx, key)
		if err != nil {
			return err
		}
		if session == nil {
			return identity.ErrUnavailable
		}
		out = identity.LoginResult{User: session.User, Token: pair}
		return nil
	})
	return out, err
}
