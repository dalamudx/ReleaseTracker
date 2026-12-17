package sqlite

import (
	"context"
	"time"
)

// TaskErrorCounts returns only the legacy task_errors_24h gauge's bounded (kind, code) keys.
// Group before reading rows so an arbitrary number of private codes cannot grow Go memory.
func (p *Preview) TaskErrorCounts(ctx context.Context, now time.Time) (map[[2]string]int64, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT t.kind,CASE a.error_code
 WHEN 'upstream_connection_failed' THEN 'upstream_unreachable'
 WHEN 'upstream_unreachable' THEN 'upstream_unreachable'
 WHEN 'security_validation_failed' THEN 'security_validation_failed'
 WHEN 'outbound_address_rejected' THEN 'security_validation_failed'
 WHEN 'upstream_tls_failed' THEN 'upstream_tls_failed'
 WHEN 'upstream_timeout' THEN 'upstream_timeout'
 ELSE 'other' END, count(*)
 FROM task_attempts a JOIN tasks t ON t.id=a.task_id WHERE t.kind IN ('fetch','deploy','recover') AND a.finished_at>=? AND a.error_code IS NOT NULL GROUP BY 1,2`, float64(now.Add(-24*time.Hour).UnixMicro())/1e6)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[[2]string]int64{}
	for rows.Next() {
		var key [2]string
		var n int64
		if err = rows.Scan(&key[0], &key[1], &n); err != nil {
			return nil, err
		}
		counts[key] = n
	}
	return counts, rows.Err()
}
