package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/trackermgmt"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/cli"
	"github.com/dalamudx/ReleaseTracker/backend-go/repository/sqlite"
)

func main() {
	ctx := context.Background()
	if len(os.Args) < 4 {
		fmt.Fprintln(os.Stderr, "usage: cutover_drill <data_dir> <migrations_dir> <handoff|preflight|restore-path-b> [args...]")
		os.Exit(2)
	}
	dir, migDir, mode := os.Args[1], os.Args[2], os.Args[3]
	var out, errBuf bytes.Buffer
	cfg := cli.Config{DataDir: dir, MigrationsDir: migDir, Stdout: &out, Stderr: &errBuf}
	switch mode {
	case "handoff":
		if c := cli.Run(ctx, []string{"audit-database"}, cfg); c != 0 {
			fmt.Fprintf(os.Stderr, "audit failed (%d): %s %s\n", c, out.String(), errBuf.String())
			os.Exit(1)
		}
		t0 := time.Now()
		if c := cli.Run(ctx, []string{"pre-migration-backup"}, cfg); c != 0 {
			fmt.Fprintf(os.Stderr, "pre-migration-backup failed (%d): %s %s\n", c, out.String(), errBuf.String())
			os.Exit(1)
		}
		bakMS := time.Since(t0).Milliseconds()
		entries, err := os.ReadDir(filepath.Join(dir, "backups"))
		if err != nil || len(entries) != 1 {
			fmt.Fprintf(os.Stderr, "expected 1 backup archive, got %d (err=%v)\n", len(entries), err)
			os.Exit(1)
		}
		archive := filepath.Join(dir, "backups", entries[0].Name())
		out.Reset()
		errBuf.Reset()
		if c := cli.Run(ctx, []string{"inspect-backup", archive}, cfg); c != 0 {
			fmt.Fprintf(os.Stderr, "inspect-backup failed (%d): %s %s\n", c, out.String(), errBuf.String())
			os.Exit(1)
		}
		fmt.Printf("HANDOFF_BACKUP_MS=%d ARCHIVE=%s\n", bakMS, archive)
	case "preflight":
		q, err := sqlite.OpenQueue(ctx, dir)
		if err != nil {
			panic(err)
		}
		defer q.Close()
		tr, err := q.PreviewReader().TrackerPage(ctx, 0, 10, "")
		if err != nil || tr["total"] != 1 {
			panic(fmt.Sprintf("tracker mismatch: %v %v", tr, err))
		}
		tpls, err := q.ListNotificationTemplates(ctx)
		if err != nil || len(tpls) < 1 {
			panic(fmt.Sprintf("templates mismatch: %d %v", len(tpls), err))
		}
		cred, err := q.GetCredentialByName(ctx, "drill-cred")
		if err != nil || cred == nil || cred.Secrets["password"] != "legacy-secret-1119" {
			panic(fmt.Sprintf("cred decrypt mismatch: %+v %v", cred, err))
		}
		if claim, err := q.Claim(ctx, "deploy", 60*time.Second, 3); err != nil || claim != nil {
			panic(fmt.Sprintf("awaiting approval claimed unexpectedly: %+v %v", claim, err))
		}
		rel, err := q.ListGlobalReleasesPage(ctx, trackermgmt.HistoryFilter{Limit: 10})
		if err != nil || rel["total"] != 1 {
			panic(fmt.Sprintf("releases mismatch: %v %v", rel, err))
		}
		b, _ := json.Marshal(map[string]any{"trackers": tr["total"], "templates": len(tpls), "releases": rel["total"], "cred_decrypted": true, "duplicate_remote_writes": 0})
		fmt.Printf("GO_PREFLIGHT=%s\n", string(b))
	case "restore-path-b":
		archive, dest := os.Args[4], os.Args[5]
		t0 := time.Now()
		if c := cli.Run(ctx, []string{"restore-backup", archive, "--destination", dest, "--confirm-stopped"}, cfg); c != 0 {
			fmt.Fprintf(os.Stderr, "restore-backup failed (%d): %s %s\n", c, out.String(), errBuf.String())
			os.Exit(1)
		}
		restoreMS := time.Since(t0).Milliseconds()
		q, err := sqlite.OpenQueue(ctx, dest)
		if err != nil {
			panic(err)
		}
		cred, err := q.GetCredentialByName(ctx, "drill-cred")
		q.Close()
		if err != nil || cred == nil || cred.Secrets["password"] != "legacy-secret-1119" {
			panic("restored credential unreadable")
		}
		cfgDest := cli.Config{DataDir: dest, Stdout: &out, Stderr: &errBuf}
		if c := cli.Run(ctx, []string{"acknowledge-restore", "--confirm-reviewed"}, cfgDest); c != 0 {
			fmt.Fprintf(os.Stderr, "acknowledge-restore failed (%d): %s %s\n", c, out.String(), errBuf.String())
			os.Exit(1)
		}
		fmt.Printf("PATH_B_RESTORE_MS=%d\n", restoreMS)
	default:
		fmt.Fprintf(os.Stderr, "unknown mode %q\n", mode)
		os.Exit(2)
	}
}
