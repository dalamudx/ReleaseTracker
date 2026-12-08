package bootstrap

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/repository/sqlite"
	_ "modernc.org/sqlite"
)

func initWorkerTestDB(t *testing.T, dir string) {
	t.Helper()
	migDir := filepath.Join("..", "..", "backend", "dbmate", "migrations")
	entries, err := os.ReadDir(migDir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(dir, "releases.db")}).String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("PRAGMA journal_mode=WAL; CREATE TABLE schema_migrations(version VARCHAR(128) PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		raw, err := os.ReadFile(filepath.Join(migDir, name))
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		upIdx := strings.Index(text, "-- migrate:up")
		if upIdx < 0 {
			continue
		}
		up := text[upIdx:]
		if nl := strings.IndexByte(up, '\n'); nl >= 0 {
			up = up[nl+1:]
		}
		if downIdx := strings.Index(up, "-- migrate:down"); downIdx >= 0 {
			up = up[:downIdx]
		}
		if _, err := db.Exec(up); err != nil {
			t.Fatalf("apply %s: %v", name, err)
		}
		ver, _, _ := strings.Cut(name, "_")
		if _, err := db.Exec("INSERT INTO schema_migrations(version) VALUES(?)", ver); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWave3SchedulerHostPauseResumeDrainAndStop(t *testing.T) {
	dir := t.TempDir()
	initWorkerTestDB(t, dir)
	if err := sqlite.EnsureFreshSystemSecrets(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	harness := &liveRuntimeHarness{dir: dir, now: time.Now}
	if err := harness.StartRuntime(t.Context()); err != nil {
		t.Fatalf("StartRuntime: %v", err)
	}
	harness.PauseScheduler()
	harness.ResumeScheduler()
	if harness.HasActiveWork(true) {
		t.Fatal("expected no active mutation work on fresh DB")
	}
	drainCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := harness.DrainBackground(drainCtx); err != nil {
		t.Fatalf("DrainBackground: %v", err)
	}
	stopCtx, stopCancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer stopCancel()
	if err := harness.StopRuntime(stopCtx); err != nil {
		t.Fatalf("StopRuntime: %v", err)
	}
}
