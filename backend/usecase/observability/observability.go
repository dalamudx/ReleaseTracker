package observability

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync/atomic"
)

const (
	MetricsTokenSettingKey = "system.metrics_token_digest"
	MinTokenLength         = 16
	MaxTokenLength         = 512
	DigestLength           = 64
)

var (
	ErrTokenNotString   = errors.New("Metrics token must be a string")
	ErrInvalidToken     = errors.New("Metrics token must be 16-512 printable ASCII characters without whitespace")
	ErrVerifierMismatch = errors.New("Metrics credential verifier mismatch")
)

type TokenState struct {
	Configured bool    `json:"configured"`
	Token      *string `json:"token,omitempty"`
}

type DailyStat struct {
	Date     string         `json:"date"`
	Channels map[string]int `json:"channels"`
}

type RecentExecution struct {
	ID            int64   `json:"id"`
	Kind          string  `json:"kind"`
	Label         string  `json:"target_label"`
	State         string  `json:"state"`
	UpdatedAt     float64 `json:"updated_at"`
	FromVersion   string  `json:"from_version,omitempty"`
	ToVersion     string  `json:"to_version,omitempty"`
	SameTagUpdate bool    `json:"same_tag_update,omitempty"`
}

type ReleaseStats struct {
	TotalTrackers    int               `json:"total_trackers"`
	EnabledTrackers  int               `json:"enabled_trackers"`
	FailedTrackers   int               `json:"failed_trackers"`
	TotalExecutors   int               `json:"total_executors"`
	EnabledExecutors int               `json:"enabled_executors"`
	PendingApprovals int               `json:"pending_approvals"`
	FailedExecutions int               `json:"failed_executions"`
	FailuresInFlight int               `json:"processing_failures"`
	NeedsAttention   int               `json:"needs_attention"`
	RunningTasks     int               `json:"running_tasks"`
	RecentExecutions []RecentExecution `json:"recent_executions"`
	UnknownPublished int               `json:"unknown_published"`
	TotalReleases    int               `json:"total_releases"`
	RecentReleases   int               `json:"recent_releases"`
	LatestUpdate     *string           `json:"latest_update"`
	DailyStats       []DailyStat       `json:"daily_stats"`
	ChannelStats     map[string]int    `json:"channel_stats"`
	ReleaseTypeStats map[string]int    `json:"release_type_stats"`
}

type ReadTaskCursor struct {
	ID        int64   `json:"id"`
	UpdatedAt float64 `json:"updated_at"`
}

// BackupCounters tracks process-local backup gauges exported on /metrics.
type BackupCounters struct {
	lastSuccessBits atomic.Uint64
	failures        atomic.Int64
}

func (b *BackupCounters) RecordSuccess(unixSeconds float64) {
	if b == nil {
		return
	}
	b.lastSuccessBits.Store(math.Float64bits(unixSeconds))
}

func (b *BackupCounters) RecordFailure() {
	if b == nil {
		return
	}
	b.failures.Add(1)
}

func (b *BackupCounters) LastSuccess() float64 {
	if b == nil {
		return 0
	}
	return math.Float64frombits(b.lastSuccessBits.Load())
}

func (b *BackupCounters) Failures() int64 {
	if b == nil {
		return 0
	}
	return b.failures.Load()
}

func IsValidDigest(digest string) bool {
	if len(digest) != DigestLength {
		return false
	}
	for i := 0; i < len(digest); i++ {
		c := digest[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func isPrintableASCIINoSpace(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		// Printable ASCII excluding space (0x21..0x7E) covers all non-whitespace printable ASCII.
		if c < 0x21 || c > 0x7e {
			return false
		}
	}
	return true
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] > 0x7f {
			return false
		}
	}
	return true
}

// EncodeToken returns the hex SHA-256 verifier for a valid token, or "" to revoke it.
// Error messages never echo the rejected token.
func EncodeToken(token string) (string, error) {
	if token == "" {
		return "", nil
	}
	if len(token) < MinTokenLength || len(token) > MaxTokenLength || !isPrintableASCIINoSpace(token) {
		return "", ErrInvalidToken
	}
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:]), nil
}

// Matches compares a presented token with a stored hex SHA-256 digest in constant time.
func Matches(digest, supplied string) bool {
	if !IsValidDigest(digest) || supplied == "" || !isASCII(supplied) {
		return false
	}
	sum := sha256.Sum256([]byte(supplied))
	got := hex.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(got), []byte(digest)) == 1
}

// --- Prometheus Operational Metrics ---

var (
	TaskKinds  = []string{"fetch", "deploy", "recover"}
	TaskStates = []string{
		"queued",
		"running",
		"retry_wait",
		"succeeded",
		"no_change",
		"skipped",
		"failed",
		"cancelled",
		"superseded",
		"needs_attention",
	}
	FetchRunStatuses = []string{"success", "partial", "failed", "interrupted"}
	ErrorCodes       = []string{
		"security_validation_failed",
		"upstream_tls_failed",
		"upstream_timeout",
		"upstream_unreachable",
		"other",
	}
	OutboxQueues   = []string{"executor", "admission"}
	OutboxStatuses = []string{"pending", "sending", "delivered", "failed", "discarded"}
)

type TaskBucket struct {
	Count        int64
	MinCreatedAt float64
	HasMin       bool
}

type AttemptBucket struct {
	Count       int64
	DurationSec float64
}

type OutboxBucket struct {
	Count        int64
	MinCreatedAt float64
	HasMin       bool
}

type Snapshot struct {
	Tasks         map[[2]string]TaskBucket
	Attempts24h   map[string]AttemptBucket
	FetchRuns24h  map[string]int64
	TaskErrors24h map[[2]string]int64
	Outbox        map[[2]string]OutboxBucket
}

func formatMetricFloat(v float64) string {
	if v == 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return "0"
	}
	if v == math.Trunc(v) && math.Abs(v) < 1e15 {
		return strconv.FormatInt(int64(v), 10)
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func formatLabels(pairs ...string) string {
	if len(pairs) == 0 {
		return ""
	}
	parts := make([]string, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		b, _ := json.Marshal(pairs[i+1])
		parts = append(parts, pairs[i]+"="+string(b))
	}
	return "{" + strings.Join(parts, ",") + "}"
}

// RenderPrometheus formats the low-cardinality Prometheus gauges matching 1.1.19 exactly.
// No credentials, URLs, task messages, target names, or unbounded IDs ever enter labels.
func RenderPrometheus(snap Snapshot, now float64, backup *BackupCounters) string {
	var lines []string
	declare := func(name, helpText string) {
		lines = append(lines,
			"# HELP releasetracker_"+name+" "+helpText,
			"# TYPE releasetracker_"+name+" gauge",
		)
	}
	sampleInt := func(name string, val int64, labels ...string) {
		lines = append(lines, fmt.Sprintf("releasetracker_%s%s %d", name, formatLabels(labels...), val))
	}
	sampleFloat := func(name string, val float64, labels ...string) {
		lines = append(lines, fmt.Sprintf("releasetracker_%s%s %s", name, formatLabels(labels...), formatMetricFloat(val)))
	}

	declare("tasks", "Retained tasks by kind and state, including dismissed tasks.")
	for _, kind := range TaskKinds {
		for _, state := range TaskStates {
			sampleInt("tasks", snap.Tasks[[2]string{kind, state}].Count, "kind", kind, "state", state)
		}
	}

	declare("task_oldest_pending_seconds", "Age of oldest queued or retrying task; includes intentional maintenance waits.")
	for _, kind := range TaskKinds {
		hasMin := false
		minTS := 0.0
		for _, st := range []string{"queued", "retry_wait"} {
			if b, ok := snap.Tasks[[2]string{kind, st}]; ok && b.HasMin {
				if !hasMin || b.MinCreatedAt < minTS {
					minTS = b.MinCreatedAt
					hasMin = true
				}
			}
		}
		age := 0.0
		if hasMin {
			age = math.Max(0, now-minTS)
		}
		sampleFloat("task_oldest_pending_seconds", age, "kind", kind)
	}

	declare("task_attempts_24h", "Completed attempts in the last 24 hours.")
	declare("task_attempt_duration_seconds_24h", "Sum of completed attempt durations in the last 24 hours.")
	for _, kind := range TaskKinds {
		a := snap.Attempts24h[kind]
		sampleInt("task_attempts_24h", a.Count, "kind", kind)
		sampleFloat("task_attempt_duration_seconds_24h", a.DurationSec, "kind", kind)
	}

	declare("fetch_runs_24h", "Completed source fetch runs in the last 24 hours, by result.")
	for _, status := range FetchRunStatuses {
		sampleInt("fetch_runs_24h", snap.FetchRuns24h[status], "status", status)
	}

	declare("task_errors_24h", "Attempts with an error in the last 24 hours; unknown codes are grouped.")
	for _, kind := range TaskKinds {
		for _, code := range ErrorCodes {
			sampleInt("task_errors_24h", snap.TaskErrors24h[[2]string{kind, code}], "kind", kind, "code", code)
		}
	}

	declare("notification_outbox", "Retained notification outbox entries by queue and status.")
	declare("notification_oldest_pending_seconds", "Age of oldest pending or sending notification.")
	for _, queue := range OutboxQueues {
		for _, status := range OutboxStatuses {
			sampleInt("notification_outbox", snap.Outbox[[2]string{queue, status}].Count, "queue", queue, "status", status)
		}
		hasMin := false
		minTS := 0.0
		for _, st := range []string{"pending", "sending"} {
			if b, ok := snap.Outbox[[2]string{queue, st}]; ok && b.HasMin {
				if !hasMin || b.MinCreatedAt < minTS {
					minTS = b.MinCreatedAt
					hasMin = true
				}
			}
		}
		age := 0.0
		if hasMin {
			age = math.Max(0, now-minTS)
		}
		sampleFloat("notification_oldest_pending_seconds", age, "queue", queue)
	}

	declare("backup_last_success_timestamp_seconds", "Last successful backup in this process, or zero if none.")
	sampleFloat("backup_last_success_timestamp_seconds", backup.LastSuccess())
	declare("backup_failures", "Failed backup requests in this process, including busy or invalid requests.")
	sampleInt("backup_failures", backup.Failures())

	return strings.Join(lines, "\n") + "\n"
}
