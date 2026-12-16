package sqlite

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dalamudx/ReleaseTracker/backend/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend/domain/legacyjson"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/credentials"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"github.com/fernet/fernet-go"
	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/crypto/ssh"
)

func generateTestEd25519PEM(t *testing.T) string {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(block))
}

func TestCredentialsAndSecurityKeysLifecycle(t *testing.T) {
	q, dir := newTestQueue(t)
	ctx := t.Context()
	adminToken := fixtureApprover(t, q)
	pwHash, err := bcrypt.GenerateFromPassword([]byte("admin-pw"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	execQueue(t, q, `UPDATE users SET password_hash=? WHERE id=77`, string(pwHash))

	access := identity.Access{Reader: sessionQueries{q.db}, KeyFunc: q.JWTKey}
	r := gin.New()
	controller.RegisterCredentials(r, q, access)
	controller.RegisterSecurityKeys(r, q, access)
	controller.RegisterLogin(r, q, access)
	r.GET("/api/auth/me", controller.ReadAccess(access, false), controller.Me)

	call := func(method, path string, body any, tok string) *httptest.ResponseRecorder {
		t.Helper()
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		req := httptest.NewRequest(method, "https://fixture"+path, bytes.NewReader(raw))
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	// 1. SSH private_key validation: invalid rejected, real Ed25519 accepted
	rec := call("POST", "/api/credentials", fields{
		"name": "ssh-bad", "type": "ssh",
		"secrets": fields{"auth_method": "private_key", "private_key": "not-a-key"},
	}, adminToken)
	if rec.Code != 400 {
		t.Fatalf("invalid ssh key should fail 400, got %d %s", rec.Code, rec.Body.String())
	}
	pemKey := generateTestEd25519PEM(t)
	rec = call("POST", "/api/credentials", fields{
		"name": "ssh-key", "type": "ssh",
		"secrets": fields{"auth_method": "private_key", "private_key": pemKey},
	}, adminToken)
	if rec.Code != 200 {
		t.Fatalf("valid ssh key should succeed, got %d %s", rec.Code, rec.Body.String())
	}
	var sshCreated struct {
		ID int64 `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &sshCreated)

	// Verify masking and DB encryption
	rec = call("GET", "/api/credentials/1", nil, adminToken)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "OPENSSH PRIVATE KEY") {
		t.Fatalf("ssh private key leaked or failed: %d %s", rec.Code, rec.Body.String())
	}

	// Seed legacy plaintext credential, webhook secret, metrics token, legacy plaintext snapshot, and SSH snapshot
	execQueue(t, q, `INSERT INTO credentials(name,type,token,secrets,created_at,updated_at) VALUES('legacy-plain','github','ghp_legacy_plaintext','{"token":"ghp_legacy_plaintext"}','2026-01-01','2026-01-01')`)
	execQueue(t, q, `INSERT INTO aggregate_trackers(id,name,enabled,created_at,updated_at) VALUES(1,'agg-1',1,'2026-01-01','2026-01-01')`)
	execQueue(t, q, `INSERT INTO aggregate_tracker_sources(id,aggregate_tracker_id,source_key,source_type,source_config,credential_name,enabled,source_rank,created_at,updated_at) VALUES(1,1,'gh-src','github','{}','legacy-plain',1,0,'2026-01-01','2026-01-01')`)
	execQueue(t, q, `INSERT INTO repository_webhooks(id,tracker_source_id,provider,auth_mode,secret,config,source_identity,created_at,updated_at) VALUES('wh-1',1,'github','shared_secret','plain-wh-sec','{}','org/repo',0,0)`)
	metricsPlain := "metrics-secret-token-value-123456"
	metricsSum := sha256.Sum256([]byte(metricsPlain))
	metricsEnc, err := q.encryptSecret(metricsPlain)
	if err != nil {
		t.Fatal(err)
	}
	execQueue(t, q, `INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES('system.metrics_token_digest',?,'2026-01-01')`, hex.EncodeToString(metricsSum[:])+":"+metricsEnc)

	execQueue(t, q, `INSERT INTO deployment_environments(id,name,type,config,created_at,updated_at) VALUES(1,'rc1','docker','{}','2026-01-01','2026-01-01')`)
	execQueue(t, q, `INSERT INTO trackers(name,type,credential_name,enabled,created_at,updated_at) VALUES('t1','github','legacy-plain',1,'2026-01-01','2026-01-01')`)
	execQueue(t, q, `INSERT INTO executors(id,name,deployment_environment_type,deployment_environment_id,tracker_name,enabled,update_mode,target_ref,created_at,updated_at) VALUES(1,'ex1','docker',1,'t1',1,'manual','{}','2026-01-01','2026-01-01')`)
	legacySnap := fields{"image": "nginx:1.25", "env": []string{"A=1"}}
	legacyBytes, _ := legacyjson.SnapshotBytes(legacySnap)
	legacyHash := sha256.Sum256(legacyBytes)
	execQueue(t, q, `INSERT INTO executor_snapshots(executor_id,trigger,image_at_capture,snapshot_data,snapshot_format_version,snapshot_sha256,snapshot_size_bytes,created_at,updated_at) VALUES(1,'pre_update','nginx:1.25',?,1,?,?,'2026-01-01','2026-01-01')`,
		string(legacyBytes), hex.EncodeToString(legacyHash[:]), len(legacyBytes))

	// Migrate legacy snapshot -> encrypted envelope while preserving original sha256/size
	migrated, err := q.MigrateLegacySnapshots(ctx)
	if err != nil || migrated != 1 {
		t.Fatalf("MigrateLegacySnapshots: migrated=%d err=%v", migrated, err)
	}
	eqQuery(t, q, "executor_encrypted_v1:"+hex.EncodeToString(legacyHash[:]), `SELECT json_extract(snapshot_data,'$.kind')||':'||snapshot_sha256 FROM executor_snapshots WHERE executor_id=1`)

	// 2. Rotate encryption key via HTTP endpoint
	oldKey := q.key
	rec = call("POST", "/api/settings/security-keys/encryption-key", fields{"generate": true}, adminToken)
	if rec.Code != 200 {
		t.Fatalf("rotate encryption key failed: %d %s", rec.Code, rec.Body.String())
	}
	var encRot credentials.EncryptionRotationResult
	_ = json.Unmarshal(rec.Body.Bytes(), &encRot)
	if encRot.PlaintextReencrypted < 3 || encRot.UndecryptableCount != 0 || encRot.Rotated["metrics_token"] != 1 || encRot.Rotated["executor_snapshot"] != 1 {
		t.Fatalf("unexpected encryption rotation stats: %+v", encRot)
	}
	// Old key can no longer decrypt rotated credential
	var rawTok string
	_ = q.db.QueryRowContext(ctx, `SELECT token FROM credentials WHERE name='legacy-plain'`).Scan(&rawTok)
	if !strings.HasPrefix(rawTok, "gAAAAA") {
		t.Fatalf("legacy plaintext was not encrypted: %q", rawTok)
	}
	if _, err := decryptFernet(rawTok, oldKey); err == nil {
		t.Fatalf("old key must not decrypt rotated ciphertext")
	}
	gotCred, err := q.GetCredentialByName(ctx, "legacy-plain")
	if err != nil || gotCred == nil || gotCred.Token != "ghp_legacy_plaintext" {
		t.Fatalf("rotated credential mismatch: %+v err=%v", gotCred, err)
	}

	// 3. Corrupt ciphertext blocks encryption key rotation and rolls back cleanly
	execQueue(t, q, `INSERT INTO credentials(name,type,token,secrets,created_at,updated_at) VALUES('bad-cipher','github','gAAAAABbroken_ciphertext_not_valid','{}','2026-01-01','2026-01-01')`)
	rec = call("POST", "/api/settings/security-keys/encryption-key", fields{"generate": true}, adminToken)
	if rec.Code != 400 {
		t.Fatalf("corrupt ciphertext must block rotation with 400, got %d %s", rec.Code, rec.Body.String())
	}
	// Ensure no stale pending_encryption_key remains after clean rollback
	mat, err := readKeyFileMaterial(filepath.Join(dir, "system-secrets.json"))
	if err != nil || mat.pendingEncryptionKey != nil {
		t.Fatalf("pending key must be cleared on failed rotation: err=%v pending=%v", err, mat.pendingEncryptionKey)
	}
	execQueue(t, q, `DELETE FROM credentials WHERE name='bad-cipher'`)

	// 4. Rotate JWT secret: short rejected 400; valid invalidates old sessions immediately
	rec = call("POST", "/api/settings/security-keys/jwt-secret", fields{"value": "too-short"}, adminToken)
	if rec.Code != 400 {
		t.Fatalf("short jwt secret must fail 400, got %d", rec.Code)
	}
	rec = call("POST", "/api/settings/security-keys/jwt-secret", fields{"generate": true}, adminToken)
	if rec.Code != 200 {
		t.Fatalf("rotate jwt secret failed: %d %s", rec.Code, rec.Body.String())
	}
	var jwtRot credentials.JwtRotationResult
	_ = json.Unmarshal(rec.Body.Bytes(), &jwtRot)
	if !jwtRot.RequiresReauth || jwtRot.InvalidatedSessions < 1 {
		t.Fatalf("unexpected jwt rotation result: %+v", jwtRot)
	}
	// Old token is immediately rejected
	if meRec := call("GET", "/api/auth/me", nil, adminToken); meRec.Code != 401 {
		t.Fatalf("old jwt must be rejected after rotation, got %d", meRec.Code)
	}
	// Re-login uses the rotated JWT secret and succeeds
	loginRec := call("POST", "/api/auth/login", fields{"username": "fixture-admin", "password": "admin-pw"}, "")
	if loginRec.Code != 200 {
		t.Fatalf("login after jwt rotation failed: %d %s", loginRec.Code, loginRec.Body.String())
	}
	var lr identity.LoginResult
	_ = json.Unmarshal(loginRec.Body.Bytes(), &lr)
	if meRec := call("GET", "/api/auth/me", nil, lr.Token.Access); meRec.Code != 200 {
		t.Fatalf("new jwt after rotation failed /me: %d %s", meRec.Code, meRec.Body.String())
	}
}

func TestInterruptedRotationRecoveryAndMissingKeys(t *testing.T) {
	ctx := t.Context()

	// Case A: Crash after staging pending_encryption_key, BEFORE DB commit
	q1, dir1 := newTestQueue(t)
	if _, err := q1.CreateCredential(ctx, credentials.Credential{Name: "c1", Type: "github", Token: "tok-before-crash"}); err != nil {
		t.Fatal(err)
	}
	var k2 fernet.Key
	if err := k2.Generate(); err != nil {
		t.Fatal(err)
	}
	k2Str := k2.Encode()
	if err := q1.persistSecretsPayload(q1.jwtSecret, q1.encKeyStr, &k2Str); err != nil {
		t.Fatal(err)
	}
	q1.Close()

	// Strict OpenQueue rejects pending_encryption_key
	if _, err := OpenQueue(ctx, dir1); err == nil {
		t.Fatal("strict OpenQueue must reject pending_encryption_key")
	}
	// OpenQueueWithRecovery replays DB rotation to k2 and finalizes system-secrets.json
	q1Rec, recovered, err := OpenQueueWithRecovery(ctx, dir1)
	if err != nil || !recovered {
		t.Fatalf("case A recovery failed: recovered=%v err=%v", recovered, err)
	}
	c1, err := q1Rec.GetCredentialByName(ctx, "c1")
	if err != nil || c1 == nil || c1.Token != "tok-before-crash" {
		t.Fatalf("case A decrypted mismatch: %+v err=%v", c1, err)
	}
	q1Rec.Close()
	// Now strict OpenQueue succeeds cleanly under k2
	q1Clean, err := OpenQueue(ctx, dir1)
	if err != nil {
		t.Fatalf("strict OpenQueue after case A recovery failed: %v", err)
	}
	q1Clean.Close()

	// Case B: Crash AFTER DB commit to k2, BEFORE final system-secrets.json update
	q2, dir2 := newTestQueue(t)
	if _, err := q2.CreateCredential(ctx, credentials.Credential{Name: "c2", Type: "github", Token: "tok-after-db-commit"}); err != nil {
		t.Fatal(err)
	}
	var k3 fernet.Key
	if err := k3.Generate(); err != nil {
		t.Fatal(err)
	}
	k3Str := k3.Encode()
	if err := q2.persistSecretsPayload(q2.jwtSecret, q2.encKeyStr, &k3Str); err != nil {
		t.Fatal(err)
	}
	if _, err := q2.rotateEncryptedDataLocked(ctx, q2.key, &k3); err != nil {
		t.Fatal(err)
	}
	q2.Close()

	q2Rec, recovered, err := OpenQueueWithRecovery(ctx, dir2)
	if err != nil || !recovered {
		t.Fatalf("case B recovery failed: recovered=%v err=%v", recovered, err)
	}
	c2, err := q2Rec.GetCredentialByName(ctx, "c2")
	if err != nil || c2 == nil || c2.Token != "tok-after-db-commit" {
		t.Fatalf("case B decrypted mismatch: %+v err=%v", c2, err)
	}
	q2Rec.Close()

	// Case C: Neither journaled key matches encrypted DB -> fail closed, never generate replacement keys
	q3, dir3 := newTestQueue(t)
	if _, err := q3.CreateCredential(ctx, credentials.Credential{Name: "c3", Type: "github", Token: "tok-orphaned"}); err != nil {
		t.Fatal(err)
	}
	var wrong1, wrong2 fernet.Key
	_ = wrong1.Generate()
	_ = wrong2.Generate()
	w2 := wrong2.Encode()
	if err := q3.persistSecretsPayload(q3.jwtSecret, wrong1.Encode(), &w2); err != nil {
		t.Fatal(err)
	}
	q3.Close()
	if _, _, err := OpenQueueWithRecovery(ctx, dir3); err == nil {
		t.Fatal("case C must fail when neither journaled key decrypts DB")
	}

	// Case D: Missing system-secrets.json -> fail closed and NEVER silently create a replacement file
	q4, dir4 := newTestQueue(t)
	q4.Close()
	secFile := filepath.Join(dir4, "system-secrets.json")
	if err := os.Remove(secFile); err != nil {
		t.Fatal(err)
	}
	if _, _, err := OpenQueueWithRecovery(ctx, dir4); err == nil {
		t.Fatal("missing secrets file must fail closed")
	}
	if _, err := os.Stat(secFile); !os.IsNotExist(err) {
		t.Fatalf("OpenQueueWithRecovery must never silently generate replacement system-secrets.json")
	}
}

func TestReleasedCredentialsAndKeys(t *testing.T) {
	dir := os.Getenv("RT_CRED_KEYS_DB")
	if dir == "" {
		t.Skip("requires released credentials-keys oracle")
	}
	q, err := OpenQueue(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	var meta struct {
		AdminToken string `json:"admin_token"`
		GHID       int64  `json:"gh_id"`
		SSHID      int64  `json:"ssh_id"`
		GHTok      string `json:"gh_tok"`
		SSHPW      string `json:"ssh_pw"`
		OIDCSec    string `json:"oidc_sec"`
		Cases      []struct {
			Name   string `json:"name"`
			Method string `json:"method"`
			Path   string `json:"path"`
			Code   int    `json:"code"`
			Body   any    `json:"body"`
		} `json:"cases"`
	}
	raw, err := os.ReadFile(filepath.Join(dir, "cred_keys_meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &meta); err != nil {
		t.Fatal(err)
	}

	// Verify Go reads 1.1.19 Fernet ciphertexts cleanly
	gh, err := q.GetCredential(t.Context(), meta.GHID)
	if err != nil || gh == nil || gh.Token != meta.GHTok {
		t.Fatalf("go failed to decrypt 1.1.19 github token: %+v err=%v", gh, err)
	}
	sshCred, err := q.GetCredential(t.Context(), meta.SSHID)
	if err != nil || sshCred == nil || sshCred.Secrets["password"] != meta.SSHPW {
		t.Fatalf("go failed to decrypt 1.1.19 ssh secrets: %+v err=%v", sshCred, err)
	}

	access := identity.Access{Reader: sessionQueries{q.db}, KeyFunc: q.JWTKey}
	r := gin.New()
	controller.RegisterCredentials(r, q, access)
	controller.RegisterSecurityKeys(r, q, access)

	for _, c := range meta.Cases {
		var body any
		switch c.Name {
		case "update-ssh-type-blocked":
			body = fields{"type": "github"}
		case "create-docker-cred":
			body = fields{"name": "dk-temp", "type": "docker", "token": "dckr_pat_999988887777"}
		case "create-dup-400":
			body = fields{"name": "dk-temp", "type": "docker", "token": "x"}
		}
		var b []byte
		if body != nil {
			b, _ = json.Marshal(body)
		}
		req := httptest.NewRequest(c.Method, "https://fixture"+c.Path, bytes.NewReader(b))
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Authorization", "Bearer "+meta.AdminToken)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != c.Code {
			t.Fatalf("case %s (%s %s): HTTP %d want %d body=%s", c.Name, c.Method, c.Path, rec.Code, c.Code, rec.Body.String())
		}
		var got any
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("case %s bad json: %v", c.Name, err)
		}
		if c.Name == "list-creds" {
			for _, item := range got.(map[string]any)["items"].([]any) {
				m := item.(map[string]any)
				delete(m, "created_at")
				delete(m, "updated_at")
			}
		} else if c.Name == "get-cred" {
			m := got.(map[string]any)
			delete(m, "created_at")
			delete(m, "updated_at")
		}
		if !reflect.DeepEqual(got, c.Body) {
			t.Fatalf("case %s mismatch got=%#v want=%#v", c.Name, got, c.Body)
		}
	}

	// Go creates a new credential, rotates encryption key & JWT secret for 1.1.19 readback
	goCredToken := "go_pat_abcdef123456"
	if _, err := q.CreateCredential(t.Context(), credentials.Credential{Name: "go-created", Type: "github", Token: goCredToken}); err != nil {
		t.Fatal(err)
	}
	encRes, err := q.RotateEncryptionKey(t.Context(), nil, true)
	if err != nil {
		t.Fatalf("RotateEncryptionKey: %v", err)
	}
	jwtRes, err := q.RotateJWTSecret(t.Context(), nil, true)
	if err != nil {
		t.Fatalf("RotateJWTSecret: %v", err)
	}

	// Also prepare an interrupted-rotation copy for 1.1.19 to recover
	if err := q.Close(); err != nil {
		t.Fatal(err)
	}
	stagedDir := filepath.Join(dir, "interrupted_for_py")
	if err := os.MkdirAll(stagedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, fn := range []string{"releases.db", "system-secrets.json"} {
		data, err := os.ReadFile(filepath.Join(dir, fn))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(stagedDir, fn), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var nextPending fernet.Key
	_ = nextPending.Generate()
	pStr := nextPending.Encode()
	stagedSec := filepath.Join(stagedDir, "system-secrets.json")
	var secMap map[string]any
	secBytes, _ := os.ReadFile(stagedSec)
	_ = json.Unmarshal(secBytes, &secMap)
	secMap["pending_encryption_key"] = pStr
	if err := writeSecretsFileAtomically(stagedSec, secMap); err != nil {
		t.Fatal(err)
	}

	outBytes, _ := json.Marshal(fields{
		"go_cred_token": goCredToken,
		"new_enc_fp":    encRes.Fingerprint,
		"new_jwt_fp":    jwtRes.Fingerprint,
	})
	if err := os.WriteFile(filepath.Join(dir, "cred_keys_out.json"), outBytes, 0o600); err != nil {
		t.Fatal(err)
	}
}
