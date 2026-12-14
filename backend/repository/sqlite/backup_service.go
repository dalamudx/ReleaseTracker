package sqlite

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/usecase/backup"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/observability"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/policy"
)

type InstanceBackup struct {
	queue     *Queue
	directory string
	now       func() time.Time
	counters  *observability.BackupCounters

	// opMu serializes backup creation, deletion, verification, import, and download acquisition.
	opMu sync.Mutex
	// running reports lock contention without blocking callers that expect immediate busy errors.
	stateMu     sync.Mutex
	downloads   map[string]int
	restorePins map[string]struct{}
	lastSuccess float64
	failures    int64
}

type InstanceBackupOptions struct {
	Directory string
	Now       func() time.Time
	Counters  *observability.BackupCounters
}

func NewInstanceBackup(q *Queue, opts InstanceBackupOptions) *InstanceBackup {
	dir := opts.Directory
	if dir == "" && q != nil && q.dbPath != "" {
		dir = filepath.Join(filepath.Dir(q.dbPath), "backups")
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	b := &InstanceBackup{
		queue:       q,
		directory:   dir,
		now:         nowFn,
		counters:    opts.Counters,
		downloads:   map[string]int{},
		restorePins: map[string]struct{}{},
	}
	if latest, ok := b.LatestArchiveTime(); ok {
		b.lastSuccess = latest
		if b.counters != nil {
			b.counters.RecordSuccess(latest)
		}
	}
	return b
}

func (b *InstanceBackup) Directory() string { return b.directory }

func (b *InstanceBackup) IsRunning() bool {
	if b.opMu.TryLock() {
		b.opMu.Unlock()
		return false
	}
	return true
}

func (b *InstanceBackup) HasActiveDownloads() bool {
	b.stateMu.Lock()
	defer b.stateMu.Unlock()
	return len(b.downloads) > 0
}

func (b *InstanceBackup) IsBusyOrDownloading() bool {
	return b.IsRunning() || b.HasActiveDownloads()
}

func (b *InstanceBackup) PinRestore(name string) {
	b.stateMu.Lock()
	b.restorePins[name] = struct{}{}
	b.stateMu.Unlock()
}

func (b *InstanceBackup) UnpinRestore(name string) {
	b.stateMu.Lock()
	delete(b.restorePins, name)
	b.stateMu.Unlock()
}

func (b *InstanceBackup) isInUse(name string) bool {
	b.stateMu.Lock()
	defer b.stateMu.Unlock()
	if b.downloads[name] > 0 {
		return true
	}
	_, pinned := b.restorePins[name]
	return pinned
}

// Archives returns valid regular backup archives ordered newest-first.
func (b *InstanceBackup) Archives() []string {
	entries, err := os.ReadDir(b.directory)
	if err != nil {
		return nil
	}
	type item struct {
		path    string
		name    string
		created float64
	}
	var items []item
	for _, e := range entries {
		name := e.Name()
		if !backup.IsValidArchiveName(name) {
			continue
		}
		p := filepath.Join(b.directory, name)
		if !backup.IsRegularFile(p) {
			continue
		}
		ts, err := backup.ArchiveCreatedAt(p)
		if err != nil {
			continue
		}
		items = append(items, item{path: p, name: name, created: ts})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].created != items[j].created {
			return items[i].created > items[j].created
		}
		return items[i].name > items[j].name
	})
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.path
	}
	return out
}

func (b *InstanceBackup) LatestArchiveTime() (float64, bool) {
	archives := b.Archives()
	if len(archives) == 0 {
		return 0, false
	}
	best := math.Inf(-1)
	found := false
	for _, p := range archives {
		ts, err := backup.ArchiveCreatedAt(p)
		if err == nil && (!found || ts > best) {
			best = ts
			found = true
		}
	}
	if !found {
		return 0, false
	}
	return best, true
}

func (b *InstanceBackup) ArchivePath(name string) (string, error) {
	if !backup.IsValidArchiveName(name) {
		return "", backup.NewManagementError("backup_not_found", 404)
	}
	p := filepath.Join(b.directory, name)
	if !backup.IsRegularFile(p) {
		return "", backup.NewManagementError("backup_not_found", 404)
	}
	return p, nil
}

func (b *InstanceBackup) BackupOptions(ctx context.Context) (int, int, error) {
	hoursRaw := b.getSetting(ctx, policy.BackupIntervalKey)
	if hoursRaw == "" {
		hoursRaw = "0"
	}
	retainRaw := b.getSetting(ctx, policy.BackupRetentionKey)
	if retainRaw == "" {
		retainRaw = "7"
	}
	normH, err := policy.NormalizeSettingValue(policy.BackupIntervalKey, hoursRaw)
	if err != nil {
		return 0, 0, err
	}
	normR, err := policy.NormalizeSettingValue(policy.BackupRetentionKey, retainRaw)
	if err != nil {
		return 0, 0, err
	}
	hours, _ := strconv.Atoi(normH)
	retain, _ := strconv.Atoi(normR)
	return hours, retain, nil
}

func (b *InstanceBackup) getSetting(ctx context.Context, key string) string {
	if b.queue == nil || b.queue.db == nil {
		return ""
	}
	var v sql.NullString
	if err := b.queue.db.QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", key).Scan(&v); err != nil || !v.Valid {
		return ""
	}
	return v.String
}

func (b *InstanceBackup) RestoreReviewRequired(ctx context.Context) (bool, error) {
	if b.queue == nil || b.queue.db == nil {
		return false, errors.New("restore review storage unavailable")
	}
	var pending bool
	err := b.queue.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM settings WHERE key=?)", backup.ReviewSettingKey).Scan(&pending)
	return pending, err
}

func (b *InstanceBackup) setSetting(ctx context.Context, key, val string) error {
	if b.queue == nil || b.queue.db == nil {
		return nil
	}
	return b.queue.transaction(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			"INSERT INTO settings(key,value,updated_at) VALUES(?,?,datetime('now')) ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=datetime('now')",
			key, val,
		)
		return err
	})
}

func (b *InstanceBackup) Status(ctx context.Context) map[string]any {
	raw := b.getSetting(ctx, backup.StatusSettingKey)
	if raw == "" {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
		return map[string]any{}
	}
	return out
}

func (b *InstanceBackup) recordStatus(ctx context.Context, changes map[string]any) error {
	cur := b.Status(ctx)
	for k, v := range changes {
		cur[k] = v
	}
	raw, err := json.Marshal(cur)
	if err != nil {
		return err
	}
	return b.setSetting(ctx, backup.StatusSettingKey, string(raw))
}

func (b *InstanceBackup) recordFailure(ctx context.Context, code string, scheduled bool, phase string) {
	if phase == "" {
		phase = "creation"
	}
	status := b.Status(ctx)
	prevFailures := intFromAny(status["consecutive_failures"])
	failures := prevFailures + 1
	lastPhase := phase
	if pf, _ := status["last_failure_phase"].(string); pf == "creation" && prevFailures > 0 {
		lastPhase = "creation"
	}
	_ = b.recordStatus(ctx, map[string]any{
		"last_failure_at":      epoch(b.now()),
		"last_error_code":      code,
		"consecutive_failures": failures,
		"last_failure_phase":   lastPhase,
	})
	if !scheduled {
		return
	}
	lastSuccess := status["last_success_at"]
	if lastSuccess == nil {
		lastSuccess = 0
	}
	var verifiedPart any = 0
	if phase == "verification" && status["last_verified_at"] != nil {
		verifiedPart = status["last_verified_at"]
	}
	dedupeKey := fmt.Sprintf("system|backup_failed:%v:%s:%v", lastSuccess, phase, verifiedPart)
	payload := map[string]any{
		"_system":              true,
		"tracker_name":         "ReleaseTracker",
		"entity":               "instance_backup",
		"error":                fmt.Sprintf("Scheduled backup failed (%s)", code),
		"reason":               code,
		"consecutive_failures": failures,
	}
	_ = b.enqueueSystemAlert(ctx, dedupeKey, payload)
}

func (b *InstanceBackup) enqueueSystemAlert(ctx context.Context, dedupeKey string, payload map[string]any) error {
	if b.queue == nil || b.queue.db == nil {
		return nil
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	at := epoch(b.now())
	return b.queue.transaction(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT OR IGNORE INTO release_notification_outbox
			(notifier_id,event,dedupe_key,release,available_at,created_at)
			SELECT id,'error',?,?,?,?
			FROM notifiers n
			WHERE enabled
			  AND type IN ('webhook','wecom','feishu','dingtalk','discord','slack','telegram')
			  AND EXISTS(SELECT 1 FROM json_each(n.events) WHERE value='error')
		`, dedupeKey, string(raw), at, at)
		return err
	})
}

func intFromAny(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	case int64:
		return int(x)
	default:
		return 0
	}
}

func floatPtrFromAny(v any) *float64 {
	if f, ok := v.(float64); ok {
		return &f
	}
	return nil
}

func stringPtrFromAny(v any) *string {
	if s, ok := v.(string); ok {
		return &s
	}
	return nil
}

func (b *InstanceBackup) List(ctx context.Context, onlineRestoreAvailable bool, safety *backup.Entry) (backup.ListResponse, error) {
	hours, retain, err := b.BackupOptions(ctx)
	if err != nil {
		return backup.ListResponse{}, err
	}
	pending, err := b.RestoreReviewRequired(ctx)
	if err != nil {
		return backup.ListResponse{}, err
	}
	status := b.Status(ctx)
	archives := b.Archives()
	items := make([]backup.ListEntry, 0, len(archives))
	var totalSize int64
	for _, p := range archives {
		st, err := os.Stat(p)
		if err != nil {
			continue
		}
		ts, err := backup.ArchiveCreatedAt(p)
		if err != nil {
			continue
		}
		name := filepath.Base(p)
		items = append(items, backup.ListEntry{
			Name:        name,
			Size:        st.Size(),
			CreatedAt:   ts,
			InUse:       b.isInUse(name),
			ArchiveInfo: backup.ReadArchiveInfo(p),
		})
		totalSize += st.Size()
	}
	var latestPtr *float64
	if latest, ok := b.LatestArchiveTime(); ok {
		latestPtr = &latest
	}
	overdue := hours > 0 && (latestPtr == nil || epoch(b.now())-*latestPtr > float64(hours*7200))
	return backup.ListResponse{
		Directory:              b.directory,
		IntervalHours:          hours,
		Retention:              retain,
		TotalSize:              totalSize,
		MinimumLocalArchives:   backup.MinimumLocalCopies,
		Running:                b.IsRunning(),
		RestoreReviewRequired:  pending,
		LastSuccessAt:          latestPtr,
		LastFailureAt:          floatPtrFromAny(status["last_failure_at"]),
		LastErrorCode:          stringPtrFromAny(status["last_error_code"]),
		ConsecutiveFailures:    intFromAny(status["consecutive_failures"]),
		Overdue:                overdue,
		Items:                  items,
		OnlineRestoreAvailable: onlineRestoreAvailable,
		SafetyBackup:           safety,
	}, nil
}

// Create builds and verifies a paired archive under Queue.rotMu so key rotation and backup never interleave.
func (b *InstanceBackup) Create(ctx context.Context, retainOverride *int, scheduled bool) (string, error) {
	if !b.opMu.TryLock() {
		return "", errors.New("A backup is already running")
	}
	defer b.opMu.Unlock()

	archivePath, err := b.createLocked(ctx, retainOverride)
	if err != nil {
		b.stateMu.Lock()
		b.failures++
		b.stateMu.Unlock()
		if b.counters != nil {
			b.counters.RecordFailure()
		}
		b.recordFailure(ctx, backup.FailureCode(err), scheduled, "creation")
		return "", err
	}

	nowTS := epoch(b.now())
	b.stateMu.Lock()
	b.lastSuccess = nowTS
	b.stateMu.Unlock()
	if b.counters != nil {
		b.counters.RecordSuccess(nowTS)
	}
	_ = b.recordStatus(ctx, map[string]any{
		"last_success_at":      nowTS,
		"last_verified_at":     nowTS,
		"consecutive_failures": 0,
		"last_error_code":      nil,
		"last_failure_phase":   nil,
	})

	retain := 7
	if retainOverride != nil {
		retain = *retainOverride
	} else if _, r, err := b.BackupOptions(ctx); err == nil {
		retain = r
	}
	archives := b.Archives()
	if retain < len(archives) {
		for _, old := range archives[retain:] {
			if !b.isInUse(filepath.Base(old)) {
				_ = os.Remove(old)
			}
		}
		_ = backup.SyncDir(b.directory)
	}
	return archivePath, nil
}

func (b *InstanceBackup) createLocked(ctx context.Context, retainOverride *int) (string, error) {
	var retain int
	if retainOverride != nil {
		retain = *retainOverride
	} else {
		var err error
		_, retain, err = b.BackupOptions(ctx)
		if err != nil {
			return "", err
		}
	}
	if retain < 1 || retain > 100 {
		return "", errors.New("Backup retention must be between 1 and 100")
	}
	if b.queue == nil || b.queue.dbPath == "" || b.queue.secretsPath == "" {
		return "", errors.New("Backup service storage paths unavailable")
	}

	// Share rotMu with RotateEncryptionKey / RotateJWTSecret / MigrateLegacySnapshots.
	b.queue.rotMu.Lock()
	defer b.queue.rotMu.Unlock()

	keyBytes, err := os.ReadFile(b.queue.secretsPath)
	if err != nil {
		return "", err
	}
	mat, err := validateKeysBytes(keyBytes)
	if err != nil {
		return "", err
	}
	b.queue.keyMu.RLock()
	activeEnc := b.queue.encKeyStr
	activeJWT := b.queue.jwtSecret
	b.queue.keyMu.RUnlock()
	if mat.encryptionKeyStr != activeEnc || mat.jwtSecret != activeJWT {
		return "", errors.New("Key file differs from active encryption key")
	}
	return createVerifiedArchive(ctx, b.queue.dbPath, keyBytes, b.directory, b.now)
}

// VerifyLatest re-reads and validates the newest archive without deleting or modifying it.
func (b *InstanceBackup) VerifyLatest(ctx context.Context) (bool, error) {
	if !b.opMu.TryLock() {
		return false, nil
	}
	defer b.opMu.Unlock()

	archives := b.Archives()
	if len(archives) == 0 {
		status := b.Status(ctx)
		if status["last_success_at"] != nil {
			b.recordFailure(ctx, "backup_missing", true, "verification")
		}
		return false, nil
	}
	if err := VerifyArchive(ctx, archives[0]); err != nil {
		b.stateMu.Lock()
		b.failures++
		b.stateMu.Unlock()
		if b.counters != nil {
			b.counters.RecordFailure()
		}
		b.recordFailure(ctx, backup.FailureCode(err), true, "verification")
		return false, err
	}
	status := b.Status(ctx)
	changes := map[string]any{"last_verified_at": epoch(b.now())}
	if pf, _ := status["last_failure_phase"].(string); pf == "verification" {
		changes["consecutive_failures"] = 0
		changes["last_error_code"] = nil
		changes["last_failure_phase"] = nil
	}
	_ = b.recordStatus(ctx, changes)
	return true, nil
}

func (b *InstanceBackup) AcquireDownload(name string) (string, error) {
	if !b.opMu.TryLock() {
		return "", backup.NewManagementError("backup_busy", 409)
	}
	defer b.opMu.Unlock()

	path, err := b.ArchivePath(name)
	if err != nil {
		return "", err
	}
	b.stateMu.Lock()
	b.downloads[name]++
	b.stateMu.Unlock()
	return path, nil
}

func (b *InstanceBackup) ReleaseDownload(name string) {
	b.stateMu.Lock()
	if count := b.downloads[name]; count <= 1 {
		delete(b.downloads, name)
	} else {
		b.downloads[name] = count - 1
	}
	b.stateMu.Unlock()
}

func (b *InstanceBackup) Delete(ctx context.Context, name string) error {
	if !b.opMu.TryLock() {
		return backup.NewManagementError("backup_busy", 409)
	}
	defer b.opMu.Unlock()

	path, err := b.ArchivePath(name)
	if err != nil {
		return err
	}
	if b.isInUse(name) {
		return backup.NewManagementError("backup_in_use", 409)
	}
	if len(b.Archives()) <= 1 {
		return backup.NewManagementError("last_local_backup", 409)
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	if err := backup.SyncDir(b.directory); err != nil {
		return err
	}
	latest, _ := b.LatestArchiveTime()
	b.stateMu.Lock()
	b.lastSuccess = latest
	b.stateMu.Unlock()
	_ = b.recordStatus(ctx, map[string]any{
		"last_success_at":  latest,
		"last_verified_at": 0,
	})
	return nil
}

// ImportArchive streams an uploaded ZIP into a private staging file, validates it, and preserves its original created_at.
func (b *InstanceBackup) ImportArchive(ctx context.Context, body io.Reader) (string, error) {
	if !b.opMu.TryLock() {
		return "", backup.NewManagementError("backup_busy", 409)
	}
	defer b.opMu.Unlock()

	if err := os.MkdirAll(b.directory, 0o700); err != nil {
		return "", err
	}
	_ = os.Chmod(b.directory, 0o700)

	tmp, err := os.CreateTemp(b.directory, ".import-*")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	_ = tmp.Chmod(0o600)

	n, copyErr := io.Copy(tmp, io.LimitReader(body, backup.MaxArchiveBytes+1))
	syncErr := tmp.Sync()
	closeErr := tmp.Close()
	if copyErr != nil {
		if errors.Is(copyErr, context.DeadlineExceeded) {
			return "", backup.NewManagementError("backup_import_timeout", 408)
		}
		return "", copyErr
	}
	if syncErr != nil || closeErr != nil {
		return "", errors.Join(syncErr, closeErr)
	}
	if n > backup.MaxArchiveBytes {
		return "", backup.NewManagementError("backup_import_too_large", 413)
	}

	stagingDir, err := os.MkdirTemp(b.directory, ".import-verify-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stagingDir)
	_ = os.Chmod(stagingDir, 0o700)

	manifest, err := ValidateArchive(ctx, tmpPath, stagingDir)
	if err != nil || manifest.CreatedAt <= 0 || math.IsNaN(manifest.CreatedAt) || math.IsInf(manifest.CreatedAt, 0) {
		invalid := backup.NewManagementError(archiveErrorCode(err, "backup_import_invalid"), 400)
		invalid.AppVersion = backup.ReadArchiveInfo(tmpPath).AppVersion
		return "", invalid
	}

	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	stampNs := int64(manifest.CreatedAt * 1e9)
	name := fmt.Sprintf("releasetracker-%d-%s.zip", stampNs, hex.EncodeToString(rnd[:]))
	result := filepath.Join(b.directory, name)
	if err := os.Rename(tmpPath, result); err != nil {
		return "", err
	}
	cleanup = false
	if err := backup.SyncDir(b.directory); err != nil {
		return "", err
	}
	return result, nil
}
