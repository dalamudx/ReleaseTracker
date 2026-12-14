package sqlite

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/usecase/backup"
)

// RestoreFiles owns the on-disk lock files, journal receipt, safety copy, and atomic paired switch.
type RestoreFiles struct {
	DB          string
	Keys        string
	Root        string
	ReceiptFile string
	Previous    string
	Safety      string

	mu            sync.Mutex
	ownerFD       int
	directoryFD   int
	locksAcquired bool
}

func NewRestoreFiles(dbPath string) *RestoreFiles {
	absDB, err := filepath.Abs(dbPath)
	if err != nil {
		absDB = dbPath
	}
	parent := filepath.Dir(absDB)
	root := filepath.Join(parent, ".online-restore-"+filepath.Base(absDB))
	return &RestoreFiles{
		DB:          absDB,
		Keys:        filepath.Join(parent, "system-secrets.json"),
		Root:        root,
		ReceiptFile: filepath.Join(root, "receipt.json"),
		Previous:    filepath.Join(root, "previous"),
		Safety:      filepath.Join(root, "safety.zip"),
		ownerFD:     -1,
		directoryFD: -1,
	}
}

func (f *RestoreFiles) Acquire() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.locksAcquired {
		return nil
	}
	parent := filepath.Dir(f.DB)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	if backup.IsSymlink(f.DB) || backup.IsSymlink(f.Keys) || backup.IsSymlink(f.Root) {
		return errors.New("Online restoration requires regular data paths")
	}
	if err := os.MkdirAll(f.Root, 0o700); err != nil {
		return err
	}
	_ = os.Chmod(f.Root, 0o700)

	sharedPath := filepath.Join(parent, ".releasetracker-data.lock")
	sharedFD, err := syscall.Open(sharedPath, syscall.O_RDWR|syscall.O_CREAT|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	if err := syscall.Flock(sharedFD, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = syscall.Close(sharedFD)
		return err
	}
	ownerPath := filepath.Join(f.Root, "owner.lock")
	ownerFD, err := syscall.Open(ownerPath, syscall.O_RDWR|syscall.O_CREAT|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		_ = syscall.Close(sharedFD)
		return err
	}
	if err := syscall.Flock(ownerFD, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = syscall.Close(ownerFD)
		_ = syscall.Close(sharedFD)
		return err
	}
	f.directoryFD = sharedFD
	f.ownerFD = ownerFD
	f.locksAcquired = true
	return nil
}

func (f *RestoreFiles) Release() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ownerFD >= 0 {
		_ = syscall.Close(f.ownerFD)
		f.ownerFD = -1
	}
	if f.directoryFD >= 0 {
		_ = syscall.Close(f.directoryFD)
		f.directoryFD = -1
	}
	f.locksAcquired = false
}

func (f *RestoreFiles) LoadReceipt() (*backup.RestoreReceipt, error) {
	if _, err := os.Lstat(f.ReceiptFile); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if !backup.IsRegularFile(f.ReceiptFile) {
		return nil, errors.New("Unsafe restore journal")
	}
	raw, err := os.ReadFile(f.ReceiptFile)
	if err != nil {
		return nil, err
	}
	var rec backup.RestoreReceipt
	if err := json.Unmarshal(raw, &rec); err != nil {
		return nil, err
	}
	return &rec, nil
}

func (f *RestoreFiles) Persist(rec *backup.RestoreReceipt) error {
	return backup.WriteJSONAtomic(f.ReceiptFile, rec)
}

func (f *RestoreFiles) SaveOriginal(ctx context.Context) error {
	// SQLite must have no remaining clients. Fail on a busy checkpoint.
	rwURI := (&url.URL{Scheme: "file", Path: f.DB, RawQuery: "mode=rw&_pragma=busy_timeout(1000)"}).String()
	db, err := sql.Open("sqlite", rwURI)
	if err != nil {
		return err
	}
	var busy, logFrames, checkpointed int
	err = db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logFrames, &checkpointed)
	closeErr := db.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if busy != 0 {
		return errors.New("Database is still in use")
	}

	if err := os.MkdirAll(f.Previous, 0o700); err != nil {
		return err
	}
	_ = os.Chmod(f.Previous, 0o700)
	if err := backup.AtomicCopy(f.DB, filepath.Join(f.Previous, "releases.db")); err != nil {
		return err
	}
	if err := backup.AtomicCopy(f.Keys, filepath.Join(f.Previous, "system-secrets.json")); err != nil {
		return err
	}
	dbHash, err := backup.SHA256File(filepath.Join(f.Previous, "releases.db"))
	if err != nil {
		return err
	}
	keyHash, err := backup.SHA256File(filepath.Join(f.Previous, "system-secrets.json"))
	if err != nil {
		return err
	}
	return backup.WriteJSONAtomic(filepath.Join(f.Previous, "checksums.json"), map[string]string{
		"releases.db":         dbHash,
		"system-secrets.json": keyHash,
	})
}

func (f *RestoreFiles) Install(dir string) error {
	if err := backup.AtomicCopy(filepath.Join(dir, "releases.db"), f.DB); err != nil {
		return err
	}
	if err := backup.AtomicCopy(filepath.Join(dir, "system-secrets.json"), f.Keys); err != nil {
		return err
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		_ = os.Remove(f.DB + suffix)
	}
	return backup.SyncDir(filepath.Dir(f.DB))
}

func (f *RestoreFiles) Rollback() error {
	raw, err := os.ReadFile(filepath.Join(f.Previous, "checksums.json"))
	if err != nil {
		return err
	}
	var hashes map[string]string
	if err := json.Unmarshal(raw, &hashes); err != nil {
		return err
	}
	for _, name := range []string{"releases.db", "system-secrets.json"} {
		got, err := backup.SHA256File(filepath.Join(f.Previous, name))
		if err != nil || got != hashes[name] {
			return errors.New("Original recovery pair is damaged")
		}
	}
	return f.Install(f.Previous)
}

func (f *RestoreFiles) Recover() (*backup.RestoreReceipt, error) {
	rec, err := f.LoadReceipt()
	if err != nil {
		return nil, err
	}
	if rec != nil && rec.State != "succeeded" && rec.State != "failed" {
		if rec.OriginalSaved && (rec.Phase == "switching" || rec.Phase == "reloading" || rec.Phase == "rolling_back" || rec.Phase == "failed_closed") {
			if err := f.Rollback(); err != nil {
				return nil, err
			}
			rec.RolledBack = true
		}
		errCode := "restore_interrupted"
		rec.State = "failed"
		rec.Phase = "finished"
		rec.ErrorCode = &errCode
		if err := f.Persist(rec); err != nil {
			return nil, err
		}
	}
	// Prepared plans are never approved across a process restart.
	plans := filepath.Join(f.Root, "plans")
	_ = os.RemoveAll(plans)
	if err := os.MkdirAll(plans, 0o700); err != nil {
		return nil, err
	}
	return rec, nil
}

// RecoverInterruptedRestore repairs an interrupted paired switch before starting services or CLI tools.
func RecoverInterruptedRestore(dbPath string) (bool, error) {
	files := NewRestoreFiles(dbPath)
	if _, err := os.Lstat(files.Root); errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err := files.Acquire(); err != nil {
		return false, err
	}
	defer files.Release()
	_, err := files.Recover()
	return err == nil, err
}

func prepareOnlineRestoreArchive(ctx context.Context, archivePath, planDir string, now time.Time) (string, backup.Manifest, error) {
	copyPath := filepath.Join(planDir, "archive.zip")
	if err := backup.AtomicCopy(archivePath, copyPath); err != nil {
		return "", backup.Manifest{}, err
	}
	fingerprint, err := backup.SHA256File(copyPath)
	if err != nil {
		return "", backup.Manifest{}, err
	}
	restoredDir := filepath.Join(planDir, "restored")
	manifest, err := RestoreToNewDirectory(ctx, copyPath, restoredDir, now)
	if err != nil {
		return "", backup.Manifest{}, err
	}
	// Old fetch requests also belong to the discarded timeline.
	rwURI := (&url.URL{Scheme: "file", Path: filepath.Join(restoredDir, "releases.db"), RawQuery: "mode=rw&_pragma=busy_timeout(5000)"}).String()
	db, err := sql.Open("sqlite", rwURI)
	if err != nil {
		return "", backup.Manifest{}, err
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx,
		"UPDATE tasks SET state='cancelled',owner=NULL,lease_until=NULL,error_code='restore_review_required' WHERE kind='fetch' AND state IN ('queued','retry_wait','running','needs_attention')",
	); err != nil {
		return "", backup.Manifest{}, err
	}
	if _, err := db.ExecContext(ctx,
		"UPDATE task_attempts SET state='interrupted',finished_at=strftime('%s','now'),error_code='restore_review_required' WHERE finished_at IS NULL",
	); err != nil {
		return "", backup.Manifest{}, err
	}
	return fingerprint, manifest, nil
}

// RuntimeHooks bridges OnlineRestore with the host server's storage, backup service, and schedulers.
type RuntimeHooks interface {
	CurrentQueue() *Queue
	CurrentBackup() *InstanceBackup
	PauseScheduler()
	ResumeScheduler()
	DrainBackground(ctx context.Context) error
	HasActiveWork(allowFetch bool) bool
	StopRuntime(ctx context.Context) error
	StartRuntime(ctx context.Context) error
}

type restorePlan struct {
	id        string
	name      string
	actorID   int64
	fp        string
	dir       string
	backupSvc *InstanceBackup
	expiresAt float64
}

type OnlineRestore struct {
	files RestoreFiles
	hooks RuntimeHooks
	now   func() time.Time

	mu          sync.Mutex
	enabled     bool
	maintenance bool
	closing     bool
	requests    int
	drainedCh   chan struct{}
	plan        *restorePlan
	planTimer   *time.Timer
	receipt     *backup.RestoreReceipt
	running     bool
	runDone     chan struct{}
	downloads   map[string]int
}

func NewOnlineRestore(dbPath string, hooks RuntimeHooks, nowFn func() time.Time) *OnlineRestore {
	if nowFn == nil {
		nowFn = time.Now
	}
	drained := make(chan struct{})
	close(drained)
	return &OnlineRestore{
		files:     *NewRestoreFiles(dbPath),
		hooks:     hooks,
		now:       nowFn,
		drainedCh: drained,
		downloads: map[string]int{},
	}
}

func (o *OnlineRestore) Open(ctx context.Context) error {
	if err := o.files.Acquire(); err != nil {
		return err
	}
	rec, err := o.files.Recover()
	if err != nil {
		o.files.Release()
		return err
	}
	// Recover the original database and key pair before reading its startup policy.
	if err := EnsureFreshSystemSecrets(ctx, filepath.Dir(o.files.DB)); err != nil {
		o.files.Release()
		return err
	}
	if err := o.hooks.StartRuntime(ctx); err != nil {
		o.files.Release()
		return err
	}
	var enabled bool
	if err := o.hooks.CurrentQueue().db.QueryRowContext(ctx,
		`SELECT COALESCE((SELECT value FROM settings WHERE key='system.online_restore'), 'true')='true'`,
	).Scan(&enabled); err != nil {
		_ = o.hooks.StopRuntime(context.Background())
		o.files.Release()
		return err
	}
	o.mu.Lock()
	o.receipt = rec
	o.enabled = enabled
	o.mu.Unlock()
	if !enabled {
		o.files.Release()
	}
	return nil
}

func (o *OnlineRestore) Enabled() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.enabled
}

func (o *OnlineRestore) Close(ctx context.Context) error {
	o.mu.Lock()
	o.closing = true
	drained := o.drainedCh
	runDone := o.runDone
	o.mu.Unlock()

	select {
	case <-drained:
	case <-ctx.Done():
	}
	if runDone != nil {
		<-runDone
	}
	o.mu.Lock()
	o.dropPlanLocked()
	o.mu.Unlock()

	err := o.hooks.StopRuntime(ctx)
	o.files.Release()
	return err
}

func (o *OnlineRestore) IsMaintenanceOrClosing() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.maintenance || o.closing
}

func (o *OnlineRestore) BeginRequest() {
	o.mu.Lock()
	o.requests++
	if o.requests == 1 {
		o.drainedCh = make(chan struct{})
	}
	o.mu.Unlock()
}

func (o *OnlineRestore) EndRequest() {
	o.mu.Lock()
	o.requests--
	if o.requests <= 0 {
		o.requests = 0
		select {
		case <-o.drainedCh:
		default:
			close(o.drainedCh)
		}
	}
	o.mu.Unlock()
}

func (o *OnlineRestore) waitDrained(ctx context.Context) error {
	o.mu.Lock()
	ch := o.drainedCh
	o.mu.Unlock()
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (o *OnlineRestore) dropPlanLocked() {
	if o.planTimer != nil {
		o.planTimer.Stop()
		o.planTimer = nil
	}
	if o.plan != nil {
		p := o.plan
		o.plan = nil
		if p.backupSvc != nil {
			p.backupSvc.UnpinRestore(p.name)
		}
		_ = os.RemoveAll(p.dir)
	}
}

func (o *OnlineRestore) ensureAvailableLocked() error {
	if !o.enabled {
		return backup.NewRestoreError("online_restore_unavailable", 503)
	}
	return o.ensureIdleLocked()
}

func (o *OnlineRestore) ensureIdleLocked() error {
	if o.closing || o.maintenance || o.running {
		return backup.NewRestoreError("restore_busy", 409)
	}
	return nil
}

func (o *OnlineRestore) Preview(ctx context.Context, name string, actorID int64) (backup.RestorePlanResponse, error) {
	o.mu.Lock()
	if err := o.ensureAvailableLocked(); err != nil {
		o.mu.Unlock()
		return backup.RestorePlanResponse{}, err
	}
	o.dropPlanLocked()
	svc := o.hooks.CurrentBackup()
	o.mu.Unlock()

	if svc == nil {
		return backup.RestorePlanResponse{}, backup.NewRestoreError("online_restore_unavailable", 503)
	}
	if !svc.opMu.TryLock() {
		return backup.RestorePlanResponse{}, backup.NewRestoreError("restore_busy", 409)
	}
	archivePath, pathErr := svc.ArchivePath(name)
	if pathErr != nil {
		svc.opMu.Unlock()
		return backup.RestorePlanResponse{}, pathErr
	}
	plansDir := filepath.Join(o.files.Root, "plans")
	if err := os.MkdirAll(plansDir, 0o700); err != nil {
		svc.opMu.Unlock()
		return backup.RestorePlanResponse{}, backup.NewRestoreError("restore_validation_failed", 422)
	}
	planDir, err := os.MkdirTemp(plansDir, "plan-*")
	if err != nil {
		svc.opMu.Unlock()
		return backup.RestorePlanResponse{}, backup.NewRestoreError("restore_validation_failed", 422)
	}
	_ = os.Chmod(planDir, 0o700)
	svc.PinRestore(name)
	fp, manifest, prepErr := prepareOnlineRestoreArchive(ctx, archivePath, planDir, o.now())
	svc.opMu.Unlock()
	if prepErr != nil {
		svc.UnpinRestore(name)
		_ = os.RemoveAll(planDir)
		return backup.RestorePlanResponse{}, backup.NewRestoreError(archiveErrorCode(prepErr, "restore_validation_failed"), 422)
	}

	var idBytes [16]byte
	_, _ = rand.Read(idBytes[:])
	planID := hex.EncodeToString(idBytes[:])
	exp := epoch(o.now()) + 600

	plan := &restorePlan{
		id:        planID,
		name:      name,
		actorID:   actorID,
		fp:        fp,
		dir:       planDir,
		backupSvc: svc,
		expiresAt: exp,
	}

	o.mu.Lock()
	if err := o.ensureAvailableLocked(); err != nil {
		o.mu.Unlock()
		svc.UnpinRestore(name)
		_ = os.RemoveAll(planDir)
		return backup.RestorePlanResponse{}, err
	}
	o.dropPlanLocked()
	o.plan = plan
	o.planTimer = time.AfterFunc(600*time.Second, func() {
		o.mu.Lock()
		if o.plan == plan {
			o.dropPlanLocked()
		}
		o.mu.Unlock()
	})
	o.mu.Unlock()

	created := manifest.CreatedAt
	return backup.RestorePlanResponse{
		ID:                planID,
		Name:              name,
		Fingerprint:       fp,
		ExpiresAt:         exp,
		CreatedAt:         &created,
		ArchiveInfo:       manifest.Info(),
		MutationPerformed: false,
	}, nil
}

func (o *OnlineRestore) CancelPlan(name string, actorID int64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.plan != nil && o.plan.name == name && o.plan.actorID == actorID {
		o.dropPlanLocked()
	}
}

func (o *OnlineRestore) assertIdle(ctx context.Context, allowFetch bool) error {
	svc := o.hooks.CurrentBackup()
	o.mu.Lock()
	safetyDownloads := len(o.downloads) > 0
	o.mu.Unlock()
	if (svc != nil && svc.IsBusyOrDownloading()) || safetyDownloads || o.hooks.HasActiveWork(allowFetch) {
		return backup.NewRestoreError("restore_active_work", 409)
	}
	q := o.hooks.CurrentQueue()
	if q != nil && q.db != nil {
		var one int
		err := q.db.QueryRowContext(ctx,
			"SELECT 1 FROM tasks WHERE kind IN ('deploy','recover') AND state IN ('running','needs_attention') LIMIT 1",
		).Scan(&one)
		if err == nil {
			return backup.NewRestoreError("restore_unresolved_deployment", 409)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return backup.NewRestoreError("restore_failed", 500)
		}
	}
	return nil
}

func (o *OnlineRestore) Begin(ctx context.Context, name string, body backup.RestoreConfirmation, actorID int64) (backup.RestoreBeginResponse, error) {
	o.mu.Lock()
	if err := o.ensureAvailableLocked(); err != nil {
		o.mu.Unlock()
		return backup.RestoreBeginResponse{}, err
	}
	plan := o.plan
	nowTS := epoch(o.now())
	if plan == nil || plan.id != body.PlanID || plan.name != name || plan.actorID != actorID || plan.fp != body.Fingerprint || plan.expiresAt <= nowTS {
		o.mu.Unlock()
		return backup.RestoreBeginResponse{}, backup.NewRestoreError("restore_plan_expired", 409)
	}
	o.mu.Unlock()

	if err := o.assertIdle(ctx, true); err != nil {
		return backup.RestoreBeginResponse{}, err
	}
	archivePath, err := plan.backupSvc.ArchivePath(name)
	if err != nil {
		o.mu.Lock()
		if o.plan == plan {
			o.dropPlanLocked()
		}
		o.mu.Unlock()
		return backup.RestoreBeginResponse{}, err
	}
	curFP, err := backup.SHA256File(archivePath)
	if err != nil || curFP != plan.fp {
		o.mu.Lock()
		if o.plan == plan {
			o.dropPlanLocked()
		}
		o.mu.Unlock()
		return backup.RestoreBeginResponse{}, backup.NewRestoreError("restore_archive_changed", 409)
	}

	var idBytes [16]byte
	var tokBytes [32]byte
	_, _ = rand.Read(idBytes[:])
	_, _ = rand.Read(tokBytes[:])
	receiptID := hex.EncodeToString(idBytes[:])
	token := base64.RawURLEncoding.EncodeToString(tokBytes[:])
	tokHash := sha256.Sum256([]byte(token))

	rec := &backup.RestoreReceipt{
		ID:            receiptID,
		TokenHash:     hex.EncodeToString(tokHash[:]),
		IssuedAt:      epoch(o.now()),
		State:         "running",
		Phase:         "draining",
		ErrorCode:     nil,
		RolledBack:    false,
		OriginalSaved: false,
	}

	o.mu.Lock()
	if err := o.ensureAvailableLocked(); err != nil {
		o.mu.Unlock()
		return backup.RestoreBeginResponse{}, err
	}
	if o.plan != plan || plan.expiresAt <= epoch(o.now()) {
		if o.plan == plan {
			o.dropPlanLocked()
		}
		o.mu.Unlock()
		return backup.RestoreBeginResponse{}, backup.NewRestoreError("restore_plan_expired", 409)
	}
	if err := o.files.Persist(rec); err != nil {
		o.mu.Unlock()
		return backup.RestoreBeginResponse{}, err
	}
	if o.planTimer != nil {
		o.planTimer.Stop()
		o.planTimer = nil
	}
	o.plan = nil
	o.receipt = rec
	o.maintenance = true
	o.running = true
	o.runDone = make(chan struct{})
	o.mu.Unlock()

	o.hooks.PauseScheduler()
	go o.run(plan)
	return backup.RestoreBeginResponse{ID: receiptID, Token: token}, nil
}

func (o *OnlineRestore) updatePhase(phase string, mutate func(*backup.RestoreReceipt)) error {
	o.mu.Lock()
	rec := *o.receipt
	rec.Phase = phase
	if mutate != nil {
		mutate(&rec)
	}
	err := o.files.Persist(&rec)
	if err == nil {
		o.receipt = &rec
	}
	o.mu.Unlock()
	return err
}

func (o *OnlineRestore) run(plan *restorePlan) {
	defer func() {
		if plan.backupSvc != nil {
			plan.backupSvc.UnpinRestore(plan.name)
		}
		_ = os.RemoveAll(plan.dir)
		o.mu.Lock()
		o.running = false
		if o.runDone != nil {
			close(o.runDone)
			o.runDone = nil
		}
		o.mu.Unlock()
	}()

	stopped, switched, stopFailed := false, false, false
	runErr := func() error {
		drainCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := o.waitDrained(drainCtx); err != nil {
			return backup.NewRestoreError("restore_active_work", 409)
		}
		if err := o.hooks.DrainBackground(drainCtx); err != nil {
			return backup.NewRestoreError("restore_active_work", 409)
		}
		if err := o.assertIdle(drainCtx, false); err != nil {
			return err
		}
		if err := o.updatePhase("safety_backup", nil); err != nil {
			return err
		}
		svc := o.hooks.CurrentBackup()
		if svc == nil {
			return backup.NewRestoreError("restore_failed", 500)
		}
		archivePath, err := svc.Create(context.Background(), nil, false)
		if err != nil {
			return err
		}
		if err := backup.AtomicCopy(archivePath, o.files.Safety); err != nil {
			return err
		}
		safetyTS := epoch(o.now())
		if err := o.updatePhase("closing", func(r *backup.RestoreReceipt) { r.SafetyCreatedAt = &safetyTS }); err != nil {
			return err
		}
		stopFailed = true
		if err := o.hooks.StopRuntime(context.Background()); err != nil {
			return err
		}
		stopFailed = false
		stopped = true

		if err := o.files.SaveOriginal(context.Background()); err != nil {
			return err
		}
		if err := o.updatePhase("switching", func(r *backup.RestoreReceipt) { r.OriginalSaved = true }); err != nil {
			return err
		}
		switched = true
		if err := o.files.Install(filepath.Join(plan.dir, "restored")); err != nil {
			return err
		}
		if err := o.updatePhase("reloading", nil); err != nil {
			return err
		}
		if err := o.hooks.StartRuntime(context.Background()); err != nil {
			return err
		}
		if err := o.updatePhase("finished", func(r *backup.RestoreReceipt) { r.State = "succeeded" }); err != nil {
			return err
		}
		o.mu.Lock()
		o.maintenance = false
		o.mu.Unlock()
		return nil
	}()

	if runErr == nil {
		return
	}

	code := "restore_failed"
	var rerr *backup.RestoreError
	if errors.As(runErr, &rerr) {
		code = rerr.Code
	}
	if stopFailed {
		// Fail closed: cannot prove every old SQLite writer closed cleanly.
		c := "restore_cleanup_failed"
		_ = o.updatePhase("cleanup_failed", func(r *backup.RestoreReceipt) {
			r.State = "blocked"
			r.ErrorCode = &c
		})
		return
	}

	rbErr := func() error {
		if switched {
			_ = o.hooks.StopRuntime(context.Background())
			if err := o.updatePhase("rolling_back", nil); err != nil {
				return err
			}
			if err := o.files.Rollback(); err != nil {
				return err
			}
		}
		if stopped {
			if err := o.hooks.StartRuntime(context.Background()); err != nil {
				return err
			}
		}
		c := code
		if err := o.updatePhase("finished", func(r *backup.RestoreReceipt) {
			r.State = "failed"
			r.ErrorCode = &c
			r.RolledBack = switched
		}); err != nil {
			return err
		}
		o.mu.Lock()
		o.maintenance = false
		o.mu.Unlock()
		if svc := o.hooks.CurrentBackup(); svc != nil {
			if pending, err := svc.RestoreReviewRequired(context.Background()); err == nil && !pending {
				o.hooks.ResumeScheduler()
			}
		}
		return nil
	}()

	if rbErr != nil {
		// Fail closed: keep maintenance mode enabled after a rollback failure.
		c := "restore_rollback_failed"
		o.mu.Lock()
		rec := *o.receipt
		rec.State = "blocked"
		rec.Phase = "failed_closed"
		rec.ErrorCode = &c
		o.receipt = &rec
		o.maintenance = true
		o.mu.Unlock()
		_ = o.files.Persist(&rec)
	}
}

func (o *OnlineRestore) WaitFinished() {
	o.mu.Lock()
	ch := o.runDone
	o.mu.Unlock()
	if ch != nil {
		<-ch
	}
}

func (o *OnlineRestore) Status(identifier, token string) (backup.RestoreStatusResponse, error) {
	o.mu.Lock()
	rec := o.receipt
	o.mu.Unlock()
	if rec == nil || rec.ID != identifier || epoch(o.now()) > rec.IssuedAt+3600 {
		return backup.RestoreStatusResponse{}, backup.NewRestoreError("restore_receipt_not_found", 404)
	}
	gotHash := sha256.Sum256([]byte(token))
	if !hmac.Equal([]byte(rec.TokenHash), []byte(hex.EncodeToString(gotHash[:]))) {
		return backup.RestoreStatusResponse{}, backup.NewRestoreError("restore_receipt_not_found", 404)
	}
	return backup.RestoreStatusResponse{
		ID:             rec.ID,
		State:          rec.State,
		Phase:          rec.Phase,
		ErrorCode:      rec.ErrorCode,
		RolledBack:     rec.RolledBack,
		ReviewRequired: rec.State == "succeeded",
	}, nil
}

func (o *OnlineRestore) SafetyEntry() *backup.Entry {
	if !backup.IsRegularFile(o.files.Safety) {
		return nil
	}
	st, err := os.Stat(o.files.Safety)
	if err != nil {
		return nil
	}
	created := float64(st.ModTime().Unix()) + float64(st.ModTime().Nanosecond())/1e9
	o.mu.Lock()
	if o.receipt != nil && o.receipt.SafetyCreatedAt != nil {
		created = *o.receipt.SafetyCreatedAt
	}
	o.mu.Unlock()
	return &backup.Entry{
		Name:        "before-online-restore.zip",
		Size:        st.Size(),
		CreatedAt:   created,
		ArchiveInfo: backup.ReadArchiveInfo(o.files.Safety),
	}
}

func (o *OnlineRestore) AcquireSafety() (string, error) {
	o.mu.Lock()
	maint := o.maintenance
	o.mu.Unlock()
	if maint || o.SafetyEntry() == nil {
		return "", backup.NewRestoreError("restore_busy", 409)
	}
	o.mu.Lock()
	o.downloads["safety"]++
	o.mu.Unlock()
	return o.files.Safety, nil
}

func (o *OnlineRestore) ReleaseDownload(name string) {
	o.mu.Lock()
	if count := o.downloads[name]; count <= 1 {
		delete(o.downloads, name)
	} else {
		o.downloads[name] = count - 1
	}
	o.mu.Unlock()
}

func (o *OnlineRestore) Review(ctx context.Context) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := o.ensureIdleLocked(); err != nil {
		return err
	}

	q := o.hooks.CurrentQueue()
	if q == nil || q.db == nil {
		return backup.NewRestoreError("online_restore_unavailable", 503)
	}
	if err := q.transaction(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "DELETE FROM settings WHERE key=?", backup.ReviewSettingKey)
		return err
	}); err != nil {
		return err
	}
	o.hooks.ResumeScheduler()
	return nil
}
