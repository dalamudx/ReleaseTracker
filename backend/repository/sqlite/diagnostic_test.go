package sqlite

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"testing"
)

func TestSavedLevelAndSafePreflightCode(t *testing.T) {
	dir, _ := fixture(t)
	p, err := OpenPreview(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if p.LogLevel() != "INFO" {
		t.Fatal("missing level should use INFO")
	}
	p.Close()
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(dir, "releases.db")}).String())
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT OR REPLACE INTO settings(key,value,updated_at) VALUES('system.log_level','WARNING','now')`)
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	p, err = OpenPreview(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if p.LogLevel() != "WARNING" {
		t.Fatal("level drift")
	}
	if PreflightCode(errors.New("synthetic-private-value")) != "preview_unavailable" || PreflightCode(fmt.Errorf("synthetic-private-value: %w", errPair)) != "preview_key_pair_unverified" {
		t.Fatal("untrusted diagnostic escaped")
	}
}
