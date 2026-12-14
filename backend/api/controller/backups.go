package controller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/usecase/backup"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/identity"
	"github.com/gin-gonic/gin"
)

type BackupService interface {
	List(ctx context.Context, onlineRestoreAvailable bool, safety *backup.Entry) (backup.ListResponse, error)
	Create(ctx context.Context, retainOverride *int, scheduled bool) (string, error)
	ImportArchive(ctx context.Context, body io.Reader) (string, error)
	Delete(ctx context.Context, name string) error
	AcquireDownload(name string) (string, error)
	ReleaseDownload(name string)
}

type OnlineRestoreService interface {
	Enabled() bool
	IsMaintenanceOrClosing() bool
	BeginRequest()
	EndRequest()
	Preview(ctx context.Context, name string, actorID int64) (backup.RestorePlanResponse, error)
	CancelPlan(name string, actorID int64)
	Begin(ctx context.Context, name string, body backup.RestoreConfirmation, actorID int64) (backup.RestoreBeginResponse, error)
	Status(identifier, token string) (backup.RestoreStatusResponse, error)
	Review(ctx context.Context) error
	SafetyEntry() *backup.Entry
	AcquireSafety() (string, error)
	ReleaseDownload(name string)
}

// BackupProvider resolves the live service per request so online restore swaps take effect immediately.
type BackupProvider func() BackupService

// RestoreMaintenanceMiddleware blocks all traffic except GET /api/backups/restore-status/* during restore maintenance.
func RestoreMaintenanceMiddleware(restore OnlineRestoreService, basePath string) gin.HandlerFunc {
	root := strings.TrimRight(basePath, "/")
	return RestoreMaintenanceMiddlewareDynamic(restore, func(context.Context) string { return root })
}

// RestoreMaintenanceMiddlewareDynamic resolves the configured base path per request so sub-path deployments
// continue serving GET /api/backups/restore-status/* during maintenance without restarting.
func RestoreMaintenanceMiddlewareDynamic(restore OnlineRestoreService, basePathFn func(context.Context) string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if restore == nil {
			c.Next()
			return
		}
		p := c.Request.URL.Path
		if basePathFn != nil {
			root := strings.TrimRight(strings.TrimSpace(basePathFn(c.Request.Context())), "/")
			if root != "" && !strings.HasPrefix(root, "/") {
				root = "/" + root
			}
			if root != "" && strings.HasPrefix(p, root+"/") {
				p = p[len(root):]
			}
		}
		if c.Request.Method == http.MethodGet && strings.HasPrefix(p, "/api/backups/restore-status/") {
			c.Next()
			return
		}
		if restore.IsMaintenanceOrClosing() {
			c.Header("Retry-After", "3")
			c.Header("Cache-Control", "no-store")
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"detail": "restore_maintenance"})
			return
		}
		restore.BeginRequest()
		defer restore.EndRequest()
		c.Next()
	}
}

func archiveEntryFromPath(path string) (backup.Entry, error) {
	st, err := os.Stat(path)
	if err != nil {
		return backup.Entry{}, err
	}
	created, err := backup.ArchiveCreatedAt(path)
	if err != nil {
		return backup.Entry{}, err
	}
	return backup.Entry{
		Name:        filepath.Base(path),
		Size:        st.Size(),
		CreatedAt:   created,
		ArchiveInfo: backup.ReadArchiveInfo(path),
	}, nil
}

func writeBackupError(c *gin.Context, err error) bool {
	var me *backup.ManagementError
	if errors.As(err, &me) {
		body := gin.H{"detail": me.Code}
		if me.AppVersion != nil {
			body["app_version"] = me.AppVersion
		}
		c.JSON(me.Status, body)
		return true
	}
	var re *backup.RestoreError
	if errors.As(err, &re) {
		c.JSON(re.Status, gin.H{"detail": re.Code})
		return true
	}
	return false
}

func RegisterBackups(r gin.IRoutes, provider BackupProvider, restore OnlineRestoreService, access identity.Access) {
	getSvc := func(c *gin.Context) BackupService {
		if provider == nil {
			c.JSON(503, gin.H{"detail": "Backup service is unavailable"})
			return nil
		}
		svc := provider()
		if svc == nil {
			c.JSON(503, gin.H{"detail": "Backup service is unavailable"})
			return nil
		}
		return svc
	}
	getRestore := func(c *gin.Context) OnlineRestoreService {
		if restore == nil || !restore.Enabled() {
			c.JSON(503, gin.H{"detail": "online_restore_unavailable"})
			return nil
		}
		return restore
	}

	// Unauthenticated capability-token endpoint (must remain usable after sessions are wiped).
	r.GET("/api/backups/restore-status/:identifier", func(c *gin.Context) {
		ctrl := getRestore(c)
		if ctrl == nil {
			return
		}
		token := c.GetHeader("X-Restore-Token")
		if len(token) > 128 {
			c.JSON(422, gin.H{"detail": "Invalid restore token"})
			return
		}
		status, err := ctrl.Status(c.Param("identifier"), token)
		if err != nil {
			if !writeBackupError(c, err) {
				c.JSON(500, gin.H{"detail": "restore_failed"})
			}
			return
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(200, status)
	})

	r.GET("/api/backups", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, false); !ok {
			return
		}
		svc := getSvc(c)
		if svc == nil {
			return
		}
		var safety *backup.Entry
		available := restore != nil && restore.Enabled()
		if available {
			safety = restore.SafetyEntry()
		}
		res, err := svc.List(c.Request.Context(), available, safety)
		if err != nil {
			c.JSON(503, gin.H{"detail": "Backup service is unavailable"})
			return
		}
		c.JSON(200, res)
	})

	r.POST("/api/backups", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, false); !ok {
			return
		}
		var body struct {
			IncludeSecretsConfirmed bool `json:"include_secrets_confirmed"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(422, gin.H{"detail": "Invalid request body"})
			return
		}
		if !body.IncludeSecretsConfirmed {
			c.JSON(400, gin.H{"detail": "Confirm that the backup contains sensitive credentials"})
			return
		}
		svc := getSvc(c)
		if svc == nil {
			return
		}
		path, err := svc.Create(c.Request.Context(), nil, false)
		if err != nil {
			if writeBackupError(c, err) {
				return
			}
			// ValueError equivalents (already running, pending rotation, retention/key mismatch) return 409.
			var pe *os.PathError
			if !errors.As(err, &pe) {
				c.JSON(409, gin.H{"detail": err.Error()})
				return
			}
			c.JSON(503, gin.H{"detail": "Backup failed; check server logs"})
			return
		}
		entry, err := archiveEntryFromPath(path)
		if err != nil {
			c.JSON(503, gin.H{"detail": "Backup failed; check server logs"})
			return
		}
		c.JSON(201, entry)
	})

	r.POST("/api/backups/import", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, false); !ok {
			return
		}
		ct := strings.TrimSpace(strings.SplitN(c.GetHeader("Content-Type"), ";", 2)[0])
		if ct != "application/zip" && ct != "application/octet-stream" {
			c.JSON(415, gin.H{"detail": "backup_import_invalid"})
			return
		}
		if cl := c.GetHeader("Content-Length"); cl != "" {
			n, err := strconv.ParseInt(cl, 10, 64)
			if err != nil || n < 0 || n > backup.MaxArchiveBytes {
				c.JSON(413, gin.H{"detail": "backup_import_too_large"})
				return
			}
		}
		svc := getSvc(c)
		if svc == nil {
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 300*time.Second)
		defer cancel()
		path, err := svc.ImportArchive(ctx, c.Request.Body)
		if err != nil {
			if writeBackupError(c, err) {
				return
			}
			if errors.Is(err, context.DeadlineExceeded) {
				c.JSON(408, gin.H{"detail": "backup_import_timeout"})
				return
			}
			c.JSON(503, gin.H{"detail": "backup_import_storage_error"})
			return
		}
		entry, err := archiveEntryFromPath(path)
		if err != nil {
			c.JSON(503, gin.H{"detail": "backup_import_storage_error"})
			return
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(201, entry)
	})

	r.DELETE("/api/backups/:name", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, false); !ok {
			return
		}
		var body struct {
			ConfirmName string `json:"confirm_name"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(422, gin.H{"detail": "Invalid request body"})
			return
		}
		name := c.Param("name")
		if body.ConfirmName != name {
			c.JSON(400, gin.H{"detail": "backup_confirmation_mismatch"})
			return
		}
		svc := getSvc(c)
		if svc == nil {
			return
		}
		if err := svc.Delete(c.Request.Context(), name); err != nil {
			if writeBackupError(c, err) {
				return
			}
			c.JSON(503, gin.H{"detail": "backup_delete_failed"})
			return
		}
		c.JSON(200, gin.H{"deleted": name})
	})

	r.POST("/api/backups/restore-review", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, false); !ok {
			return
		}
		var body struct {
			Reviewed bool `json:"reviewed"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(422, gin.H{"detail": "Invalid request body"})
			return
		}
		if !body.Reviewed {
			c.JSON(400, gin.H{"detail": "restore_review_required"})
			return
		}
		// Offline restores also require review when online restore is disabled.
		if restore == nil {
			c.JSON(503, gin.H{"detail": "online_restore_unavailable"})
			return
		}
		if err := restore.Review(c.Request.Context()); err != nil {
			if !writeBackupError(c, err) {
				c.JSON(500, gin.H{"detail": "restore_failed"})
			}
			return
		}
		c.JSON(200, gin.H{"review_required": false})
	})

	r.GET("/api/backups/restore-safety/current/download", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, false); !ok {
			return
		}
		ctrl := getRestore(c)
		if ctrl == nil {
			return
		}
		path, err := ctrl.AcquireSafety()
		if err != nil {
			if !writeBackupError(c, err) {
				c.JSON(500, gin.H{"detail": "restore_failed"})
			}
			return
		}
		defer ctrl.ReleaseDownload("safety")
		serveZipDownload(c, path, "before-online-restore.zip")
	})

	r.POST("/api/backups/:name/restore-plan", func(c *gin.Context) {
		actor, ok := requireAdminForOIDC(c, access, false)
		if !ok {
			return
		}
		ctrl := getRestore(c)
		if ctrl == nil {
			return
		}
		plan, err := ctrl.Preview(c.Request.Context(), c.Param("name"), actor.ID)
		if err != nil {
			if !writeBackupError(c, err) {
				c.JSON(409, gin.H{"detail": "restore_failed"})
			}
			return
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(200, plan)
	})

	r.DELETE("/api/backups/:name/restore-plan", func(c *gin.Context) {
		actor, ok := requireAdminForOIDC(c, access, false)
		if !ok {
			return
		}
		ctrl := getRestore(c)
		if ctrl == nil {
			return
		}
		ctrl.CancelPlan(c.Param("name"), actor.ID)
		c.JSON(200, gin.H{"cancelled": true})
	})

	r.POST("/api/backups/:name/restore", func(c *gin.Context) {
		actor, ok := requireAdminForOIDC(c, access, false)
		if !ok {
			return
		}
		var body backup.RestoreConfirmation
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(422, gin.H{"detail": "Invalid request body"})
			return
		}
		name := c.Param("name")
		if body.ConfirmName != name || !body.DataLossConfirmed {
			c.JSON(400, gin.H{"detail": "restore_confirmation_required"})
			return
		}
		if len(body.PlanID) > 64 || len(body.Fingerprint) > 64 || len(body.ConfirmName) > 128 {
			c.JSON(422, gin.H{"detail": "Invalid restore confirmation"})
			return
		}
		ctrl := getRestore(c)
		if ctrl == nil {
			return
		}
		receipt, err := ctrl.Begin(c.Request.Context(), name, body, actor.ID)
		if err != nil {
			if !writeBackupError(c, err) {
				c.JSON(409, gin.H{"detail": "restore_failed"})
			}
			return
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(202, receipt)
	})

	r.GET("/api/backups/:name/download", func(c *gin.Context) {
		if _, ok := requireAdminForOIDC(c, access, false); !ok {
			return
		}
		svc := getSvc(c)
		if svc == nil {
			return
		}
		name := c.Param("name")
		path, err := svc.AcquireDownload(name)
		if err != nil {
			if !writeBackupError(c, err) {
				c.JSON(500, gin.H{"detail": "backup_download_failed"})
			}
			return
		}
		defer svc.ReleaseDownload(name)
		serveZipDownload(c, path, name)
	})
}

func serveZipDownload(c *gin.Context, path, filename string) {
	f, err := os.Open(path)
	if err != nil {
		c.JSON(404, gin.H{"detail": "backup_not_found"})
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		c.JSON(500, gin.H{"detail": "backup_download_failed"})
		return
	}
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	c.Header("Content-Type", "application/zip")
	c.Header("Content-Length", strconv.FormatInt(st.Size(), 10))
	c.Status(http.StatusOK)
	_, _ = io.Copy(c.Writer, f)
}
