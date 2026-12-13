package bootstrap

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend/repository/sqlite"
	"github.com/dalamudx/ReleaseTracker/backend/usecase/backup"
)

func TestRestoreReviewGatesWorkerReloadAndRestart(t *testing.T) {
	t.Run("initialized", func(t *testing.T) { testRestoreReview(t, false) })
	t.Run("pending setup", func(t *testing.T) { testRestoreReview(t, true) })
}

func testRestoreReview(t *testing.T, pending bool) {
	ctx := t.Context()
	dir := t.TempDir()
	InitTestDB(t, dir)
	if !pending {
		seedRuntimeAdmin(t, dir)
	}
	h := &liveRuntimeHarness{dir: dir, now: time.Now}
	open := func() *sqlite.OnlineRestore {
		t.Helper()
		r := sqlite.NewOnlineRestore(filepath.Join(dir, "releases.db"), h, nil)
		if err := r.Open(ctx); err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := open()
	defer func() { _ = r.Close(ctx) }()
	if pending {
		h.ResumeScheduler()
	}
	if !r.Enabled() || h.workers.IsStarted() == pending {
		t.Fatal("workers must start only for initialized instances")
	}
	if _, err := h.CurrentQueue().SaveSetting(ctx, "system.online_restore", "false"); err != nil {
		t.Fatal(err)
	}
	path, err := h.CurrentBackup().Create(ctx, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if pending {
		if _, err := sqlite.ResetAdminPassword(ctx, dir, "before-restore"); err != nil {
			t.Fatal(err)
		}
		h.ResumeScheduler()
		if !h.workers.IsStarted() {
			t.Fatal("setup did not start workers")
		}
	}
	name := filepath.Base(path)
	plan, err := r.Preview(ctx, name, 1)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := r.Begin(ctx, name, backup.RestoreConfirmation{
		PlanID: plan.ID, Fingerprint: plan.Fingerprint, ConfirmName: name, DataLossConfirmed: true,
	}, 1)
	if err != nil {
		t.Fatal(err)
	}
	r.WaitFinished()
	if status, err := r.Status(receipt.ID, receipt.Token); err != nil || status.State != "succeeded" || !r.Enabled() {
		t.Fatalf("restore and startup policy: %+v, %v", status, err)
	}
	assertPaused := func() {
		t.Helper()
		if h.workers.IsStarted() || !h.workers.paused.Load() {
			t.Fatal("worker loops must not start before review")
		}
		h.ResumeScheduler()
		if h.workers.IsStarted() || !h.workers.paused.Load() {
			t.Fatal("scheduler resume bypassed review")
		}
	}
	assertPaused()
	if got, err := h.CurrentQueue().AdminSetupPending(ctx); err != nil || got != pending {
		t.Fatalf("restored setup state: %v, %v", got, err)
	}
	if err := r.Close(ctx); err != nil {
		t.Fatal(err)
	}
	r = open()
	if r.Enabled() {
		t.Fatal("restart did not apply the saved restore policy")
	}
	assertPaused()
	if pending {
		if _, err := sqlite.ResetAdminPassword(ctx, dir, "after-restore"); err != nil {
			t.Fatal(err)
		}
		assertPaused()
	}
	if err := r.Review(ctx); err != nil {
		t.Fatal(err)
	}
	if !h.workers.IsStarted() || h.workers.paused.Load() {
		t.Fatal("review did not resume worker loops")
	}
}
