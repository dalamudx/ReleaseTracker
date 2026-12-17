package sqlite

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dalamudx/ReleaseTracker/backend/domain/legacyjson"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/credentials"
	"github.com/fernet/fernet-go"
)

const (
	jwtSecretMinLength     = 32
	metricsTokenSettingKey = "system.metrics_token_digest"
)

type keyFileMaterial struct {
	jwtSecret            string
	encryptionKeyStr     string
	encryptionKey        *fernet.Key
	pendingKeyStr        string
	pendingEncryptionKey *fernet.Key
	rawPayload           map[string]any
}

func parseFernetKey(raw string) (*fernet.Key, string, error) {
	norm := strings.TrimSpace(raw)
	if norm == "" {
		return nil, "", credentials.KeyRotationBadInput("Encryption key must not be empty")
	}
	b, err := base64.URLEncoding.DecodeString(norm)
	if err != nil || len(b) != 32 {
		return nil, "", credentials.KeyRotationBadInput("Invalid Fernet encryption key")
	}
	return (*fernet.Key)(b), norm, nil
}

func validateJWTSecret(raw string) (string, error) {
	norm := strings.TrimSpace(raw)
	if norm == "" {
		return "", credentials.KeyRotationBadInput("JWT secret must not be empty")
	}
	if utf8.RuneCountInString(norm) < jwtSecretMinLength {
		return "", credentials.KeyRotationBadInput("JWT secret must be at least 32 characters")
	}
	return norm, nil
}

func readKeyFileMaterial(path string) (keyFileMaterial, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return keyFileMaterial{}, errFiles
	}
	if !utf8.Valid(raw) {
		return keyFileMaterial{}, errKeys
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil || payload == nil {
		return keyFileMaterial{}, errKeys
	}
	jwtRaw, ok := payload["jwt_secret"].(string)
	if !ok {
		return keyFileMaterial{}, errKeys
	}
	jwt, err := validateJWTSecret(jwtRaw)
	if err != nil {
		return keyFileMaterial{}, errKeys
	}
	encRaw, ok := payload["encryption_key"].(string)
	if !ok {
		return keyFileMaterial{}, errKeys
	}
	encKey, encNorm, err := parseFernetKey(encRaw)
	if err != nil {
		return keyFileMaterial{}, errKeys
	}
	mat := keyFileMaterial{
		jwtSecret:        jwt,
		encryptionKeyStr: encNorm,
		encryptionKey:    encKey,
		rawPayload:       payload,
	}
	if pv, exists := payload["pending_encryption_key"]; exists && pv != nil {
		ps, ok := pv.(string)
		if !ok {
			return keyFileMaterial{}, errKeys
		}
		if strings.TrimSpace(ps) != "" {
			pk, pNorm, err := parseFernetKey(ps)
			if err != nil {
				return keyFileMaterial{}, errKeys
			}
			mat.pendingKeyStr = pNorm
			mat.pendingEncryptionKey = pk
		}
	}
	return mat, nil
}

func keyFingerprint(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])[:12]
}

func writeSecretsFileAtomically(path string, payload map[string]any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := filepath.Join(dir, "."+filepath.Base(path)+".tmp")
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	_ = os.Chmod(path, 0o600)
	if df, err := os.Open(dir); err == nil {
		_ = df.Sync()
		_ = df.Close()
	}
	return nil
}

// OpenQueueWithRecovery opens an existing paired database and completes any interrupted
// encryption-key rotation recorded in system-secrets.json. It never silently generates
// replacement keys when system-secrets.json is missing, unreadable, or mismatched.
func OpenQueueWithRecovery(ctx context.Context, dir string) (*Queue, bool, error) {
	return openQueue(ctx, dir, true)
}

func openQueue(ctx context.Context, dir string, recoverRotation bool) (*Queue, bool, error) {
	dbPath := filepath.Join(dir, "releases.db")
	secretsPath := filepath.Join(dir, "system-secrets.json")
	for _, p := range []string{dbPath, secretsPath} {
		st, err := os.Lstat(p)
		if err != nil || !st.Mode().IsRegular() {
			return nil, false, errFiles
		}
	}
	mat, err := readKeyFileMaterial(secretsPath)
	if err != nil {
		return nil, false, err
	}
	if mat.pendingEncryptionKey != nil && !recoverRotation {
		return nil, false, errKeys
	}
	uri := url.URL{Scheme: "file", Path: dbPath, RawQuery: "mode=rw&_txlock=immediate&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, false, err
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)
	var legacy bool
	if err := checkSchema(ctx, db, &legacy); err != nil {
		db.Close()
		return nil, false, err
	}
	q := &Queue{
		legacy:      legacy,
		wake:        make(chan struct{}, 1),
		db:          db,
		now:         time.Now,
		dbPath:      dbPath,
		secretsPath: secretsPath,
		key:         mat.encryptionKey,
		encKeyStr:   mat.encryptionKeyStr,
		jwtSecret:   mat.jwtSecret,
	}
	q.Outbound.Setting = q.SettingValue
	recovered := false
	if mat.pendingEncryptionKey != nil {
		if err := q.recoverPendingEncryptionKeyRotation(ctx, mat.pendingEncryptionKey, mat.pendingKeyStr); err != nil {
			db.Close()
			return nil, false, err
		}
		recovered = true
	} else {
		if err := checkPairMode(ctx, db, mat.encryptionKey, false); err != nil {
			db.Close()
			return nil, false, err
		}
	}
	return q, recovered, nil
}

func (q *Queue) JWTKey() []byte {
	q.keyMu.RLock()
	defer q.keyMu.RUnlock()
	return []byte(q.jwtSecret)
}

func (q *Queue) currentEncKeys() (*fernet.Key, []*fernet.Key) {
	q.keyMu.RLock()
	defer q.keyMu.RUnlock()
	keys := make([]*fernet.Key, 0, 1+len(q.fallbackKeys))
	if q.key != nil {
		keys = append(keys, q.key)
	}
	keys = append(keys, q.fallbackKeys...)
	return q.key, keys
}

func (q *Queue) encryptSecret(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	primary, _ := q.currentEncKeys()
	tok, err := fernet.EncryptAndSign([]byte(plain), primary)
	if err != nil {
		return "", err
	}
	return string(tok), nil
}

func (q *Queue) decryptSecret(enc string) (string, error) {
	if enc == "" {
		return "", nil
	}
	_, keys := q.currentEncKeys()
	for _, k := range keys {
		if plain, err := decryptFernet(enc, k); err == nil {
			return string(plain), nil
		}
	}
	if strings.HasPrefix(enc, "gAAAAA") {
		return "", errPair
	}
	return enc, nil
}

func (q *Queue) encryptNestedStrings(v any) (any, error) {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, item := range x {
			enc, err := q.encryptNestedStrings(item)
			if err != nil {
				return nil, err
			}
			out[k] = enc
		}
		return out, nil
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			enc, err := q.encryptNestedStrings(item)
			if err != nil {
				return nil, err
			}
			out[i] = enc
		}
		return out, nil
	case string:
		if x == "" {
			return nil, nil
		}
		return q.encryptSecret(x)
	default:
		return v, nil
	}
}

func (q *Queue) decryptNestedStrings(v any) (any, error) {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, item := range x {
			dec, err := q.decryptNestedStrings(item)
			if err != nil {
				return nil, err
			}
			out[k] = dec
		}
		return out, nil
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			dec, err := q.decryptNestedStrings(item)
			if err != nil {
				return nil, err
			}
			out[i] = dec
		}
		return out, nil
	case string:
		if x == "" {
			return nil, nil
		}
		return q.decryptSecret(x)
	default:
		return v, nil
	}
}

func countNestedStrings(v any) int {
	switch x := v.(type) {
	case map[string]any:
		n := 0
		for _, item := range x {
			n += countNestedStrings(item)
		}
		return n
	case []any:
		n := 0
		for _, item := range x {
			n += countNestedStrings(item)
		}
		return n
	case string:
		if x != "" {
			return 1
		}
		return 0
	default:
		return 0
	}
}

func countUndecryptableString(val string, key *fernet.Key) int {
	if val == "" {
		return 0
	}
	if _, err := decryptFernet(val, key); err == nil {
		return 0
	}
	if strings.HasPrefix(val, "gAAAAA") {
		return 1
	}
	return 0
}

func countUndecryptableNested(v any, key *fernet.Key) int {
	switch x := v.(type) {
	case map[string]any:
		n := 0
		for _, item := range x {
			n += countUndecryptableNested(item, key)
		}
		return n
	case []any:
		n := 0
		for _, item := range x {
			n += countUndecryptableNested(item, key)
		}
		return n
	case string:
		return countUndecryptableString(x, key)
	default:
		return 0
	}
}

func rotateStringValue(val string, oldKey, newKey *fernet.Key) (string, bool, error) {
	plain, err := decryptFernet(val, oldKey)
	wasEncrypted := true
	if err != nil {
		if strings.HasPrefix(val, "gAAAAA") {
			return "", false, credentials.KeyRotationBadInput("encrypted value cannot be decrypted with the current encryption key")
		}
		plain = []byte(val)
		wasEncrypted = false
	}
	tok, err := fernet.EncryptAndSign(plain, newKey)
	if err != nil {
		return "", false, err
	}
	return string(tok), wasEncrypted, nil
}

func rotateNestedStrings(v any, oldKey, newKey *fernet.Key) (any, int, int, error) {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		encCount, plainCount := 0, 0
		for k, item := range x {
			nv, e, p, err := rotateNestedStrings(item, oldKey, newKey)
			if err != nil {
				return nil, 0, 0, err
			}
			out[k] = nv
			encCount += e
			plainCount += p
		}
		return out, encCount, plainCount, nil
	case []any:
		out := make([]any, len(x))
		encCount, plainCount := 0, 0
		for i, item := range x {
			nv, e, p, err := rotateNestedStrings(item, oldKey, newKey)
			if err != nil {
				return nil, 0, 0, err
			}
			out[i] = nv
			encCount += e
			plainCount += p
		}
		return out, encCount, plainCount, nil
	case string:
		if x == "" {
			return x, 0, 0, nil
		}
		rot, wasEnc, err := rotateStringValue(x, oldKey, newKey)
		if err != nil {
			return nil, 0, 0, err
		}
		if wasEnc {
			return rot, 1, 0, nil
		}
		return rot, 0, 1, nil
	default:
		return v, 0, 0, nil
	}
}

func verifySnapshotRowIntegrity(logical fields, version sql.NullInt64, digest sql.NullString, sizeBytes sql.NullInt64) string {
	if !version.Valid && !digest.Valid && !sizeBytes.Valid {
		return "legacy"
	}
	if !version.Valid || version.Int64 != 1 || !digest.Valid || !sizeBytes.Valid {
		return "invalid"
	}
	canonical, err := legacyjson.SnapshotBytes(logical)
	if err != nil || int64(len(canonical)) != sizeBytes.Int64 {
		return "invalid"
	}
	sum := sha256.Sum256(canonical)
	if hex.EncodeToString(sum[:]) != digest.String {
		return "invalid"
	}
	return "verified"
}

func (q *Queue) encryptionInventoryWithKey(ctx context.Context, key *fernet.Key) (map[string]int, int, error) {
	inv := map[string]int{
		"credentials_token":              0,
		"credentials_secrets":            0,
		"oauth_provider_client_secret":   0,
		"deployment_environment_secrets": 0,
		"repository_webhook_secret":      0,
	}
	undecryptable := 0

	var metricsRec sql.NullString
	err := q.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=?`, metricsTokenSettingKey).Scan(&metricsRec)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, 0, err
	}
	if metricsRec.Valid && metricsRec.String != "" {
		_, enc, _ := strings.Cut(metricsRec.String, ":")
		if enc != "" {
			inv["metrics_token"] = 1
			if _, err := decryptFernet(enc, key); err != nil {
				undecryptable++
			}
		}
	}

	rows, err := q.db.QueryContext(ctx, `SELECT token,secrets FROM credentials`)
	if err != nil {
		return nil, 0, err
	}
	for rows.Next() {
		var tok, sec sql.NullString
		if err := rows.Scan(&tok, &sec); err != nil {
			rows.Close()
			return nil, 0, err
		}
		if tok.Valid && tok.String != "" {
			inv["credentials_token"]++
			undecryptable += countUndecryptableString(tok.String, key)
		}
		if sec.Valid && sec.String != "" {
			var obj any
			if json.Unmarshal([]byte(sec.String), &obj) == nil {
				n := countNestedStrings(obj)
				inv["credentials_secrets"] += n
				if n > 0 {
					undecryptable += countUndecryptableNested(obj, key)
				}
			}
		}
	}
	rows.Close()

	rows, err = q.db.QueryContext(ctx, `SELECT client_secret FROM oauth_providers`)
	if err != nil {
		return nil, 0, err
	}
	for rows.Next() {
		var sec sql.NullString
		if err := rows.Scan(&sec); err != nil {
			rows.Close()
			return nil, 0, err
		}
		if sec.Valid && sec.String != "" {
			inv["oauth_provider_client_secret"]++
			undecryptable += countUndecryptableString(sec.String, key)
		}
	}
	rows.Close()

	rows, err = q.db.QueryContext(ctx, `SELECT secrets FROM deployment_environments`)
	if err != nil {
		return nil, 0, err
	}
	for rows.Next() {
		var sec sql.NullString
		if err := rows.Scan(&sec); err != nil {
			rows.Close()
			return nil, 0, err
		}
		if sec.Valid && sec.String != "" {
			var obj any
			if json.Unmarshal([]byte(sec.String), &obj) == nil {
				n := countNestedStrings(obj)
				inv["deployment_environment_secrets"] += n
				if n > 0 {
					undecryptable += countUndecryptableNested(obj, key)
				}
			}
		}
	}
	rows.Close()

	rows, err = q.db.QueryContext(ctx, `SELECT secret FROM repository_webhooks`)
	if err == nil {
		for rows.Next() {
			var sec sql.NullString
			if err := rows.Scan(&sec); err != nil {
				rows.Close()
				return nil, 0, err
			}
			if sec.Valid && sec.String != "" {
				inv["repository_webhook_secret"]++
				undecryptable += countUndecryptableString(sec.String, key)
			}
		}
		rows.Close()
	}

	snapRows, err := q.db.QueryContext(ctx, `SELECT id,snapshot_data,snapshot_format_version,snapshot_sha256,snapshot_size_bytes FROM executor_snapshots`)
	if err != nil {
		return nil, 0, err
	}
	sshCount, execCount := 0, 0
	for snapRows.Next() {
		var id int64
		var raw string
		var ver, sz sql.NullInt64
		var dig sql.NullString
		if err := snapRows.Scan(&id, &raw, &ver, &dig, &sz); err != nil {
			snapRows.Close()
			return nil, 0, err
		}
		data, err := materialJSON(&raw)
		if err != nil || data == nil {
			undecryptable++
			continue
		}
		kind, _ := data["kind"].(string)
		if kind != "ssh_compose_encrypted_v1" && kind != "executor_encrypted_v1" {
			continue
		}
		if kind == "ssh_compose_encrypted_v1" {
			sshCount++
			tok, ok := data["secret"].(string)
			if !ok || verifySnapshotRowIntegrity(data, ver, dig, sz) != "verified" {
				undecryptable++
				continue
			}
			if _, err := decryptFernet(tok, key); err != nil {
				undecryptable++
			}
		} else {
			execCount++
			tok, ok := data["secret"].(string)
			if !ok {
				undecryptable++
				continue
			}
			plain, err := decryptFernet(tok, key)
			if err != nil {
				undecryptable++
				continue
			}
			ps := string(plain)
			logical, err := materialJSON(&ps)
			if err != nil || logical == nil {
				undecryptable++
				continue
			}
			_ = verifySnapshotRowIntegrity(logical, ver, dig, sz)
		}
	}
	snapRows.Close()
	if sshCount > 0 {
		inv["ssh_compose_snapshot"] = sshCount
	}
	if execCount > 0 {
		inv["executor_snapshot"] = execCount
	}
	return inv, undecryptable, nil
}

func (q *Queue) SecurityKeysStatus(ctx context.Context) (credentials.SecurityKeysStatus, error) {
	q.keyMu.RLock()
	jwt := q.jwtSecret
	encStr := q.encKeyStr
	key := q.key
	q.keyMu.RUnlock()

	var active int
	if err := q.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sessions WHERE expires_at > ?`, time.Now().Local().Format("2006-01-02T15:04:05.000000")).Scan(&active); err != nil {
		return credentials.SecurityKeysStatus{}, err
	}
	inv, undecryptable, err := q.encryptionInventoryWithKey(ctx, key)
	if err != nil {
		return credentials.SecurityKeysStatus{}, err
	}
	return credentials.SecurityKeysStatus{
		JWTSecret: credentials.JwtSecretState{
			SecurityKeyState: credentials.SecurityKeyState{Configured: true, Fingerprint: keyFingerprint(jwt)},
			ActiveSessions:   active,
		},
		EncryptionKey: credentials.EncryptionKeyState{
			SecurityKeyState:   credentials.SecurityKeyState{Configured: true, Fingerprint: keyFingerprint(encStr)},
			Inventory:          inv,
			UndecryptableCount: undecryptable,
		},
	}, nil
}

func generateJWTSecret() (string, error) {
	buf := make([]byte, 48)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func generateFernetKey() (*fernet.Key, string, error) {
	var k fernet.Key
	if err := k.Generate(); err != nil {
		return nil, "", err
	}
	return &k, k.Encode(), nil
}

func (q *Queue) persistSecretsPayload(jwt, enc string, pending *string) error {
	payload := map[string]any{}
	if raw, err := os.ReadFile(q.secretsPath); err == nil {
		_ = json.Unmarshal(raw, &payload)
	}
	payload["jwt_secret"] = jwt
	payload["encryption_key"] = enc
	if pending != nil && *pending != "" {
		payload["pending_encryption_key"] = *pending
	} else {
		delete(payload, "pending_encryption_key")
	}
	payload["updated_at"] = time.Now().UTC().Format(time.RFC3339Nano)
	return writeSecretsFileAtomically(q.secretsPath, payload)
}

func (q *Queue) RotateJWTSecret(ctx context.Context, value *string, generate bool) (credentials.JwtRotationResult, error) {
	var newSecret string
	var err error
	if generate {
		newSecret, err = generateJWTSecret()
	} else {
		raw := ""
		if value != nil {
			raw = *value
		}
		newSecret, err = validateJWTSecret(raw)
	}
	if err != nil {
		return credentials.JwtRotationResult{}, err
	}
	q.rotMu.Lock()
	defer q.rotMu.Unlock()

	q.keyMu.RLock()
	encStr := q.encKeyStr
	q.keyMu.RUnlock()
	if err := q.persistSecretsPayload(newSecret, encStr, nil); err != nil {
		return credentials.JwtRotationResult{}, err
	}
	q.keyMu.Lock()
	q.jwtSecret = newSecret
	q.keyMu.Unlock()

	var deleted int64
	if err := q.transaction(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM sessions`)
		if err != nil {
			return err
		}
		deleted, err = res.RowsAffected()
		return err
	}); err != nil {
		return credentials.JwtRotationResult{}, err
	}
	return credentials.JwtRotationResult{
		Fingerprint:         keyFingerprint(newSecret),
		InvalidatedSessions: deleted,
		RequiresReauth:      true,
	}, nil
}

func (q *Queue) rotateEncryptedDataLocked(ctx context.Context, oldKey, newKey *fernet.Key) (credentials.EncryptionRotationResult, error) {
	res := credentials.EncryptionRotationResult{
		Inventory: map[string]int{
			"credentials_token":              0,
			"credentials_secrets":            0,
			"oauth_provider_client_secret":   0,
			"deployment_environment_secrets": 0,
			"repository_webhook_secret":      0,
		},
		Rotated: map[string]int{
			"credentials_token":              0,
			"credentials_secrets":            0,
			"oauth_provider_client_secret":   0,
			"deployment_environment_secrets": 0,
			"repository_webhook_secret":      0,
		},
	}

	err := q.transaction(ctx, func(tx *sql.Tx) error {
		type credUpd struct {
			id      int64
			tok     string
			secrets string
		}
		var credUpdates []credUpd
		rows, err := tx.QueryContext(ctx, `SELECT id,token,secrets FROM credentials`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id int64
			var tok, sec sql.NullString
			if err := rows.Scan(&id, &tok, &sec); err != nil {
				rows.Close()
				return err
			}
			rotTok := tok.String
			if tok.Valid && tok.String != "" {
				res.Inventory["credentials_token"]++
				rt, wasEnc, err := rotateStringValue(tok.String, oldKey, newKey)
				if err != nil {
					rows.Close()
					return err
				}
				rotTok = rt
				res.Rotated["credentials_token"]++
				if !wasEnc {
					res.PlaintextReencrypted++
				}
			}
			rotSecJSON := "{}"
			if sec.Valid && sec.String != "" {
				var obj any
				if err := json.Unmarshal([]byte(sec.String), &obj); err == nil && obj != nil {
					res.Inventory["credentials_secrets"] += countNestedStrings(obj)
					rotObj, encN, plainN, err := rotateNestedStrings(obj, oldKey, newKey)
					if err != nil {
						rows.Close()
						return err
					}
					res.Rotated["credentials_secrets"] += encN + plainN
					res.PlaintextReencrypted += plainN
					b, err := json.Marshal(rotObj)
					if err != nil {
						rows.Close()
						return err
					}
					rotSecJSON = string(b)
				}
			}
			credUpdates = append(credUpdates, credUpd{id: id, tok: rotTok, secrets: rotSecJSON})
		}
		rows.Close()

		type idStr struct {
			id  int64
			val string
		}
		var oauthUpdates []idStr
		rows, err = tx.QueryContext(ctx, `SELECT id,client_secret FROM oauth_providers`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id int64
			var sec sql.NullString
			if err := rows.Scan(&id, &sec); err != nil {
				rows.Close()
				return err
			}
			if !sec.Valid || sec.String == "" {
				continue
			}
			res.Inventory["oauth_provider_client_secret"]++
			rt, wasEnc, err := rotateStringValue(sec.String, oldKey, newKey)
			if err != nil {
				rows.Close()
				return err
			}
			res.Rotated["oauth_provider_client_secret"]++
			if !wasEnc {
				res.PlaintextReencrypted++
			}
			oauthUpdates = append(oauthUpdates, idStr{id: id, val: rt})
		}
		rows.Close()

		var rcUpdates []idStr
		rows, err = tx.QueryContext(ctx, `SELECT id,secrets FROM deployment_environments`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id int64
			var sec sql.NullString
			if err := rows.Scan(&id, &sec); err != nil {
				rows.Close()
				return err
			}
			var obj any = map[string]any{}
			if sec.Valid && sec.String != "" {
				_ = json.Unmarshal([]byte(sec.String), &obj)
			}
			res.Inventory["deployment_environment_secrets"] += countNestedStrings(obj)
			rotObj, encN, plainN, err := rotateNestedStrings(obj, oldKey, newKey)
			if err != nil {
				rows.Close()
				return err
			}
			res.Rotated["deployment_environment_secrets"] += encN + plainN
			res.PlaintextReencrypted += plainN
			b, err := json.Marshal(rotObj)
			if err != nil {
				rows.Close()
				return err
			}
			rcUpdates = append(rcUpdates, idStr{id: id, val: string(b)})
		}
		rows.Close()

		type whUpd struct {
			id  string
			val string
		}
		var whUpdates []whUpd
		rows, err = tx.QueryContext(ctx, `SELECT id,secret FROM repository_webhooks`)
		if err == nil {
			for rows.Next() {
				var id string
				var sec sql.NullString
				if err := rows.Scan(&id, &sec); err != nil {
					rows.Close()
					return err
				}
				if !sec.Valid || sec.String == "" {
					continue
				}
				res.Inventory["repository_webhook_secret"]++
				rt, wasEnc, err := rotateStringValue(sec.String, oldKey, newKey)
				if err != nil {
					rows.Close()
					return err
				}
				res.Rotated["repository_webhook_secret"]++
				if !wasEnc {
					res.PlaintextReencrypted++
				}
				whUpdates = append(whUpdates, whUpd{id: id, val: rt})
			}
			rows.Close()
		}

		type snapUpd struct {
			id     int64
			data   string
			digest sql.NullString
			size   sql.NullInt64
		}
		var snapUpdates []snapUpd
		snapRows, err := tx.QueryContext(ctx, `SELECT id,snapshot_data,snapshot_format_version,snapshot_sha256,snapshot_size_bytes FROM executor_snapshots`)
		if err != nil {
			return err
		}
		for snapRows.Next() {
			var id int64
			var raw string
			var ver, sz sql.NullInt64
			var dig sql.NullString
			if err := snapRows.Scan(&id, &raw, &ver, &dig, &sz); err != nil {
				snapRows.Close()
				return err
			}
			data, err := materialJSON(&raw)
			if err != nil || data == nil {
				snapRows.Close()
				return credentials.KeyRotationBadInput("Cannot rotate invalid executor snapshot")
			}
			kind, _ := data["kind"].(string)
			if kind == "ssh_compose_encrypted_v1" {
				if verifySnapshotRowIntegrity(data, ver, dig, sz) != "verified" {
					snapRows.Close()
					return credentials.KeyRotationBadInput("Cannot rotate invalid executor snapshot")
				}
				tok, ok := data["secret"].(string)
				if !ok {
					snapRows.Close()
					return credentials.KeyRotationBadInput("Cannot rotate invalid executor snapshot")
				}
				plain, err := decryptFernet(tok, oldKey)
				if err != nil {
					snapRows.Close()
					return credentials.KeyRotationBadInput("Cannot rotate invalid executor snapshot")
				}
				reEnc, err := fernet.EncryptAndSign(plain, newKey)
				if err != nil {
					snapRows.Close()
					return err
				}
				rotated := fields{"kind": "ssh_compose_encrypted_v1", "secret": string(reEnc)}
				wire, err := legacyjson.SnapshotBytes(rotated)
				if err != nil {
					snapRows.Close()
					return err
				}
				sum := sha256.Sum256(wire)
				res.Inventory["ssh_compose_snapshot"]++
				res.Rotated["ssh_compose_snapshot"]++
				snapUpdates = append(snapUpdates, snapUpd{
					id:     id,
					data:   string(wire),
					digest: sql.NullString{String: hex.EncodeToString(sum[:]), Valid: true},
					size:   sql.NullInt64{Int64: int64(len(wire)), Valid: true},
				})
			} else {
				logical := data
				if kind == "executor_encrypted_v1" {
					tok, ok := data["secret"].(string)
					if !ok {
						snapRows.Close()
						return credentials.KeyRotationBadInput("Cannot rotate invalid executor snapshot")
					}
					plain, err := decryptFernet(tok, oldKey)
					if err != nil {
						snapRows.Close()
						return credentials.KeyRotationBadInput("Cannot rotate invalid executor snapshot")
					}
					ps := string(plain)
					logical, err = materialJSON(&ps)
					if err != nil || logical == nil {
						snapRows.Close()
						return credentials.KeyRotationBadInput("Cannot rotate invalid executor snapshot")
					}
				}
				logicalBytes, err := legacyjson.SnapshotBytes(logical)
				if err != nil {
					snapRows.Close()
					return err
				}
				reEnc, err := fernet.EncryptAndSign(logicalBytes, newKey)
				if err != nil {
					snapRows.Close()
					return err
				}
				env, err := json.Marshal(fields{"kind": "executor_encrypted_v1", "secret": string(reEnc)})
				if err != nil {
					snapRows.Close()
					return err
				}
				res.Inventory["executor_snapshot"]++
				res.Rotated["executor_snapshot"]++
				snapUpdates = append(snapUpdates, snapUpd{id: id, data: string(env), digest: dig, size: sz})
			}
		}
		snapRows.Close()

		var metricsRec sql.NullString
		err = tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=?`, metricsTokenSettingKey).Scan(&metricsRec)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if metricsRec.Valid && metricsRec.String != "" {
			digest, enc, hasColon := strings.Cut(metricsRec.String, ":")
			if hasColon && enc != "" {
				res.Inventory["metrics_token"] = 1
				plain, err := decryptFernet(enc, oldKey)
				if err != nil {
					return credentials.KeyRotationBadInput("encrypted value cannot be decrypted with the current encryption key")
				}
				sum := sha256.Sum256(plain)
				if hex.EncodeToString(sum[:]) != digest {
					return credentials.KeyRotationBadInput("metrics token digest mismatch")
				}
				reEnc, err := fernet.EncryptAndSign(plain, newKey)
				if err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `UPDATE settings SET value=?,updated_at=? WHERE key=?`, digest+":"+string(reEnc), time.Now().Local().Format("2006-01-02T15:04:05.000000"), metricsTokenSettingKey); err != nil {
					return err
				}
				res.Rotated["metrics_token"] = 1
			}
		}

		for _, u := range credUpdates {
			if _, err := tx.ExecContext(ctx, `UPDATE credentials SET token=?,secrets=? WHERE id=?`, u.tok, u.secrets, u.id); err != nil {
				return err
			}
		}
		for _, u := range oauthUpdates {
			if _, err := tx.ExecContext(ctx, `UPDATE oauth_providers SET client_secret=? WHERE id=?`, u.val, u.id); err != nil {
				return err
			}
		}
		for _, u := range rcUpdates {
			if _, err := tx.ExecContext(ctx, `UPDATE deployment_environments SET secrets=? WHERE id=?`, u.val, u.id); err != nil {
				return err
			}
		}
		for _, u := range whUpdates {
			if _, err := tx.ExecContext(ctx, `UPDATE repository_webhooks SET secret=? WHERE id=?`, u.val, u.id); err != nil {
				return err
			}
		}
		for _, u := range snapUpdates {
			if _, err := tx.ExecContext(ctx, `UPDATE executor_snapshots SET snapshot_data=?,snapshot_sha256=?,snapshot_size_bytes=? WHERE id=?`, u.data, u.digest, u.size, u.id); err != nil {
				return err
			}
		}
		return nil
	})
	return res, err
}

func (q *Queue) RotateEncryptionKey(ctx context.Context, value *string, generate bool) (credentials.EncryptionRotationResult, error) {
	var newKey *fernet.Key
	var newKeyStr string
	var err error
	if generate {
		newKey, newKeyStr, err = generateFernetKey()
	} else {
		raw := ""
		if value != nil {
			raw = *value
		}
		newKey, newKeyStr, err = parseFernetKey(raw)
	}
	if err != nil {
		return credentials.EncryptionRotationResult{}, err
	}

	q.rotMu.Lock()
	defer q.rotMu.Unlock()

	q.keyMu.RLock()
	oldKey := q.key
	oldKeyStr := q.encKeyStr
	jwt := q.jwtSecret
	q.keyMu.RUnlock()

	// Stage pending_encryption_key durably before touching encrypted rows.
	if err := q.persistSecretsPayload(jwt, oldKeyStr, &newKeyStr); err != nil {
		return credentials.EncryptionRotationResult{}, err
	}
	res, err := q.rotateEncryptedDataLocked(ctx, oldKey, newKey)
	if err != nil {
		// DB transaction rolled back cleanly; clear pending marker so old key remains clean.
		_ = q.persistSecretsPayload(jwt, oldKeyStr, nil)
		return credentials.EncryptionRotationResult{}, err
	}

	// DB is now encrypted under newKey. Keep oldKey as fallback until secrets file commits.
	q.keyMu.Lock()
	q.key = newKey
	q.encKeyStr = newKeyStr
	q.fallbackKeys = []*fernet.Key{oldKey}
	q.keyMu.Unlock()

	if err := q.persistSecretsPayload(jwt, newKeyStr, nil); err != nil {
		return credentials.EncryptionRotationResult{}, err
	}
	q.keyMu.Lock()
	q.fallbackKeys = nil
	q.keyMu.Unlock()

	res.Fingerprint = keyFingerprint(newKeyStr)
	return res, nil
}

func (q *Queue) recoverPendingEncryptionKeyRotation(ctx context.Context, pendingKey *fernet.Key, pendingKeyStr string) error {
	q.rotMu.Lock()
	defer q.rotMu.Unlock()

	q.keyMu.RLock()
	oldKey := q.key
	jwt := q.jwtSecret
	q.keyMu.RUnlock()

	_, oldUndecryptable, err := q.encryptionInventoryWithKey(ctx, oldKey)
	if err != nil {
		return err
	}
	if oldUndecryptable == 0 {
		// Crash occurred after staging pending_encryption_key, before DB transaction committed.
		if _, err := q.rotateEncryptedDataLocked(ctx, oldKey, pendingKey); err != nil {
			return err
		}
		q.keyMu.Lock()
		q.key = pendingKey
		q.encKeyStr = pendingKeyStr
		q.fallbackKeys = []*fernet.Key{oldKey}
		q.keyMu.Unlock()
		if err := q.persistSecretsPayload(jwt, pendingKeyStr, nil); err != nil {
			return err
		}
		q.keyMu.Lock()
		q.fallbackKeys = nil
		q.keyMu.Unlock()
		return nil
	}

	// Crash likely occurred after DB transaction committed, before final secrets file replace.
	_, pendingUndecryptable, err := q.encryptionInventoryWithKey(ctx, pendingKey)
	if err != nil {
		return err
	}
	if pendingUndecryptable != 0 {
		return errors.New("Cannot recover pending encryption key rotation: encrypted data matches neither journaled key")
	}
	q.keyMu.Lock()
	q.key = pendingKey
	q.encKeyStr = pendingKeyStr
	q.fallbackKeys = []*fernet.Key{oldKey}
	q.keyMu.Unlock()
	if err := q.persistSecretsPayload(jwt, pendingKeyStr, nil); err != nil {
		return err
	}
	q.keyMu.Lock()
	q.fallbackKeys = nil
	q.keyMu.Unlock()
	return nil
}

// MigrateLegacySnapshots atomically encrypts plaintext legacy executor_snapshots without
// altering their recorded integrity metadata.
func (q *Queue) MigrateLegacySnapshots(ctx context.Context) (int, error) {
	q.rotMu.Lock()
	defer q.rotMu.Unlock()
	primary, _ := q.currentEncKeys()
	migrated := 0
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		type upd struct {
			id   int64
			data string
		}
		var updates []upd
		rows, err := tx.QueryContext(ctx, `SELECT id,snapshot_data FROM executor_snapshots`)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id int64
			var raw string
			if err := rows.Scan(&id, &raw); err != nil {
				rows.Close()
				return err
			}
			data, err := materialJSON(&raw)
			if err != nil || data == nil {
				rows.Close()
				return errSnapshotIntegrity
			}
			kind, _ := data["kind"].(string)
			if kind == "executor_encrypted_v1" || kind == "ssh_compose_encrypted_v1" {
				continue
			}
			b, err := legacyjson.SnapshotBytes(data)
			if err != nil {
				rows.Close()
				return err
			}
			tok, err := fernet.EncryptAndSign(b, primary)
			if err != nil {
				rows.Close()
				return err
			}
			env, err := json.Marshal(fields{"kind": "executor_encrypted_v1", "secret": string(tok)})
			if err != nil {
				rows.Close()
				return err
			}
			updates = append(updates, upd{id: id, data: string(env)})
		}
		rows.Close()
		for _, u := range updates {
			if _, err := tx.ExecContext(ctx, `UPDATE executor_snapshots SET snapshot_data=? WHERE id=?`, u.data, u.id); err != nil {
				return err
			}
		}
		migrated = len(updates)
		return nil
	})
	return migrated, err
}
