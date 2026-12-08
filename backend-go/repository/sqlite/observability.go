package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/tasklist"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/observability"
)

func (q *Queue) Ping(ctx context.Context) error {
	var one int
	if err := q.db.QueryRowContext(ctx, "SELECT 1").Scan(&one); err != nil {
		return err
	}
	if one != 1 {
		return errors.New("database readiness probe failed")
	}
	return nil
}

func (q *Queue) ListTasks(ctx context.Context, f tasklist.Filter) ([]tasklist.Item, int, error) {
	return (&Preview{db: q.db}).ListTasks(ctx, f)
}

func (q *Queue) TaskDetail(ctx context.Context, id int64) (*tasklist.Detail, error) {
	return (&Preview{db: q.db}).TaskDetail(ctx, id)
}

// ClearFinishedTasks hides settled tasks while keeping audit records and trigger deduplication.
func (q *Queue) ClearFinishedTasks(ctx context.Context, settledBefore *float64, readTasks []observability.ReadTaskCursor) (int64, error) {
	if readTasks != nil && len(readTasks) == 0 {
		return 0, nil
	}
	nowSec := float64(q.now().UnixMicro()) / 1e6
	args := []any{nowSec, settledBefore, settledBefore}
	cond := ""
	if readTasks != nil {
		clauses := make([]string, 0, len(readTasks))
		for _, item := range readTasks {
			clauses = append(clauses, "(id=? AND updated_at<=?)")
			args = append(args, item.ID, item.UpdatedAt)
		}
		cond = " AND (" + strings.Join(clauses, " OR ") + ")"
	}
	var cleared int64
	err := q.transaction(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx,
			"UPDATE tasks SET cleared_at=? WHERE cleared_at IS NULL AND state IN ('succeeded','no_change','skipped','failed','cancelled','superseded') AND (? IS NULL OR updated_at<=?)"+cond,
			args...)
		if err != nil {
			return err
		}
		cleared, err = res.RowsAffected()
		return err
	})
	return cleared, err
}

// --- Metrics Scrape Credential ---

func (q *Queue) GetMetricsTokenDigest(ctx context.Context) (string, error) {
	record, err := q.SettingValue(ctx, observability.MetricsTokenSettingKey)
	if err != nil {
		return "", err
	}
	digest, _, _ := strings.Cut(record, ":")
	if !observability.IsValidDigest(digest) {
		return "", nil
	}
	return digest, nil
}

func (q *Queue) ReadMetricsToken(ctx context.Context) (observability.TokenState, error) {
	q.rotMu.Lock()
	defer q.rotMu.Unlock()

	record, err := q.SettingValue(ctx, observability.MetricsTokenSettingKey)
	if err != nil {
		return observability.TokenState{}, err
	}
	digest, encrypted, _ := strings.Cut(record, ":")
	if encrypted == "" {
		return observability.TokenState{Configured: observability.IsValidDigest(digest)}, nil
	}
	plain, err := q.decryptSecret(encrypted)
	if err != nil {
		return observability.TokenState{}, err
	}
	if !observability.Matches(digest, plain) {
		return observability.TokenState{}, observability.ErrVerifierMismatch
	}
	return observability.TokenState{Configured: true, Token: &plain}, nil
}

func (q *Queue) SaveMetricsToken(ctx context.Context, token string) (bool, error) {
	digest, err := observability.EncodeToken(token)
	if err != nil {
		return false, err
	}
	q.rotMu.Lock()
	defer q.rotMu.Unlock()

	record := ""
	if token != "" {
		encrypted, err := q.encryptSecret(token)
		if err != nil {
			return false, err
		}
		record = digest + ":" + encrypted
	}
	now := time.Now().UTC().Format("2006-01-02T15:04:05.000000")
	err = q.transaction(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx,
			"INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at",
			observability.MetricsTokenSettingKey, record, now)
		return err
	})
	if err != nil {
		return false, err
	}
	return digest != "", nil
}

// --- Prometheus Snapshot Collection ---

func (q *Queue) CollectMetricsSnapshot(ctx context.Context, now time.Time) (observability.Snapshot, error) {
	snap := observability.Snapshot{
		Tasks:         map[[2]string]observability.TaskBucket{},
		Attempts24h:   map[string]observability.AttemptBucket{},
		FetchRuns24h:  map[string]int64{},
		TaskErrors24h: map[[2]string]int64{},
		Outbox:        map[[2]string]observability.OutboxBucket{},
	}
	tx, err := q.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return snap, err
	}
	defer tx.Rollback()

	nowSec := float64(now.UnixMicro()) / 1e6
	cutoffSec := nowSec - 86400

	// 1. Tasks by (kind, state)
	rows, err := tx.QueryContext(ctx, "SELECT kind,state,COUNT(*),MIN(created_at) FROM tasks GROUP BY kind,state")
	if err != nil {
		return snap, err
	}
	for rows.Next() {
		var kind, state string
		var cnt int64
		var minCreated sql.NullFloat64
		if err := rows.Scan(&kind, &state, &cnt, &minCreated); err != nil {
			rows.Close()
			return snap, err
		}
		snap.Tasks[[2]string{kind, state}] = observability.TaskBucket{
			Count:        cnt,
			MinCreatedAt: minCreated.Float64,
			HasMin:       minCreated.Valid,
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return snap, err
	}
	rows.Close()

	// 2. Completed attempts in the last 24 hours
	rows, err = tx.QueryContext(ctx,
		"SELECT t.kind,COUNT(*),COALESCE(SUM(MAX(0,a.finished_at-a.started_at)),0) FROM task_attempts a JOIN tasks t ON t.id=a.task_id WHERE a.finished_at>=? GROUP BY t.kind",
		cutoffSec)
	if err != nil {
		return snap, err
	}
	for rows.Next() {
		var kind string
		var cnt int64
		var dur float64
		if err := rows.Scan(&kind, &cnt, &dur); err != nil {
			rows.Close()
			return snap, err
		}
		snap.Attempts24h[kind] = observability.AttemptBucket{Count: cnt, DurationSec: dur}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return snap, err
	}
	rows.Close()

	// 3. Completed source fetch runs in the last 24 hours
	cutoffISO := now.Local().Add(-24 * time.Hour).Format("2006-01-02T15:04:05.000000")
	rows, err = tx.QueryContext(ctx,
		"SELECT status,COUNT(*) FROM source_fetch_runs WHERE finished_at>=? GROUP BY status",
		cutoffISO)
	if err != nil {
		return snap, err
	}
	for rows.Next() {
		var status string
		var cnt int64
		if err := rows.Scan(&status, &cnt); err != nil {
			rows.Close()
			return snap, err
		}
		snap.FetchRuns24h[status] = cnt
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return snap, err
	}
	rows.Close()

	// 4. Task errors in the last 24 hours (grouped inside SQL to enforce low cardinality)
	rows, err = tx.QueryContext(ctx, `SELECT t.kind,CASE a.error_code
 WHEN 'upstream_connection_failed' THEN 'upstream_unreachable'
 WHEN 'upstream_unreachable' THEN 'upstream_unreachable'
 WHEN 'security_validation_failed' THEN 'security_validation_failed'
 WHEN 'upstream_tls_failed' THEN 'upstream_tls_failed'
 WHEN 'upstream_timeout' THEN 'upstream_timeout'
 ELSE 'other' END, COUNT(*)
 FROM task_attempts a JOIN tasks t ON t.id=a.task_id
 WHERE t.kind IN ('fetch','deploy','recover') AND a.finished_at>=? AND a.error_code IS NOT NULL
 GROUP BY 1,2`, cutoffSec)
	if err != nil {
		return snap, err
	}
	for rows.Next() {
		var kind, code string
		var cnt int64
		if err := rows.Scan(&kind, &code, &cnt); err != nil {
			rows.Close()
			return snap, err
		}
		snap.TaskErrors24h[[2]string{kind, code}] = cnt
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return snap, err
	}
	rows.Close()

	// 5. Notification outbox queues (executor + admission, matching 1.1.19)
	for _, spec := range []struct {
		queue string
		table string
	}{
		{"executor", "executor_notification_outbox"},
		{"admission", "deployment_admission_notification_outbox"},
	} {
		rows, err = tx.QueryContext(ctx,
			fmt.Sprintf("SELECT status,COUNT(*),MIN(created_at) FROM %s GROUP BY status", spec.table))
		if err != nil {
			return snap, err
		}
		for rows.Next() {
			var status string
			var cnt int64
			var minCreated sql.NullFloat64
			if err := rows.Scan(&status, &cnt, &minCreated); err != nil {
				rows.Close()
				return snap, err
			}
			snap.Outbox[[2]string{spec.queue, status}] = observability.OutboxBucket{
				Count:        cnt,
				MinCreatedAt: minCreated.Float64,
				HasMin:       minCreated.Valid,
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return snap, err
		}
		rows.Close()
	}

	return snap, nil
}

// --- Dashboard Release Stats ---

func parseStatsTimestamp(raw string, defaultLoc *time.Location) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, false
	}
	// Try explicit offset / RFC3339 formats first.
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05.999999-07:00",
		"2006-01-02 15:04:05.999999-07:00",
		"2006-01-02 15:04:05-07:00",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	// Naive timestamps inherit the caller-specified timezone (UTC for created_at/latest_update, target_tz for daily_stats).
	for _, layout := range []string{
		"2006-01-02T15:04:05.999999",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05.999999",
		"2006-01-02 15:04:05",
		"2006-01-02",
	} {
		if t, err := time.ParseInLocation(layout, s, defaultLoc); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func formatPydanticUTC(t time.Time) string {
	u := t.UTC()
	if u.Nanosecond() == 0 {
		return u.Format("2006-01-02T15:04:05Z")
	}
	return u.Format("2006-01-02T15:04:05.999999Z")
}

func (q *Queue) GetReleaseStats(ctx context.Context, now time.Time) (observability.ReleaseStats, error) {
	tx, err := q.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return observability.ReleaseStats{}, err
	}
	defer tx.Rollback()

	// Load system timezone (default UTC).
	tzName := "UTC"
	var tzRaw sql.NullString
	if err := tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='system.timezone'").Scan(&tzRaw); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return observability.ReleaseStats{}, err
	}
	if tzRaw.Valid && strings.TrimSpace(tzRaw.String) != "" {
		tzName = strings.TrimSpace(tzRaw.String)
	}
	targetLoc, err := time.LoadLocation(tzName)
	if err != nil {
		targetLoc = time.UTC
	}

	// Load aggregate trackers.
	type trackerMeta struct {
		id    int64
		name  string
		cols  []channelColumn
		kinds map[int64]string
	}
	tRows, err := tx.QueryContext(ctx, "SELECT id, name FROM aggregate_trackers ORDER BY id")
	if err != nil {
		return observability.ReleaseStats{}, err
	}
	var trackers []*trackerMeta
	byID := map[int64]*trackerMeta{}
	for tRows.Next() {
		tm := &trackerMeta{kinds: map[int64]string{}}
		if err := tRows.Scan(&tm.id, &tm.name); err != nil {
			tRows.Close()
			return observability.ReleaseStats{}, err
		}
		trackers = append(trackers, tm)
		byID[tm.id] = tm
	}
	if err := tRows.Err(); err != nil {
		tRows.Close()
		return observability.ReleaseStats{}, err
	}
	tRows.Close()

	// Load enabled sources & authoritative release channels per tracker.
	sRows, err := tx.QueryContext(ctx,
		"SELECT aggregate_tracker_id, id, source_type, source_config FROM aggregate_tracker_sources WHERE enabled != 0 ORDER BY aggregate_tracker_id, source_rank, id")
	if err != nil {
		return observability.ReleaseStats{}, err
	}
	for sRows.Next() {
		var tid, sid int64
		var stype, sconfig string
		if err := sRows.Scan(&tid, &sid, &stype, &sconfig); err != nil {
			sRows.Close()
			return observability.ReleaseStats{}, err
		}
		tm := byID[tid]
		if tm == nil {
			continue
		}
		tm.kinds[sid] = stype
		cols, err := channelColumns(sconfig, sid)
		if err != nil {
			sRows.Close()
			return observability.ReleaseStats{}, err
		}
		for _, c := range cols {
			if c.Enabled {
				tm.cols = append(tm.cols, c)
			}
		}
	}
	if err := sRows.Err(); err != nil {
		sRows.Close()
		return observability.ReleaseStats{}, err
	}
	sRows.Close()

	// Count total tracker configs (aggregate_trackers count; matches get_total_tracker_configs_count).
	totalTrackers := len(trackers)

	// Read all non-merged tracker_release_history joined with primary source_release_history.
	rRows, err := tx.QueryContext(ctx, `
		SELECT trh.aggregate_tracker_id,
		       trh.created_at,
		       srh.tag_name,
		       srh.published_at,
		       srh.prerelease,
		       json_extract(srh.raw_payload, '$.channel_name')
		FROM tracker_release_history trh
		JOIN source_release_history srh ON srh.id = trh.primary_source_release_history_id
		WHERE trh.merged_into_tracker_release_history_id IS NULL
		ORDER BY trh.created_at DESC, trh.id DESC
	`)
	if err != nil {
		return observability.ReleaseStats{}, err
	}
	defer rRows.Close()

	yesterdayUTC := now.UTC().Add(-24 * time.Hour)
	nowTarget := now.In(targetLoc)
	todayTarget := time.Date(nowTarget.Year(), nowTarget.Month(), nowTarget.Day(), 0, 0, 0, 0, targetLoc)
	startTarget := todayTarget.AddDate(0, 0, -6)

	statsMap := map[string]map[string]int{}
	channelStats := map[string]int{}
	releaseTypeStats := map[string]int{}
	totalReleases := 0
	recentReleases := 0
	var latestUpdate *time.Time

	for rRows.Next() {
		var tid int64
		var createdAtRaw string
		var tagName string
		var publishedAtRaw sql.NullString
		var prereleaseInt int
		var rawChannel sql.NullString
		if err := rRows.Scan(&tid, &createdAtRaw, &tagName, &publishedAtRaw, &prereleaseInt, &rawChannel); err != nil {
			return observability.ReleaseStats{}, err
		}
		tm := byID[tid]
		if tm == nil {
			continue
		}
		totalReleases++
		prerelease := prereleaseInt != 0

		if createdAt, ok := parseStatsTimestamp(createdAtRaw, time.UTC); ok && createdAt.UTC().After(yesterdayUTC) {
			recentReleases++
		}
		if publishedAtRaw.Valid && strings.TrimSpace(publishedAtRaw.String) != "" {
			if pubUTC, ok := parseStatsTimestamp(publishedAtRaw.String, time.UTC); ok {
				u := pubUTC.UTC()
				if latestUpdate == nil || u.After(*latestUpdate) {
					cp := u
					latestUpdate = &cp
				}
			}
		}

		// Resolve channel name matching SQLiteStorage._resolve_stats_channel_name.
		ch := ""
		if rawChannel.Valid {
			ch = strings.TrimSpace(rawChannel.String)
		}
		if ch == "" {
			for _, col := range tm.cols {
				if col.Name == "" {
					continue
				}
				ok, err := aliasMatches(col, tm.kinds[col.Source], tagName, prerelease)
				if err == nil && ok {
					ch = col.Name
					break
				}
			}
		}
		if ch == "" {
			if prerelease {
				ch = "prerelease"
			} else {
				ch = "stable"
			}
		}
		channelStats[ch]++

		if prerelease {
			releaseTypeStats["prerelease"]++
		} else {
			releaseTypeStats["release"]++
		}

		if publishedAtRaw.Valid && strings.TrimSpace(publishedAtRaw.String) != "" {
			if pubLocal, ok := parseStatsTimestamp(publishedAtRaw.String, targetLoc); ok {
				localDT := pubLocal.In(targetLoc)
				localDay := time.Date(localDT.Year(), localDT.Month(), localDT.Day(), 0, 0, 0, 0, targetLoc)
				if !localDay.Before(startTarget) && !localDay.After(todayTarget) {
					dateStr := localDay.Format("2006-01-02")
					if statsMap[dateStr] == nil {
						statsMap[dateStr] = map[string]int{}
					}
					statsMap[dateStr][ch]++
				}
			}
		}
	}
	if err := rRows.Err(); err != nil {
		return observability.ReleaseStats{}, err
	}

	for d := startTarget; !d.After(todayTarget); d = d.AddDate(0, 0, 1) {
		key := d.Format("2006-01-02")
		if statsMap[key] == nil {
			statsMap[key] = map[string]int{}
		}
	}
	dates := make([]string, 0, len(statsMap))
	for k := range statsMap {
		dates = append(dates, k)
	}
	sort.Strings(dates)
	dailyStats := make([]observability.DailyStat, 0, len(dates))
	for _, d := range dates {
		dailyStats = append(dailyStats, observability.DailyStat{
			Date:     d,
			Channels: statsMap[d],
		})
	}

	var latestStr *string
	if latestUpdate != nil {
		s := formatPydanticUTC(*latestUpdate)
		latestStr = &s
	}

	return observability.ReleaseStats{
		TotalTrackers:    totalTrackers,
		TotalReleases:    totalReleases,
		RecentReleases:   recentReleases,
		LatestUpdate:     latestStr,
		DailyStats:       dailyStats,
		ChannelStats:     channelStats,
		ReleaseTypeStats: releaseTypeStats,
	}, nil
}
