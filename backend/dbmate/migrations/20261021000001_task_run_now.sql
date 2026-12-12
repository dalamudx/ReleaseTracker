-- migrate:up
ALTER TABLE tasks ADD COLUMN run_now_requested_at REAL;
ALTER TABLE tasks ADD COLUMN run_now_requested_by TEXT;

-- Older approvals cleared the wait reason while scheduling the next window.
UPDATE tasks SET error_code='maintenance_window'
WHERE kind='deploy' AND state='queued' AND attempts=0 AND approval_pending=0
  AND error_code IS NULL AND due_at>unixepoch('now','subsec') AND json_type(payload,'$.manual')='false'
  AND EXISTS (SELECT 1 FROM deployment_plans p JOIN executors e ON e.id=p.executor_id
              WHERE p.task_id=tasks.id AND p.state='approved' AND e.update_mode='maintenance_window');

-- migrate:down
ALTER TABLE tasks DROP COLUMN run_now_requested_by;
ALTER TABLE tasks DROP COLUMN run_now_requested_at;
