package sqlite

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/fernet/fernet-go"
)

// Build a synthetic database from the actual released up migrations without needing dbmate in CI.
func fixture(t *testing.T) (string, *fernet.Key) {
	return schemaFixture(t, false)
}

func schemaFixture(t *testing.T, current bool) (string, *fernet.Key) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "copy #1?")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "releases.db")
	if err := os.WriteFile(path, schemaImage(t, current), 0600); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path}).String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	key := new(fernet.Key)
	if err := key.Generate(); err != nil {
		t.Fatal(err)
	}
	writeKeys(t, dir, key)
	tok, err := fernet.EncryptAndSign([]byte("synthetic credential"), key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO credentials(name,type,token,created_at,updated_at) VALUES('synthetic','docker',?,'now','now')`, string(tok)); err != nil {
		t.Fatal(err)
	}
	return dir, key
}

// Only cache closed, unseeded databases. Each test gets its own file and key.
var (
	schemaMu     sync.Mutex
	schemaImages = make(map[bool][]byte)
)

func schemaImage(t *testing.T, current bool) []byte {
	t.Helper()
	schemaMu.Lock()
	defer schemaMu.Unlock()
	if image := schemaImages[current]; image != nil {
		return image
	}
	path := filepath.Join(t.TempDir(), "schema.db")
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path}).String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TABLE schema_migrations(version TEXT PRIMARY KEY)`)
	raw, err := os.ReadFile("../../testdata/baseline/release.json")
	if err != nil {
		t.Fatal(err)
	}
	var release struct {
		Migrations []string `json:"migrations"`
	}
	if err = json.Unmarshal(raw, &release); err != nil {
		t.Fatal(err)
	}
	if current {
		release.Migrations, err = filepath.Glob("../../dbmate/migrations/*.sql")
		if err != nil {
			t.Fatal(err)
		}
		for i, name := range release.Migrations {
			release.Migrations[i] = filepath.Base(name)
		}
	}
	for _, name := range release.Migrations {
		raw, err := os.ReadFile(filepath.Join("../../dbmate/migrations", name))
		if err != nil {
			t.Fatal(err)
		}
		up, _, ok := strings.Cut(string(raw), "-- migrate:down")
		if !ok {
			t.Fatalf("no down marker: %s", name)
		}
		exec(up)
		version, _, _ := strings.Cut(name, "_")
		exec(`INSERT INTO schema_migrations VALUES(?)`, version)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	image, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	schemaImages[current] = image
	return image
}

func writeKeys(t *testing.T, dir string, k *fernet.Key) {
	t.Helper()
	raw, _ := json.Marshal(map[string]string{"jwt_secret": strings.Repeat("x", 32), "encryption_key": k.Encode()})
	if err := os.WriteFile(filepath.Join(dir, "system-secrets.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestPreviewArchivedEnvironment(t *testing.T) {
	dir, _ := fixture(t)
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(dir, "releases.db")}).String())
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO runtime_connections(id,name,type,config,created_at,updated_at) VALUES(7,'archived','docker','{}','now','now');
		INSERT INTO executors(id,name,runtime_type,runtime_connection_id,tracker_name,update_mode,target_ref,created_at,updated_at) VALUES(1,'demo','docker',7,'app','manual','{}','now','now')`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	p, err := OpenPreview(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	list, err := p.Executors(t.Context(), 0, 20, "archived")
	if err != nil || list["total"] != int64(1) {
		t.Fatalf("list: %v %v", list, err)
	}
	item, err := p.Executor(t.Context(), 1)
	if err != nil || item["deployment_environment_id"] != int64(7) || item["runtime_connection_id"] != nil || item["deployment_environment_type"] != "docker" || item["runtime_type"] != nil {
		t.Fatalf("detail: %v %v", item, err)
	}
}
func TestSchemaFixtureIsolation(t *testing.T) {
	for name, current := range map[string]bool{"baseline": false, "current": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			first, key := schemaFixture(t, current)
			second, other := schemaFixture(t, current)
			if *key == *other {
				t.Fatal("fixtures share an encryption key")
			}
			if err := os.Truncate(filepath.Join(first, "releases.db"), 0); err != nil {
				t.Fatal(err)
			}
			p, err := OpenPreview(t.Context(), second)
			if err != nil {
				t.Fatal(err)
			}
			defer p.Close()
			if p.legacy == current {
				t.Fatal("wrong fixture schema")
			}
		})
	}
}

func TestPreviewAcceptsOnlyFrozenPairedCopy(t *testing.T) {
	ctx := t.Context()
	dir, _ := fixture(t)
	p, err := OpenPreview(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	if err := p.Ready(ctx); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"query_only", "foreign_keys"} {
		var on int
		if p.db.QueryRow("PRAGMA "+name).Scan(&on) != nil || on != 1 {
			t.Fatal(name)
		}
	}
	if _, err = p.db.Exec(`DELETE FROM schema_migrations`); err == nil {
		t.Fatal("read-only database accepted a write")
	}
	path := filepath.Join(dir, "system-secrets.json")
	if err = os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	writeKeys(t, dir, new(fernet.Key))
	if !errors.Is(p.Ready(ctx), errMutable) {
		t.Fatal("key replacement not detected")
	}
	if _, err = OpenPreview(ctx, dir); !errors.Is(err, errPair) {
		t.Fatal("expected mismatched key", err)
	}
}

func TestSessionUsesPersistedAdminID(t *testing.T) {
	dir, _ := fixture(t)
	u := url.URL{Scheme: "file", Path: filepath.Join(dir, "releases.db")}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO users(id,username,email,password_hash,created_at) VALUES(9,'renamed','first@example.invalid','','2025-01-02T03:04:05+00:00'),(10,'admin','second@example.invalid','','2025-01-02T03:04:05+00:00');
 INSERT INTO sessions(user_id,token_hash,expires_at,created_at) VALUES(9,'first','2030-01-02T03:04:05','2025-01-02T03:04:05'),(10,'second','2030-01-02T03:04:05','2025-01-02T03:04:05');
 INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES('system.admin_user_id','9','2025-01-02');`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	p, err := OpenPreview(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	for hash, expected := range map[string]bool{"first": true, "second": false} {
		s, err := p.Session(t.Context(), hash)
		if err != nil || s == nil || s.Admin != expected || s.User.Created != "2025-01-02T03:04:05Z" {
			t.Fatalf("%s: incorrect session mapping (%v)", hash, err)
		}
	}
}
func TestPreviewRejectsMissingFilesAndSidecars(t *testing.T) {
	dir := t.TempDir()
	if _, err := OpenPreview(t.Context(), dir); !errors.Is(err, errFiles) {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatal("created files", err)
	}
	for _, s := range []string{"-wal", "-shm", "-journal"} {
		path := filepath.Join(dir, "releases.db"+s)
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenPreview(t.Context(), dir); !errors.Is(err, errMutable) {
			t.Fatal(s, err)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}
