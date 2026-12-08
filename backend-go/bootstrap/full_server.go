package bootstrap

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/api/controller"
	domainid "github.com/dalamudx/ReleaseTracker/backend-go/domain/identity"
	"github.com/dalamudx/ReleaseTracker/backend-go/api/middleware"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/outboundhttp"
	rtpl "github.com/dalamudx/ReleaseTracker/backend-go/internal/adapter/templates"
	"github.com/dalamudx/ReleaseTracker/backend-go/internal/diagnostic"
	"github.com/dalamudx/ReleaseTracker/backend-go/repository/sqlite"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/notifications"
	trackermgmtuc "github.com/dalamudx/ReleaseTracker/backend-go/usecase/trackermgmt"
	"github.com/gin-gonic/gin"
)

// FullServerOptions configures the full release-candidate HTTP server.
type FullServerOptions struct {
	DataDir        string
	StaticDir      string
	Now            func() time.Time
	DisableWorkers bool
}

type liveRuntimeHarness struct {
	mu             sync.RWMutex
	dir            string
	queue          *sqlite.Queue
	backup         *sqlite.InstanceBackup
	clients        *runtimeClients
	workers        *workerHost
	tplRenderer    *rtpl.SubprocessRenderer
	logger         *slog.Logger
	now            func() time.Time
	disableWorkers bool
}

func (h *liveRuntimeHarness) current() (*sqlite.Queue, *sqlite.InstanceBackup) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.queue, h.backup
}

func (h *liveRuntimeHarness) CurrentQueue() *sqlite.Queue {
	q, _ := h.current()
	return q
}

func (h *liveRuntimeHarness) CurrentBackup() *sqlite.InstanceBackup {
	_, b := h.current()
	return b
}

func (h *liveRuntimeHarness) CurrentClients() *runtimeClients {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.clients
}

func (h *liveRuntimeHarness) StartRuntime(ctx context.Context) error {
	q, err := sqlite.OpenQueue(ctx, h.dir)
	if err != nil {
		return err
	}
	bk := sqlite.NewInstanceBackup(q, sqlite.InstanceBackupOptions{Now: h.now})
	rc := newRuntimeClients(q)
	deliverer := notifications.Deliverer{
		Sender:   outboundhttp.Client{Setting: q.SettingValue},
		Renderer: h.tplRenderer,
	}
	wh := newWorkerHost(q, bk, rc, deliverer, h.logger, h.now)
	h.mu.Lock()
	h.queue = q
	h.backup = bk
	h.clients = rc
	h.workers = wh
	h.mu.Unlock()
	if !h.disableWorkers {
		wh.Start(context.Background())
	}
	return nil
}

func (h *liveRuntimeHarness) StopRuntime(ctx context.Context) error {
	h.mu.Lock()
	wh := h.workers
	rc := h.clients
	q := h.queue
	h.workers = nil
	h.clients = nil
	h.queue = nil
	h.backup = nil
	h.mu.Unlock()
	var errs []error
	if wh != nil {
		if err := wh.Drain(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if rc != nil {
		rc.Close()
	}
	if q != nil {
		if err := q.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (h *liveRuntimeHarness) PauseScheduler() {
	h.mu.RLock()
	wh := h.workers
	h.mu.RUnlock()
	if wh != nil {
		wh.Pause()
	}
}

func (h *liveRuntimeHarness) ResumeScheduler() {
	h.mu.RLock()
	wh := h.workers
	h.mu.RUnlock()
	if wh != nil {
		wh.Resume()
	}
}

func (h *liveRuntimeHarness) DrainBackground(ctx context.Context) error {
	h.mu.RLock()
	wh := h.workers
	h.mu.RUnlock()
	if wh != nil {
		return wh.Drain(ctx)
	}
	return nil
}

func (h *liveRuntimeHarness) HasActiveWork(allowFetch bool) bool {
	h.mu.RLock()
	wh := h.workers
	h.mu.RUnlock()
	if wh == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return wh.HasActiveWork(ctx, allowFetch)
}

type liveSessionReader struct{ h *liveRuntimeHarness }

func (r liveSessionReader) Session(ctx context.Context, hash string) (*domainid.Session, error) {
	q, _ := r.h.current()
	if q == nil {
		return nil, identity.ErrUnavailable
	}
	return q.SessionReader().Session(ctx, hash)
}

func (r liveSessionReader) PasswordResetRequired(ctx context.Context) (bool, error) {
	q, _ := r.h.current()
	if q == nil {
		return false, identity.ErrUnavailable
	}
	return q.SessionReader().PasswordResetRequired(ctx)
}

// ServeFull starts the full Go HTTP server with static frontend, management APIs, and graceful shutdown.
func ServeFull(ctx context.Context, listener net.Listener, opts FullServerOptions) error {
	var level slog.LevelVar
	logger := diagnostic.New(os.Stdout, &level)
	if sqlite.LegacyPathConflicts(opts.DataDir, os.Getenv(sqlite.LegacyDBPathEnv)) {
		logger.Error("server.startup_failed", "component", "sqlite", "reason", "legacy_path_conflict")
		return errors.New("RELEASETRACKER_DB_PATH override conflicts with fixed data directory")
	}
	if err := sqlite.EnsureFreshSystemSecrets(ctx, opts.DataDir); err != nil {
		logger.Error("server.startup_failed", "component", "secrets", "error", err)
		return err
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	exePath, _ := os.Executable()
	var tplRenderer *rtpl.SubprocessRenderer
	if exePath != "" {
		tplRenderer = rtpl.NewSubprocessRenderer(exePath)
	}
	harness := &liveRuntimeHarness{dir: opts.DataDir, now: nowFn, logger: logger, tplRenderer: tplRenderer, disableWorkers: opts.DisableWorkers}
	restore := sqlite.NewOnlineRestore(filepath.Join(opts.DataDir, "releases.db"), harness, nowFn)
	if err := restore.Open(ctx); err != nil {
		logger.Error("server.startup_failed", "component", "sqlite", "error", err)
		return err
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = restore.Close(closeCtx)
	}()

	q, _ := harness.current()
	if q == nil {
		return errors.New("storage queue failed to initialize")
	}
	level.Set(diagnostic.Level(q.CurrentLogLevel(ctx)))
	if bootPw, err := q.EnsureAdminUser(ctx); err != nil {
		logger.Error("server.startup_failed", "component", "auth", "error", err)
		return err
	} else if bootPw != "" {
		logger.Info("Bootstrap admin user created; one-time bootstrap admin password: " + bootPw)
	}

	access := identity.Access{
		Reader: liveSessionReader{h: harness},
		KeyFunc: func() []byte {
			if cur, _ := harness.current(); cur != nil {
				return cur.JWTKey()
			}
			return nil
		},
	}

	preview := q.PreviewReader()
	health := controller.Health{Check: func(cctx context.Context) error {
		if restore.IsMaintenanceOrClosing() {
			return errors.New("online restore in progress")
		}
		cur, _ := harness.current()
		if cur == nil {
			return errors.New("storage unavailable")
		}
		return cur.Ping(cctx)
	}}

	r := gin.New()
	r.Use(middleware.Requests(logger))
	r.Use(controller.RestoreMaintenanceMiddleware(restore, ""))
	limiter := controller.NewLoginRateLimiter(20, 100, time.Minute, nowFn)
	controller.ConfigureHTTPSecurity(r, q, limiter)

	// Core read & probe routes
	r.GET("/api/health/live", health.Live)
	r.GET("/api/health/ready", health.Ready)
	r.GET("/api/auth/me", controller.ReadAccess(access, false), controller.Me)
	admin := controller.ReadAccess(access, true)
	r.GET("/api/tasks", admin, controller.TaskList(preview))
	r.GET("/api/tasks/:id", admin, controller.TaskDetail(preview))
	r.GET("/api/executors", admin, controller.ExecutorList(preview))
	r.GET("/api/executors/:executor_id", admin, controller.ExecutorDetail(preview))
	r.GET("/api/executors/:executor_id/history", admin, controller.ExecutorHistory(preview))
	r.POST("/api/trackers/version-preview", controller.PreviewAccess(access), controller.VersionPreview)
	manage := controller.TrackerManagement(preview)
	r.GET("/api/trackers", admin, manage)
	r.GET("/api/trackers/:tracker_name", admin, manage)
	r.GET("/api/trackers/:tracker_name/config", admin, manage)
	r.GET("/api/trackers/:tracker_name/releases/history", admin, controller.TrackerHistory(preview))
	r.GET("/api/trackers/:tracker_name/selection-diagnostics", admin, controller.TrackerDiagnostics(preview))
	r.GET("/api/trackers/:tracker_name/current", admin, controller.CurrentView(preview))
	r.GET("/api/releases/latest", admin, controller.LatestCurrent(preview))

	// Auth, sessions, OIDC
	controller.RegisterLogin(r, q, access)
	controller.RegisterLogout(r, q)
	controller.RegisterRefresh(r, q)
	controller.RegisterBrowserSessions(r, q, access)
	controller.RegisterOIDC(r, q, access, &identity.OIDCClient{})

	// Settings, credentials, keys, observability, backups
	controller.RegisterSettings(r, q, access)
	controller.RegisterCredentials(r, q, access)
	controller.RegisterSecurityKeys(r, q, access)
	controller.RegisterObservability(r, q, access, controller.ObservabilityOptions{Now: nowFn, ScrapeTimeout: 5 * time.Second})
	controller.RegisterTaskClear(r, q, access)
	controller.RegisterBackups(r, func() controller.BackupService {
		_, b := harness.current()
		if b == nil {
			return nil
		}
		return b
	}, restore, access)

	// Notifications & templates (subprocess renderer uses this Go binary)
	// Reuse subprocess template renderer initialized with harness
	deliverer := notifications.Deliverer{
		Sender:   outboundhttp.Client{Setting: q.SettingValue},
		Renderer: tplRenderer,
	}
	controller.RegisterNotifiers(r, q, access, deliverer)
	controller.RegisterNotificationTemplates(r, q, access, tplRenderer)

	// Trackers, executors, snapshots, tasks, deployment plans
	controller.RegisterTrackerWrites(r, trackermgmtuc.Admin{Store: q})
	controller.RegisterExecutorHistoryWrites(r, q)
	controller.RegisterExecutorRuns(r, q)
	controller.RegisterSnapshotReads(r, q)
	controller.RegisterSnapshotLocks(r, q)
	controller.RegisterTaskCommands(r, q)
	controller.RegisterSPAListReads(r, q, access)
	registerRuntimeAndApprovalRoutes(r, q, harness.CurrentClients(), access)

	// Production static frontend & dynamic <base href> / CSP nonce
	controller.RegisterStaticFrontend(r, opts.StaticDir, func(cctx context.Context) string {
		cur, _ := harness.current()
		if cur == nil {
			return ""
		}
		v, _ := cur.SystemBaseURL(cctx)
		return strings.TrimSpace(v)
	})

	s := &http.Server{Handler: r, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second}
	done := make(chan error, 1)
	go func() { done <- s.Serve(listener) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := s.Shutdown(shutdown)
		if err != nil {
			_ = s.Close()
		}
		if serveErr := <-done; !errors.Is(serveErr, http.ErrServerClosed) {
			return errors.Join(err, serveErr)
		}
		return err
	}
}
