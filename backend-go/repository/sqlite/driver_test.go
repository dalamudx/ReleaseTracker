package sqlite_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"modernc.org/sqlite"
)

// This is a driver qualification test, not a service startup or a migration.
func TestDriverContract(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	uri := func(name string) string { return (&url.URL{Scheme: "file", Path: filepath.Join(dir, name)}).String() }
	db, err := sql.Open("sqlite", uri("live ?#.db")+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(125)&_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	conn := func() *sql.Conn {
		c, err := db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	reader, writer := conn(), conn()
	exec := func(c *sql.Conn, q string) {
		t.Helper()
		if _, err := c.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	value := func(c *sql.Conn, q string) string {
		t.Helper()
		var v string
		if err := c.QueryRowContext(ctx, q).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	if mode := value(reader, "PRAGMA journal_mode=WAL"); mode != "wal" {
		t.Fatal(mode)
	}
	exec(reader, `CREATE TABLE parent(id INTEGER PRIMARY KEY); CREATE TABLE child(parent_id INTEGER REFERENCES parent(id)); INSERT INTO parent VALUES (1); INSERT INTO child VALUES (1)`)
	checkConn := func(c *sql.Conn) {
		t.Helper()
		if value(c, "PRAGMA foreign_keys") != "1" || value(c, "PRAGMA busy_timeout") != "125" || value(c, "PRAGMA journal_mode") != "wal" {
			t.Fatal("incorrect connection PRAGMAs")
		}
		_, err := c.ExecContext(ctx, "INSERT INTO child VALUES(99)")
		var se *sqlite.Error
		if !errors.As(err, &se) || se.Code() != 787 {
			t.Fatalf("want SQLITE_CONSTRAINT_FOREIGNKEY, got %v", err)
		}
	}
	checkConn(reader)
	checkConn(writer)
	// Hold a committed read snapshot while another connection writes into the WAL.
	exec(reader, "BEGIN")
	if value(reader, "SELECT count(*) FROM child") != "1" {
		t.Fatal("wrong initial state")
	}
	tx, err := writer.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	other := conn()
	competing, err := other.BeginTx(ctx, nil)
	if err == nil {
		competing.Rollback()
		t.Fatal("second writer acquired reserved lock")
	}
	var busy *sqlite.Error
	if !errors.As(err, &busy) || busy.Code() != 5 {
		t.Fatalf("want SQLITE_BUSY, got %v", err)
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO parent VALUES (2); INSERT INTO child VALUES (2)"); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if value(reader, "SELECT count(*) FROM child") != "1" || value(other, "SELECT count(*) FROM child") != "2" {
		t.Fatal("WAL read snapshot was not isolated")
	}
	backup := uri("backup.db")
	err = reader.Raw(func(raw any) error {
		b, err := raw.(interface {
			NewBackup(string) (*sqlite.Backup, error)
		}).NewBackup(backup)
		if err != nil {
			return err
		}
		more, stepErr := b.Step(-1)
		finishErr := b.Finish()
		if more {
			return fmt.Errorf("unfinished backup")
		}
		return errors.Join(stepErr, finishErr)
	})
	if err != nil {
		t.Fatal(err)
	}
	exec(reader, "COMMIT")
	restored, err := sql.Open("sqlite", backup+"?mode=ro&_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	var parents, children, violations int
	if err := restored.QueryRow(`SELECT (SELECT count(*) FROM parent),(SELECT count(*) FROM child),(SELECT count(*) FROM pragma_foreign_key_check)`).Scan(&parents, &children, &violations); err != nil || parents != 1 || children != 1 || violations != 0 {
		t.Fatalf("backup not at pinned committed snapshot: %d %d %d %v", parents, children, violations, err)
	}
	short, cancel := context.WithTimeout(ctx, 25*time.Millisecond)
	defer cancel()
	var sum int64
	err = other.QueryRowContext(short, `WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<1000000000) SELECT sum(x) FROM n`).Scan(&sum)
	if !errors.Is(err, context.DeadlineExceeded) || value(other, "SELECT 1") != "1" {
		t.Fatalf("query not cancelled cleanly: %v", err)
	}
	db.SetMaxIdleConns(0)
	other.Close()
	writer.Close()
	reader.Close()
	checkConn(conn())
}
