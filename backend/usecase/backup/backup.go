package backup

import (
	"archive/zip"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/dalamudx/ReleaseTracker/backend/dbmate"
	"github.com/dalamudx/ReleaseTracker/backend/domain/version"
)

const (
	Format             = 1
	MaxDatabaseBytes   = 2 << 30
	MaxKeyBytes        = 65536
	MaxArchiveBytes    = MaxDatabaseBytes + 2*MaxKeyBytes + (1 << 20)
	StatusSettingKey   = "system.instance_backup_status"
	ReviewSettingKey   = "restore.review_required"
	MinimumLocalCopies = 1
)

// Synchronized from the project VERSION by scripts/sync-version.mjs.
//
//go:embed VERSION
var embeddedVersion string

var AppVersion = strings.TrimSpace(embeddedVersion)
var releaseVersion = regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)

var ArchiveNameRegex = regexp.MustCompile("^releasetracker-[0-9]+-[0-9a-f]{8}\\.zip$")

// ManagementError carries a finite public error code and HTTP status for backup CRUD.
type ManagementError struct {
	Code       string
	Status     int
	AppVersion *string
}

func (e *ManagementError) Error() string { return e.Code }

func NewManagementError(code string, status int) *ManagementError {
	if status == 0 {
		status = 409
	}
	return &ManagementError{Code: code, Status: status}
}

// RestoreError carries a finite public error code and HTTP status for online restore.
type RestoreError struct {
	Code   string
	Status int
}

func (e *RestoreError) Error() string { return e.Code }

func NewRestoreError(code string, status int) *RestoreError {
	if status == 0 {
		status = 409
	}
	return &RestoreError{Code: code, Status: status}
}

type Manifest struct {
	Format        int               `json:"format"`
	Version       string            `json:"version"`
	CreatedAt     float64           `json:"created_at"`
	Migrations    []string          `json:"migrations"`
	Reason        string            `json:"reason"`
	PrunedOrphans map[string]int64  `json:"pruned_orphans"`
	SHA256        map[string]string `json:"sha256"`
}

type ArchiveInfo struct {
	AppVersion    *string `json:"app_version"`
	Compatibility string  `json:"compatibility,omitempty"`
}

const (
	Current      = "current"
	Upgrade      = "upgrade"
	Newer        = "newer"
	Incompatible = "incompatible"
)

// Info is a hint until the ledger is checked against the actual database.
func (m Manifest) Info() ArchiveInfo {
	info := ArchiveInfo{AppVersion: m.ApplicationVersion(), Compatibility: Incompatible}
	if m.Format != Format || len(m.Migrations) == 0 {
		return info
	}
	if info.AppVersion != nil {
		from, valid := version.Parse(*info.AppVersion)
		to, known := version.Parse(AppVersion)
		if !valid || !known {
			return info
		}
		if from.Compare(to) > 0 {
			info.Compatibility = Newer
			return info
		}
	}
	ids := dbmate.Versions()
	n := min(len(ids), len(m.Migrations))
	if !slices.Equal(ids[:n], m.Migrations[:n]) {
		return info
	}
	switch {
	case len(m.Migrations) > len(ids):
		info.Compatibility = Newer
	case len(m.Migrations) < len(ids):
		info.Compatibility = Upgrade
	default:
		info.Compatibility = Current
	}
	return info
}

type Entry struct {
	Name      string  `json:"name"`
	Size      int64   `json:"size"`
	CreatedAt float64 `json:"created_at"`
	ArchiveInfo
}

type ListEntry struct {
	Name      string  `json:"name"`
	Size      int64   `json:"size"`
	CreatedAt float64 `json:"created_at"`
	ArchiveInfo
	InUse bool `json:"in_use"`
}

type ListResponse struct {
	Directory              string      `json:"directory"`
	IntervalHours          int         `json:"interval_hours"`
	Retention              int         `json:"retention"`
	TotalSize              int64       `json:"total_size"`
	MinimumLocalArchives   int         `json:"minimum_local_archives"`
	Running                bool        `json:"running"`
	RestoreReviewRequired  bool        `json:"restore_review_required"`
	LastSuccessAt          *float64    `json:"last_success_at"`
	LastFailureAt          *float64    `json:"last_failure_at"`
	LastErrorCode          *string     `json:"last_error_code"`
	ConsecutiveFailures    int         `json:"consecutive_failures"`
	Overdue                bool        `json:"overdue"`
	Items                  []ListEntry `json:"items"`
	OnlineRestoreAvailable bool        `json:"online_restore_available"`
	SafetyBackup           *Entry      `json:"safety_backup"`
}

type RestorePlanResponse struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Fingerprint string   `json:"fingerprint"`
	ExpiresAt   float64  `json:"expires_at"`
	CreatedAt   *float64 `json:"created_at"`
	ArchiveInfo
	MutationPerformed bool `json:"mutation_performed"`
}

type RestoreConfirmation struct {
	PlanID            string `json:"plan_id"`
	Fingerprint       string `json:"fingerprint"`
	ConfirmName       string `json:"confirm_name"`
	DataLossConfirmed bool   `json:"data_loss_confirmed"`
}

type RestoreBeginResponse struct {
	ID    string `json:"id"`
	Token string `json:"token"`
}

type RestoreReceipt struct {
	ID              string   `json:"id"`
	TokenHash       string   `json:"token_hash"`
	IssuedAt        float64  `json:"issued_at"`
	State           string   `json:"state"`
	Phase           string   `json:"phase"`
	ErrorCode       *string  `json:"error_code"`
	RolledBack      bool     `json:"rolled_back"`
	OriginalSaved   bool     `json:"original_saved"`
	SafetyCreatedAt *float64 `json:"safety_created_at,omitempty"`
}

type RestoreStatusResponse struct {
	ID             string  `json:"id"`
	State          string  `json:"state"`
	Phase          string  `json:"phase"`
	ErrorCode      *string `json:"error_code"`
	RolledBack     bool    `json:"rolled_back"`
	ReviewRequired bool    `json:"review_required"`
}

// Older Go archives cannot reliably identify their writer; use their schema instead.
func (m Manifest) ApplicationVersion() *string {
	v := strings.TrimSpace(m.Version)
	// Older Go builds wrote 1.1.19 regardless of the running release.
	if m.Format != Format || len(v) > 96 || !releaseVersion.MatchString(v) || strings.TrimPrefix(v, "v") == "1.1.19" {
		return nil
	}
	return &v
}

// ReadArchiveInfo reads only the bounded manifest. Full validation is mandatory before restore.
func ReadArchiveInfo(path string) ArchiveInfo {
	z, err := zip.OpenReader(path)
	if err != nil {
		return ArchiveInfo{}
	}
	defer z.Close()
	var manifest *zip.File
	for _, f := range z.File {
		if f.Name == "manifest.json" {
			if manifest != nil || !f.Mode().IsRegular() || f.UncompressedSize64 > MaxKeyBytes {
				return ArchiveInfo{}
			}
			manifest = f
		}
	}
	if manifest == nil {
		return ArchiveInfo{}
	}
	r, err := manifest.Open()
	if err != nil {
		return ArchiveInfo{}
	}
	defer r.Close()
	data, err := io.ReadAll(io.LimitReader(r, MaxKeyBytes+1))
	var m Manifest
	if err != nil || len(data) > MaxKeyBytes || json.Unmarshal(data, &m) != nil {
		return ArchiveInfo{}
	}
	return m.Info()
}

func IsValidArchiveName(name string) bool {
	return ArchiveNameRegex.MatchString(name)
}

// ArchiveCreatedAt mirrors Python archive_created_at: nanoseconds from generated ID or mtime fallback.
func ArchiveCreatedAt(path string) (float64, error) {
	base := filepath.Base(path)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	parts := strings.Split(stem, "-")
	if len(parts) == 3 && parts[0] == "releasetracker" && len(parts[1]) >= 18 && len(parts[1]) <= 20 && allDigits(parts[1]) {
		ns, err := strconv.ParseInt(parts[1], 10, 64)
		if err == nil {
			return float64(ns) / 1e9, nil
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	mt := info.ModTime()
	return float64(mt.Unix()) + float64(mt.Nanosecond())/1e9, nil
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// FailureCode maps arbitrary backup errors to finite public error codes without leaking secrets or paths.
func FailureCode(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, os.ErrDeadlineExceeded) {
		return "timeout"
	}
	var te interface{ Timeout() bool }
	if errors.As(err, &te) && te.Timeout() {
		return "timeout"
	}
	if errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM) {
		return "permission_denied"
	}
	var pe *os.PathError
	if errors.As(err, &pe) {
		return "storage_error"
	}
	var le *os.LinkError
	if errors.As(err, &le) {
		return "storage_error"
	}
	text := err.Error()
	low := strings.ToLower(text)
	switch {
	case strings.Contains(low, "exceeded 120 seconds") || strings.Contains(low, "deadline exceeded"):
		return "timeout"
	case strings.Contains(text, "already running"):
		return "already_running"
	case strings.Contains(text, "integrity"):
		return "integrity_failed"
	case strings.Contains(text, "size limit"):
		return "too_large"
	case strings.Contains(text, "rotation") || strings.Contains(low, "key"):
		return "key_unavailable"
	default:
		return "validation_failed"
	}
}

func SHA256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func IsRegularFile(path string) bool {
	st, err := os.Lstat(path)
	return err == nil && st.Mode().IsRegular()
}

func IsSymlink(path string) bool {
	st, err := os.Lstat(path)
	return err == nil && st.Mode()&os.ModeSymlink != 0
}

func SyncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	syncErr := f.Sync()
	closeErr := f.Close()
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}

func AtomicCopy(src, dst string) error {
	if !IsRegularFile(src) || IsSymlink(dst) {
		return fmt.Errorf("Unsafe restore path")
	}
	parent := filepath.Dir(dst)
	tmp, err := os.CreateTemp(parent, ".restore-write-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		_ = tmp.Close()
		return err
	}
	_, copyErr := io.Copy(tmp, in)
	closeInErr := in.Close()
	if copyErr != nil {
		_ = tmp.Close()
		return copyErr
	}
	if closeInErr != nil {
		_ = tmp.Close()
		return closeInErr
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return err
	}
	cleanup = false
	return SyncDir(parent)
}

func WriteJSONAtomic(path string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	parent := filepath.Dir(path)
	tmp, err := os.CreateTemp(parent, ".restore-state-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return SyncDir(parent)
}
