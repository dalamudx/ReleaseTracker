package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/dalamudx/ReleaseTracker/backend/domain/discovery"
)

type trackerSourceCheck struct {
	SourceID  int64                    `json:"source_id"`
	LastCheck string                   `json:"last_check"`
	Error     string                   `json:"error,omitempty"`
	TaskID    int64                    `json:"task_id,omitempty"`
	Upstream  *discovery.UpstreamError `json:"upstream,omitempty"`
}

type activeTrackerCheck struct {
	TaskID    int64   `json:"task_id"`
	State     string  `json:"state"`
	SourceIDs []int64 `json:"source_ids"`
	Error     string  `json:"error,omitempty"`
}

func trackerChecks(ctx context.Context, tx *sql.Tx, id int64, status fields) error {
	resource := fmt.Sprintf("tracker:%d", id)
	// A scoped fetch can leave other sources untouched. Match failures by run ID, never by name or time.
	rows, err := tx.QueryContext(ctx, `SELECT s.id,r.finished_at,r.status,t.id,t.cleared_at IS NULL,
		(SELECT f.value FROM json_each(t.result,'$.source_failures') f WHERE json_extract(f.value,'$.source_id')=s.id)
		FROM aggregate_tracker_sources s
		JOIN source_fetch_runs r ON r.id=(SELECT max(id) FROM source_fetch_runs WHERE tracker_source_id=s.id AND status IN ('success','failed') AND finished_at IS NOT NULL)
		LEFT JOIN tasks t ON t.id=CASE WHEN r.status='failed' THEN (
			SELECT id FROM tasks WHERE resource_key=? AND kind='fetch' AND json_valid(result)
			AND json_extract(result,'$.source_fetch_run_ids."'||s.id||'"')=r.id ORDER BY id DESC LIMIT 1) END
		WHERE s.aggregate_tracker_id=? ORDER BY s.source_rank,s.id`, resource, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	var checks []trackerSourceCheck
	for rows.Next() {
		var c trackerSourceCheck
		var state string
		var taskID *int64
		var visible bool
		var raw []byte
		if err = rows.Scan(&c.SourceID, &c.LastCheck, &state, &taskID, &visible, &raw); err != nil {
			return err
		}
		if state == "failed" {
			c.Error = "fetch_failed"
			var failure struct {
				Code     string
				Upstream *discovery.UpstreamError
			}
			if json.Unmarshal(raw, &failure) == nil && fetchCode.MatchString(failure.Code) {
				c.Error, c.Upstream = failure.Code, failure.Upstream.Public()
			}
			if visible && taskID != nil {
				c.TaskID = *taskID
			}
		}
		checks = append(checks, c)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	if len(checks) > 0 {
		status["source_checks"] = checks
	}
	rows, err = tx.QueryContext(ctx, `SELECT id,state,json_extract(payload,'$.source_ids'),error_code FROM tasks
		WHERE resource_key=? AND kind='fetch' AND cleared_at IS NULL AND state IN ('queued','running','retry_wait')
		ORDER BY CASE state WHEN 'running' THEN 0 WHEN 'retry_wait' THEN 1 ELSE 2 END,id`, resource)
	if err != nil {
		return err
	}
	defer rows.Close()
	var active []activeTrackerCheck
	for rows.Next() {
		var a activeTrackerCheck
		var ids []byte
		var code *string
		if err = rows.Scan(&a.TaskID, &a.State, &ids, &code); err != nil {
			return err
		}
		if len(ids) > 0 {
			if err = json.Unmarshal(ids, &a.SourceIDs); err != nil {
				return err
			}
		}
		if a.State == "retry_wait" && code != nil && fetchCode.MatchString(*code) {
			a.Error = *code
		}
		active = append(active, a)
	}
	if len(active) > 0 {
		status["active_checks"] = active
	}
	return rows.Err()
}
