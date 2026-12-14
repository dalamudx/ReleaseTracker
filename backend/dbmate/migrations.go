// Package dbmate binds restore migrations to the SQL shipped with this build.
package dbmate

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

//go:embed migrations/*.sql
var files embed.FS

var versions = func() []string {
	names, err := fs.Glob(files, "migrations/*.sql")
	if err != nil || len(names) == 0 {
		panic("missing embedded migrations")
	}
	ids := make([]string, 0, len(names))
	for _, name := range names {
		id, _, ok := strings.Cut(filepath.Base(name), "_")
		if !ok || id == "" || strings.Trim(id, "0123456789") != "" || slices.Contains(ids, id) {
			panic("invalid or duplicate migration: " + name)
		}
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}()

func Versions() []string { return slices.Clone(versions) }

func Command(ctx context.Context, bin, dbURL, migrationsDir string) *exec.Cmd {
	return exec.CommandContext(ctx, bin, "--url", dbURL, "--migrations-dir", migrationsDir, "--no-dump-schema", "migrate")
}

// UpgradeCopy runs only bundled migrations against the extracted copy. Never
// inherit the live instance's DATABASE_URL, dbmate overrides or .env file.
func UpgradeCopy(ctx context.Context, stagingDir string) error {
	dir, err := os.MkdirTemp(stagingDir, ".sql-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err := os.CopyFS(dir, files); err != nil {
		return err
	}
	cmd := Command(ctx, "dbmate", "sqlite:releases.db", filepath.Join(filepath.Base(dir), "migrations"))
	cmd.Dir = stagingDir
	cmd.Env = []string{"TMPDIR=.", "TMP=.", "TEMP=."}
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("dbmate staged migration: %w", err)
	}
	return nil
}
