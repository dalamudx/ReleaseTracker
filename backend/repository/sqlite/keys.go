package sqlite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/fernet/fernet-go"
)

func readKey(path string) (*fernet.Key, string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, "", errFiles
	}
	var keys map[string]json.RawMessage
	var jwt, encryption, pending string
	if !utf8.Valid(raw) || json.Unmarshal(raw, &keys) != nil || json.Unmarshal(keys["jwt_secret"], &jwt) != nil || utf8.RuneCountInString(strings.TrimSpace(jwt)) < 32 || json.Unmarshal(keys["encryption_key"], &encryption) != nil {
		return nil, "", errKeys
	}
	if v, ok := keys["pending_encryption_key"]; ok && (json.Unmarshal(v, &pending) != nil || pending != "") {
		return nil, "", errKeys
	}
	b, err := base64.URLEncoding.DecodeString(strings.TrimSpace(encryption))
	if err != nil || len(b) != 32 {
		return nil, "", errKeys
	}
	return (*fernet.Key)(b), strings.TrimSpace(jwt), nil
}

// Match the old key inventory. Only encrypted data is evidence; legacy plain strings aren't.
const keyInventory = `SELECT 'legacy',token FROM credentials
 UNION ALL SELECT 'legacy',client_secret FROM oauth_providers
 UNION ALL SELECT 'legacy',secret FROM repository_webhooks
 UNION ALL SELECT 'legacy',j.value FROM credentials c,json_tree(NULLIF(c.secrets,'')) j WHERE j.type='text'
 UNION ALL SELECT 'legacy',j.value FROM deployment_environments c,json_tree(NULLIF(c.secrets,'')) j WHERE j.type='text'
 UNION ALL SELECT 'metrics',value FROM settings WHERE key='system.metrics_token_digest'
 UNION ALL SELECT 'snapshot',snapshot_data FROM executor_snapshots`

// The library accepts partial base64. Require a complete token and valid plaintext.
func decryptFernet(token string, key *fernet.Key) ([]byte, error) {
	b, err := base64.URLEncoding.DecodeString(token)
	if err != nil || len(b) < 73 || (len(b)-57)%16 != 0 {
		return nil, errPair
	}
	plain := fernet.VerifyAndDecrypt([]byte(token), 0, []*fernet.Key{key})
	if plain == nil || !utf8.Valid(plain) {
		return nil, errPair
	}
	return plain, nil
}

// Frozen previews and pre-upgrade checks must read the schema in the archive.
func archivedEnvironmentNames(ctx context.Context, db *sql.DB) (bool, error) {
	var archived bool
	err := db.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT 1 FROM schema_migrations WHERE version='20261024000001')`).Scan(&archived)
	return archived, err
}

func checkPairMode(ctx context.Context, db *sql.DB, key *fernet.Key, requireSample bool) error {
	archived, err := archivedEnvironmentNames(ctx, db)
	if err != nil {
		return errSchema
	}
	return checkInventory(ctx, db, key, requireSample, archived)
}

func checkInventory(ctx context.Context, db *sql.DB, key *fernet.Key, requireSample, archived bool) error {
	inventory := keyInventory
	if archived {
		inventory = strings.Replace(inventory, "deployment_environments", "runtime_connections", 1)
	}
	rows, err := db.QueryContext(ctx, inventory)
	if err != nil {
		return errSchema
	}
	defer rows.Close()
	verified := false
	for rows.Next() {
		var kind string
		var value sql.NullString
		if err = rows.Scan(&kind, &value); err != nil {
			return errPair
		}
		token := value.String
		var digest string
		switch kind {
		case "legacy":
			if !strings.HasPrefix(token, "gAAAAA") {
				continue
			}
		case "metrics":
			digest, token, _ = strings.Cut(token, ":")
			if token == "" {
				continue
			}
		case "snapshot":
			var envelope map[string]json.RawMessage
			if json.Unmarshal([]byte(token), &envelope) != nil || envelope == nil {
				return errPair
			}
			var typ string
			if j, ok := envelope["kind"]; ok {
				_ = json.Unmarshal(j, &typ)
			}
			if typ != "executor_encrypted_v1" && typ != "ssh_compose_encrypted_v1" {
				continue
			}
			if json.Unmarshal(envelope["secret"], &token) != nil {
				return errPair
			}
		}
		plain, err := decryptFernet(token, key)
		if err != nil {
			return err
		}
		if kind == "snapshot" {
			obj := bytes.TrimSpace(plain)
			if len(obj) == 0 || obj[0] != '{' || !json.Valid(obj) {
				return errPair
			}
		}
		if kind == "metrics" {
			sum := sha256.Sum256(plain)
			if hex.EncodeToString(sum[:]) != digest {
				return errPair
			}
		}
		verified = true
	}
	if rows.Err() != nil || (requireSample && !verified) {
		return errPair
	}
	return nil
}
