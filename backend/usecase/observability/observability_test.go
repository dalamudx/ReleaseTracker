package observability

import (
	"strings"
	"testing"
)

func TestEncodeAndMatchesTokenValidationNeverEchoesSecret(t *testing.T) {
	valid := "scrape-token-1234567890"
	digest, err := EncodeToken(valid)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !IsValidDigest(digest) {
		t.Fatalf("expected 64-char hex digest, got %q", digest)
	}
	if !Matches(digest, valid) {
		t.Fatalf("expected valid token to match")
	}
	if Matches(digest, valid+"x") || Matches(digest, "") || Matches("", valid) {
		t.Fatalf("unexpected match on wrong/empty token")
	}

	revoked, err := EncodeToken("")
	if err != nil || revoked != "" {
		t.Fatalf("empty token should revoke cleanly: %q %v", revoked, err)
	}

	badTokens := []string{
		"short-secret",
		"secret with space 123456",
		"secret\twith\ttab123456",
		"secret\nwithnewline123",
		"secret-中文-1234567890",
		strings.Repeat("a", MaxTokenLength+1),
	}
	for _, bad := range badTokens {
		_, err := EncodeToken(bad)
		if err == nil {
			t.Fatalf("expected error for invalid token %q", bad)
		}
		if strings.Contains(err.Error(), bad) {
			t.Fatalf("error message echoed rejected token: %q", err.Error())
		}
	}
}

func TestRenderPrometheusFamiliesTypesAndLowCardinality(t *testing.T) {
	var bc BackupCounters
	bc.RecordSuccess(1700000123.5)
	bc.RecordFailure()
	bc.RecordFailure()

	snap := Snapshot{
		Tasks: map[[2]string]TaskBucket{
			{"fetch", "queued"}:   {Count: 2, MinCreatedAt: 1700000000, HasMin: true},
			{"deploy", "running"}: {Count: 1, MinCreatedAt: 1700000050, HasMin: true},
		},
		Attempts24h: map[string]AttemptBucket{
			"fetch": {Count: 4, DurationSec: 12.5},
		},
		FetchRuns24h: map[string]int64{
			"success": 3,
			"partial": 1,
		},
		TaskErrors24h: map[[2]string]int64{
			{"fetch", "upstream_unreachable"}: 2,
			{"deploy", "other"}:               1,
		},
		Outbox: map[[2]string]OutboxBucket{
			{"executor", "pending"}: {Count: 1, MinCreatedAt: 1700000090, HasMin: true},
			{"admission", "failed"}: {Count: 2, MinCreatedAt: 1700000000, HasMin: true},
		},
	}

	out := RenderPrometheus(snap, 1700000100, &bc)
	for _, want := range []string{
		"# TYPE releasetracker_tasks gauge",
		"releasetracker_tasks{kind=\"fetch\",state=\"queued\"} 2",
		"releasetracker_task_oldest_pending_seconds{kind=\"fetch\"} 100",
		"releasetracker_task_oldest_pending_seconds{kind=\"deploy\"} 0",
		"releasetracker_task_attempts_24h{kind=\"fetch\"} 4",
		"releasetracker_task_attempt_duration_seconds_24h{kind=\"fetch\"} 12.5",
		"releasetracker_fetch_runs_24h{status=\"success\"} 3",
		"releasetracker_fetch_runs_24h{status=\"partial\"} 1",
		"releasetracker_task_errors_24h{kind=\"fetch\",code=\"upstream_unreachable\"} 2",
		"releasetracker_task_errors_24h{kind=\"deploy\",code=\"other\"} 1",
		"releasetracker_notification_outbox{queue=\"executor\",status=\"pending\"} 1",
		"releasetracker_notification_oldest_pending_seconds{queue=\"executor\"} 10",
		"releasetracker_notification_oldest_pending_seconds{queue=\"admission\"} 0",
		"releasetracker_backup_last_success_timestamp_seconds 1700000123.5",
		"releasetracker_backup_failures 2",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing line %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "queue=\"release\"") {
		t.Fatalf("1.1.19 notification_outbox must only emit executor and admission queues")
	}
}
