// Package cli implements container entrypoint commands and local operator commands.
package cli

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/bootstrap"
	rtpl "github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/templates"
	"github.com/dalamudx/ReleaseTracker/backend-go/repository/sqlite"
	"github.com/gin-gonic/gin"
	"golang.org/x/term"
)

const (
	DefaultDataDir       = "/app/backend/data"
	DefaultMigrationsDir = "/app/backend/dbmate/migrations"
	DefaultListenAddr    = "127.0.0.1:18080"
)

// Config holds dependencies for CLI execution; production code uses DefaultConfig.
type Config struct {
	DataDir       string
	MigrationsDir string
	ListenAddr    string
	DBMateBin     string
	Stdin         io.Reader
	Stdout        io.Writer
	Stderr        io.Writer
	LookupEnv     func(string) (string, bool)
	Now           func() time.Time
	ReadPassword  func(prompt string) (string, error)
	RunDBMate     func(ctx context.Context, dbURL, migrationsDir string) error
	ServeFunc     func(ctx context.Context, listenAddr, dataDir string) error
}

func DefaultConfig() Config {
	return Config{
		DataDir:       DefaultDataDir,
		MigrationsDir: DefaultMigrationsDir,
		ListenAddr:    DefaultListenAddr,
		DBMateBin:     "dbmate",
		Stdin:         os.Stdin,
		Stdout:        os.Stdout,
		Stderr:        os.Stderr,
		LookupEnv:     os.LookupEnv,
		Now:           time.Now,
	}
}

func (c Config) normalized() Config {
	if c.LookupEnv == nil {
		c.LookupEnv = os.LookupEnv
	}
	if c.DataDir == "" || c.DataDir == DefaultDataDir {
		if envDir := strings.TrimSpace(c.envString("RELEASETRACKER_DATA_DIR")); envDir != "" {
			c.DataDir = envDir
		}
	}
	if c.DataDir == "" {
		c.DataDir = DefaultDataDir
	}
	if c.MigrationsDir == "" {
		c.MigrationsDir = DefaultMigrationsDir
	}
	if c.ListenAddr == "" {
		c.ListenAddr = DefaultListenAddr
	}
	if c.DBMateBin == "" {
		c.DBMateBin = "dbmate"
	}
	if c.Stdin == nil {
		c.Stdin = os.Stdin
	}
	if c.Stdout == nil {
		c.Stdout = os.Stdout
	}
	if c.Stderr == nil {
		c.Stderr = os.Stderr
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.ReadPassword == nil {
		c.ReadPassword = defaultPasswordReader(c.Stdin, c.Stderr)
	}
	if c.RunDBMate == nil {
		c.RunDBMate = func(ctx context.Context, dbURL, migrationsDir string) error {
			cmd := exec.CommandContext(ctx, c.DBMateBin, "--url", dbURL, "--migrations-dir", migrationsDir, "--no-dump-schema", "migrate")
			cmd.Stdout = c.Stdout
			cmd.Stderr = c.Stderr
			return cmd.Run()
		}
	}
	if c.ServeFunc == nil {
		c.ServeFunc = func(ctx context.Context, listenAddr, dataDir string) error {
			if envAddr := strings.TrimSpace(c.envString("RELEASETRACKER_LISTEN_ADDR")); envAddr != "" {
				listenAddr = envAddr
			}
			gin.SetMode(gin.ReleaseMode)
			listener, err := net.Listen("tcp", listenAddr)
			if err != nil {
				return err
			}
			if strings.EqualFold(strings.TrimSpace(c.envString("RELEASETRACKER_SERVER_MODE")), "full") {
				staticDir := strings.TrimSpace(c.envString("RELEASETRACKER_STATIC_DIR"))
				if staticDir == "" {
					staticDir = "/app/backend/static"
				}
				return bootstrap.ServeFull(ctx, listener, bootstrap.FullServerOptions{
					DataDir:   dataDir,
					StaticDir: staticDir,
					Now:       c.Now,
				})
			}
			return bootstrap.Serve(ctx, listener, dataDir)
		}
	}
	return c
}

func defaultPasswordReader(in io.Reader, promptOut io.Writer) func(string) (string, error) {
	var reader *bufio.Reader
	return func(prompt string) (string, error) {
		if f, ok := in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
			_, _ = io.WriteString(promptOut, prompt)
			b, err := term.ReadPassword(int(f.Fd()))
			_, _ = io.WriteString(promptOut, "\n")
			if err != nil {
				return "", err
			}
			return string(b), nil
		}
		if reader == nil {
			reader = bufio.NewReader(in)
		}
		line, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		if errors.Is(err, io.EOF) && line == "" {
			return "", io.EOF
		}
		return strings.TrimRight(line, "\r\n"), nil
	}
}

type usageError struct{ msg string }

func (e usageError) Error() string { return e.msg }

type parsedArgs struct {
	flags       map[string]bool
	values      map[string]string
	positionals []string
}

func parseArgs(args []string, boolFlags, valueFlags map[string]bool) (parsedArgs, error) {
	out := parsedArgs{
		flags:  map[string]bool{},
		values: map[string]string{},
	}
	endFlags := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !endFlags && a == "--" {
			endFlags = true
			continue
		}
		if !endFlags && strings.HasPrefix(a, "-") && a != "-" {
			if name, val, hasEq := strings.Cut(a, "="); hasEq {
				if valueFlags[name] {
					out.values[name] = val
					continue
				}
				return out, usageError{fmt.Sprintf("unrecognized arguments: %s", a)}
			}
			if boolFlags[a] {
				out.flags[a] = true
				continue
			}
			if valueFlags[a] {
				if i+1 >= len(args) {
					return out, usageError{fmt.Sprintf("argument %s: expected one argument", a)}
				}
				i++
				out.values[a] = args[i]
				continue
			}
			return out, usageError{fmt.Sprintf("unrecognized arguments: %s", a)}
		}
		out.positionals = append(out.positionals, a)
	}
	return out, nil
}

func formatFKField(v sql.NullInt64) string {
	if !v.Valid {
		return "None"
	}
	return strconv.FormatInt(v.Int64, 10)
}

func (c Config) envString(key string) string {
	v, _ := c.LookupEnv(key)
	return v
}

func (c Config) rejectLegacyDB() error {
	return sqlite.RejectLegacyDatabaseOverride(c.DataDir, c.envString(sqlite.LegacyDBPathEnv))
}

func (c Config) effectiveMigrationsDir() string {
	if d := strings.TrimSpace(c.envString("DBMATE_MIGRATIONS_DIR")); d != "" {
		return d
	}
	return c.MigrationsDir
}

func (c Config) runRecoverOnlineRestore() error {
	dbPath := filepath.Join(c.DataDir, "releases.db")
	recovered, err := sqlite.RecoverInterruptedRestore(dbPath)
	if err != nil {
		return err
	}
	if recovered {
		fmt.Fprintln(c.Stdout, "Interrupted online restore checked before startup.")
	}
	return nil
}

func (c Config) runPreMigrationBackup(ctx context.Context) error {
	dbPath := filepath.Join(c.DataDir, "releases.db")
	if !sqlite.PreMigrationBackupEnabled(ctx, dbPath) {
		fmt.Fprintln(c.Stdout, "Pre-migration backup disabled by system.pre_migration_backup=false")
		return nil
	}
	archive, err := sqlite.PreMigrationBackup(
		ctx,
		dbPath,
		filepath.Join(c.DataDir, "system-secrets.json"),
		filepath.Join(c.DataDir, "backups"),
		c.effectiveMigrationsDir(),
	)
	if err != nil {
		return err
	}
	if archive != "" {
		fmt.Fprintf(c.Stdout, "Pre-migration backup: %s\n", archive)
	} else {
		fmt.Fprintln(c.Stdout, "No pending migrations")
	}
	return nil
}

func (c Config) runMigrate(ctx context.Context) error {
	if err := c.rejectLegacyDB(); err != nil {
		return err
	}
	if err := c.runRecoverOnlineRestore(); err != nil {
		return err
	}
	if err := c.runPreMigrationBackup(ctx); err != nil {
		return err
	}
	if err := os.MkdirAll(c.DataDir, 0o700); err != nil {
		return err
	}
	dbPath := filepath.Join(c.DataDir, "releases.db")
	return c.RunDBMate(ctx, "sqlite://"+dbPath, c.effectiveMigrationsDir())
}

// Run executes a ReleaseTracker CLI or entrypoint subcommand and returns the process exit code.
func Run(ctx context.Context, args []string, cfg Config) int {
	c := cfg.normalized()
	if len(args) == 0 {
		fmt.Fprintln(c.Stderr, "usage: releasetracker <command> [args...]")
		return 2
	}
	cmd := args[0]
	rest := args[1:]

	if cmd == "render-template" {
		if len(rest) != 0 {
			fmt.Fprintln(c.Stderr, "usage: releasetracker render-template")
			return 2
		}
		return rtpl.RunSubcommand(c.Stdin, c.Stdout)
	}

	if cmd == "healthcheck" {
		return c.runHealthcheck(ctx, rest)
	}

	if cmd == "serve" {
		if len(rest) != 0 {
			fmt.Fprintln(c.Stderr, "usage: releasetracker serve")
			return 2
		}
		if err := c.ServeFunc(ctx, c.ListenAddr, c.DataDir); err != nil {
			fmt.Fprintln(c.Stderr, "preview server failed")
			return 1
		}
		return 0
	}

	if cmd == "migrate-and-serve" {
		if len(rest) != 0 {
			fmt.Fprintln(c.Stderr, "usage: releasetracker migrate-and-serve")
			return 2
		}
		if err := c.runMigrate(ctx); err != nil {
			fmt.Fprintf(c.Stderr, "error: %v\n", err)
			return 1
		}
		if err := c.ServeFunc(ctx, c.ListenAddr, c.DataDir); err != nil {
			fmt.Fprintln(c.Stderr, "preview server failed")
			return 1
		}
		return 0
	}

	err := c.dispatchOperatorCommand(ctx, cmd, rest)
	if err == nil {
		return 0
	}
	var ue usageError
	if errors.As(err, &ue) {
		fmt.Fprintf(c.Stderr, "usage: releasetracker %s: %s\n", cmd, ue.msg)
		return 2
	}
	fmt.Fprintf(c.Stderr, "error: %v\n", err)
	return 1
}

func (c Config) dispatchOperatorCommand(ctx context.Context, cmd string, rest []string) error {
	switch cmd {
	case "migrate":
		if _, err := parseArgs(rest, nil, nil); err != nil {
			return err
		}
		if len(rest) != 0 {
			return usageError{"unexpected arguments"}
		}
		return c.runMigrate(ctx)

	case "recover-online-restore":
		if len(rest) != 0 {
			return usageError{"unexpected arguments"}
		}
		if err := c.rejectLegacyDB(); err != nil {
			return err
		}
		return c.runRecoverOnlineRestore()

	case "pre-migration-backup":
		if len(rest) != 0 {
			return usageError{"unexpected arguments"}
		}
		if err := c.rejectLegacyDB(); err != nil {
			return err
		}
		return c.runPreMigrationBackup(ctx)

	case "import-legacy-settings":
		if len(rest) != 0 {
			return usageError{"unexpected arguments"}
		}
		if err := c.rejectLegacyDB(); err != nil {
			return err
		}
		imported, err := sqlite.ImportLegacySettings(ctx, c.DataDir, c.LookupEnv, c.Now())
		if err != nil {
			return err
		}
		fmt.Fprintf(c.Stdout, "Imported %d legacy policy settings; previously saved values win.\n", imported)
		return nil

	case "reset-admin-password":
		if len(rest) != 0 {
			return usageError{"unexpected arguments"}
		}
		if err := c.rejectLegacyDB(); err != nil {
			return err
		}
		pw, err := c.ReadPassword("New administrator password: ")
		if err != nil {
			return err
		}
		confirm, err := c.ReadPassword("Confirm new administrator password: ")
		if err != nil {
			return err
		}
		if pw != confirm {
			return errors.New("Administrator passwords do not match")
		}
		if _, err := sqlite.ResetAdminPassword(ctx, c.DataDir, pw); err != nil {
			return err
		}
		fmt.Fprintln(c.Stdout, "Administrator password reset complete; existing sessions were revoked.")
		return nil

	case "inspect-backup":
		parsed, err := parseArgs(rest, nil, nil)
		if err != nil {
			return err
		}
		if len(parsed.positionals) != 1 {
			return usageError{"expected archive path"}
		}
		tmpDir, err := os.MkdirTemp("", "rt-inspect-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmpDir)
		_ = os.Chmod(tmpDir, 0o700)
		manifest, err := sqlite.ValidateArchive(ctx, parsed.positionals[0], tmpDir, false)
		if err != nil {
			return err
		}
		raw, err := json.MarshalIndent(manifest, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintln(c.Stdout, string(raw))
		return nil

	case "restore-backup":
		parsed, err := parseArgs(rest, map[string]bool{"--confirm-stopped": true}, map[string]bool{"--destination": true})
		if err != nil {
			return err
		}
		dest := parsed.values["--destination"]
		if len(parsed.positionals) != 1 || dest == "" {
			return usageError{"expected <archive> --destination <dir> [--confirm-stopped]"}
		}
		if !parsed.flags["--confirm-stopped"] {
			return errors.New("Stop the application and pass --confirm-stopped before restoring")
		}
		manifest, err := sqlite.RestoreToNewDirectory(ctx, parsed.positionals[0], dest, c.Now())
		if err != nil {
			return err
		}
		fmt.Fprintln(c.Stdout, "Restored to a new directory; sessions and OAuth states revoked. Keep the old volume; review pending tasks before enabling deployment.")
		raw, err := json.MarshalIndent(manifest, "", "  ")
		if err != nil {
			return err
		}
		fmt.Fprintln(c.Stdout, string(raw))
		return nil

	case "audit-database":
		if len(rest) != 0 {
			return usageError{"unexpected arguments"}
		}
		if err := c.rejectLegacyDB(); err != nil {
			return err
		}
		violations, err := sqlite.AuditDatabase(ctx, filepath.Join(c.DataDir, "releases.db"))
		for _, v := range violations {
			fmt.Fprintf(c.Stdout, "Foreign key violation: table=%s, rowid=%s, parent=%s, key=%s\n",
				v.Table, formatFKField(v.RowID), v.Parent, formatFKField(v.Key))
		}
		if err != nil {
			return err
		}
		fmt.Fprintln(c.Stdout, "Database relationships verified; no data changed.")
		return nil

	case "prune-orphans":
		parsed, err := parseArgs(rest, map[string]bool{"--dry-run": true, "--confirm-stopped": true}, nil)
		if err != nil {
			return err
		}
		if len(parsed.positionals) != 0 {
			return usageError{"unexpected positional arguments"}
		}
		if err := c.rejectLegacyDB(); err != nil {
			return err
		}
		dbPath := filepath.Join(c.DataDir, "releases.db")
		if parsed.flags["--dry-run"] {
			counts, err := sqlite.PruneOrphansDryRun(ctx, dbPath)
			if err != nil {
				return err
			}
			if counts == nil {
				counts = map[string]int64{}
			}
			raw, err := json.Marshal(map[string]any{"affected_rows": counts, "dry_run": true})
			if err != nil {
				return err
			}
			fmt.Fprintln(c.Stdout, string(raw))
			return nil
		}
		if !parsed.flags["--confirm-stopped"] {
			return errors.New("Stop the application, then pass --confirm-stopped; use --dry-run to preview")
		}
		archive, counts, err := sqlite.PruneOrphansOffline(ctx, c.DataDir, c.Now)
		if archive != "" {
			fmt.Fprintf(c.Stdout, "Unmodified database/key safety copy (may contain orphan rows): %s\n", archive)
		}
		if err != nil {
			return err
		}
		if counts == nil {
			counts = map[string]int64{}
		}
		raw, err := json.Marshal(map[string]any{"affected_rows": counts})
		if err != nil {
			return err
		}
		fmt.Fprintln(c.Stdout, string(raw))
		return nil

	case "acknowledge-restore":
		parsed, err := parseArgs(rest, map[string]bool{"--confirm-reviewed": true}, nil)
		if err != nil {
			return err
		}
		if len(parsed.positionals) != 0 {
			return usageError{"unexpected positional arguments"}
		}
		if err := c.rejectLegacyDB(); err != nil {
			return err
		}
		if !parsed.flags["--confirm-reviewed"] {
			return errors.New("Review remote state and executor configuration, then pass --confirm-reviewed")
		}
		if err := sqlite.AcknowledgeRestore(ctx, filepath.Join(c.DataDir, "releases.db")); err != nil {
			return err
		}
		fmt.Fprintln(c.Stdout, "Restore reviewed; new mutations enabled. Old tasks and approvals remain revoked.")
		return nil

	default:
		return usageError{fmt.Sprintf("unknown command %q", cmd)}
	}
}

func (c Config) runHealthcheck(ctx context.Context, args []string) int {
	parsed, err := parseArgs(args, map[string]bool{}, map[string]bool{"--url": true})
	if err != nil || len(parsed.positionals) != 0 {
		fmt.Fprintln(c.Stderr, "usage: releasetracker healthcheck [--url URL]")
		return 2
	}
	target := strings.TrimSpace(parsed.values["--url"])
	if target == "" {
		target = strings.TrimSpace(c.envString("RELEASETRACKER_HEALTHCHECK_URL"))
	}
	if target == "" {
		target = "http://127.0.0.1:8000/api/health/ready"
	}
	hcCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(hcCtx, http.MethodGet, target, nil)
	if err != nil {
		fmt.Fprintf(c.Stderr, "healthcheck error: %v\n", err)
		return 1
	}
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		fmt.Fprintf(c.Stderr, "healthcheck error: %v\n", err)
		return 1
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(c.Stderr, "healthcheck unhealthy: status=%d\n", resp.StatusCode)
		return 1
	}
	return 0
}
