package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"github.com/dalamudx/ReleaseTracker/backend/domain/tasklist"
)

// Read the row and all three related collections from the same SQLite snapshot.
func (p *Preview) TaskDetail(ctx context.Context, id int64) (*tasklist.Detail, error) {
	tx, err := p.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	columns, args := p.taskColumns([]any{id})
	item, err := scanPublicTask(tx.QueryRowContext(ctx, `SELECT `+columns+` FROM tasks WHERE id=?`, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := tasklist.Detail{Item: item, Blockers: []byte("[]")}
	var attempts, triggers string
	err = tx.QueryRowContext(ctx, `SELECT json_group_array(json_object('id',id,'task_id',task_id,'attempt',attempt,'started_at',started_at,'finished_at',finished_at,'state',state,'error_code',error_code,'message',message,'result',json(nullif(result,''))) ORDER BY attempt) FROM task_attempts WHERE task_id=?`, id).Scan(&attempts)
	if err != nil {
		return nil, err
	}
	out.AttemptHistory = []byte(attempts)
	err = tx.QueryRowContext(ctx, `SELECT json_group_array(json_object('trigger_mode',trigger_mode,'created_at',created_at) ORDER BY id) FROM task_triggers WHERE task_id=?`, id).Scan(&triggers)
	if err != nil {
		return nil, err
	}
	out.Triggers = []byte(triggers)
	if item.Kind != "fetch" && (item.State == "queued" || item.State == "awaiting_approval" || item.State == "retry_wait") {
		var blockers string
		err = tx.QueryRowContext(ctx, `SELECT json_group_array(json_object('task_id',id,'target_label',target_label,'reason',reason) ORDER BY id) FROM (
 SELECT active.id,active.target_label,CASE WHEN o.state IN ('waiting','finalizing','blocked') THEN 'readiness' ELSE 'mutation' END reason
 FROM tasks t JOIN tasks active ON active.id!=t.id LEFT JOIN deployment_observations o ON o.task_id=active.id
 WHERE t.id=? AND active.kind IN ('deploy','recover') AND (
 ((active.state='running' AND active.owner IS NOT NULL OR active.state='needs_attention' AND t.kind='deploy' AND COALESCE(json_extract(active.result,'$.mutation_started'),active.attempts>0)=1) AND `+conflict+`) OR
 ((o.state IN ('waiting','finalizing') OR o.state='blocked' AND active.state='needs_attention' AND t.kind='deploy') AND
 (o.executor_id=json_extract(t.payload,'$.executor_id') OR EXISTS(SELECT 1 FROM (SELECT 'deployment-mutations:'||o.resource_scope a,t.resource_key b) WHERE `+scopeConflict+`))))
 ORDER BY active.id LIMIT 20)`, id).Scan(&blockers)
		if err != nil {
			return nil, err
		}
		out.Blockers = []byte(blockers)
	}
	return &out, nil
}
