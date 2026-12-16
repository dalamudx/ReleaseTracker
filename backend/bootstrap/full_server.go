package bootstrap

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/api/controller"
	"github.com/dalamudx/ReleaseTracker/backend/api/middleware"
	domainid "github.com/dalamudx/ReleaseTracker/backend/domain/identity"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/outboundhttp"
	"github.com/dalamudx/ReleaseTracker/backend/internal/adapter/source"
	rtpl "github.com/dalamudx/ReleaseTracker/backend/internal/adapter/templates"
	"github.com/dalamudx/ReleaseTracker/backend/internal/diagnostic"
	"github.com/dalamudx/ReleaseTracker/backend/repository/sqlite"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/fetch"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/notifications"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/observability"
	trackermgmtuc "github.com/dalamudx/ReleaseTracker/backend/usecase/trackermgmt"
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
	backupCounters observability.BackupCounters
	buildRouter    func(*sqlite.Queue, *runtimeClients, bool) http.Handler
	activeRouter   atomic.Pointer[http.Handler]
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
	q, _, err := sqlite.OpenQueueWithRecovery(ctx, h.dir)
	if err != nil {
		return err
	}
	if err := q.EnsureAdminUser(ctx); err != nil {
		_ = q.Close()
		return err
	}
	setupPending, err := q.AdminSetupPending(ctx)
	if err != nil {
		_ = q.Close()
		return err
	}
	bk := sqlite.NewInstanceBackup(q, sqlite.InstanceBackupOptions{Now: h.now, Counters: &h.backupCounters})
	pending, err := bk.RestoreReviewRequired(ctx)
	if err != nil {
		_ = q.Close()
		return err
	}
	rc := newRuntimeClients(q)
	deliverer := notifications.Deliverer{
		Sender:   outboundhttp.Client{Setting: q.SettingValue},
		Renderer: h.tplRenderer,
	}
	wh := newWorkerHost(q, bk, rc, deliverer, h.logger, h.now)
	var built http.Handler
	if h.buildRouter != nil {
		built = h.buildRouter(q, rc, setupPending)
	}
	h.mu.Lock()
	h.queue = q
	h.backup = bk
	h.clients = rc
	h.workers = wh
	h.mu.Unlock()
	// Even startup work such as outbox recovery must wait for setup and restore review.
	if pending || setupPending {
		wh.Pause()
	} else if !h.disableWorkers {
		wh.Start(context.Background())
	}
	if built != nil {
		h.activeRouter.Store(&built)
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
	disabled := h.disableWorkers
	h.mu.RUnlock()
	if wh != nil {
		if pending, err := wh.queue.AdminSetupPending(context.Background()); err != nil || pending {
			return
		}
		if pending, err := wh.backup.RestoreReviewRequired(context.Background()); err != nil || pending {
			return
		}
		wh.Resume()
		if !disabled && !wh.IsStarted() {
			wh.Start(context.Background())
		}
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

func extractBasePath(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return ""
	}
	if u, err := url.Parse(rawURL); err == nil && u.Path != "" {
		return strings.TrimRight(u.Path, "/")
	}
	return ""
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
	limiter := controller.NewLoginRateLimiter(20, 100, time.Minute, nowFn)

	access := identity.Access{
		Reader: liveSessionReader{h: harness},
		KeyFunc: func() []byte {
			if cur, _ := harness.current(); cur != nil {
				return cur.JWTKey()
			}
			return nil
		},
	}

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

	baseURLFn := func(cctx context.Context) string {
		cur, _ := harness.current()
		if cur == nil {
			return ""
		}
		v, _ := cur.SystemBaseURL(cctx)
		return strings.TrimSpace(v)
	}

	// Build the inner router against the active *sqlite.Queue and *runtimeClients so
	// every OnlineRestore swap atomically rebinds all ~134 routes without stale DB handles.
	harness.buildRouter = func(q *sqlite.Queue, rc *runtimeClients, setupPending bool) http.Handler {
		r := gin.New()
		r.Use(middleware.RecordRoute)
		controller.ConfigureHTTPSecurity(r, q, limiter)
		preview := q.PreviewReader()

		// Core read & probe routes
		r.GET("/api/health/live", health.Live)
		r.GET("/api/health/ready", health.Ready)
		var setup *identity.SetupCode
		if setupPending {
			var code string
			setup, code = identity.NewSetupCode(nowFn)
			// A restored instance must still show the new code if the previous log level was ERROR.
			diagnostic.New(os.Stdout, new(slog.LevelVar)).Info("Setup code: " + code + " (valid for 30 minutes). Open the web interface to set the administrator password.")
		}
		controller.RegisterAdminSetup(r, q, setup, harness.ResumeScheduler)
		r.GET("/api/auth/me", controller.ReadAccess(access, false), controller.Me)
		admin := controller.ReadAccess(access, true)
		r.GET("/api/tasks", admin, controller.TaskList(preview))
		r.GET("/api/tasks/:id", admin, controller.TaskDetail(preview))
		r.GET("/api/executors", admin, controller.ExecutorList(preview))
		r.GET("/api/executors/:executor_id", admin, controller.ExecutorDetail(preview))
		r.GET("/api/executors/:executor_id/history", admin, controller.ExecutorHistory(preview))
		r.POST("/api/trackers/version-preview", controller.PreviewAccess(access), controller.VersionPreview)
		controller.RegisterSourcePreview(r, access, trackermgmtuc.SourcePreview{
			Resolve:   q.PreviewDiscoverySource,
			NewReader: func() fetch.Reader { return source.ReleaseReader(nil) },
		})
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
		controller.RegisterObservability(r, q, access, controller.ObservabilityOptions{
			Now:           nowFn,
			ScrapeTimeout: 5 * time.Second,
			Backup:        &harness.backupCounters,
		})
		controller.RegisterTaskClear(r, q, access)
		controller.RegisterBackups(r, func() controller.BackupService {
			_, b := harness.current()
			if b == nil {
				return nil
			}
			return b
		}, restore, access)

		// Notifications & templates (subprocess renderer uses this Go binary)
		deliverer := notifications.Deliverer{
			Sender:   outboundhttp.Client{Setting: q.SettingValue},
			Renderer: tplRenderer,
		}
		controller.RegisterNotifiers(r, q, access, deliverer)
		controller.RegisterNotificationTemplates(r, q, access, tplRenderer)
		controller.RegisterRuleTemplates(r, q, access)

		// Trackers, executors, snapshots, tasks, deployment plans
		controller.RegisterTrackerWrites(r, trackermgmtuc.Admin{Store: q})
		controller.RegisterExecutorHistoryWrites(r, q)
		controller.RegisterExecutorRuns(r, q)
		controller.RegisterSnapshotReads(r, q)
		controller.RegisterSnapshotLocks(r, q)
		controller.RegisterTaskCommands(r, q)
		controller.RegisterSPAListReads(r, q, access)
		registerRuntimeAndApprovalRoutes(r, q, rc, access)

		// Production static frontend & dynamic <base href> / CSP nonce
		controller.RegisterStaticFrontend(r, opts.StaticDir, baseURLFn)
		return r
	}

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

	// Outer engine keeps request logging & maintenance gate across live router swaps.
	outer := gin.New()
	outer.Use(middleware.Requests(logger))
	outer.Use(controller.RestoreMaintenanceMiddlewareDynamic(restore, func(cctx context.Context) string {
		return extractBasePath(baseURLFn(cctx))
	}))
	outer.NoRoute(func(c *gin.Context) {
		ptr := harness.activeRouter.Load()
		if ptr == nil || *ptr == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"detail": "Service unavailable"})
			return
		}
		(*ptr).ServeHTTP(c.Writer, c.Request)
	})

	s := &http.Server{Handler: outer, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 60 * time.Second}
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
