-- migrate:up
-- Measured candidate indexes (M4 5.11):
-- 1) Partial expression index for per-executor deploy/recover task lookups ordered by id DESC.
CREATE INDEX IF NOT EXISTS idx_tasks_kind_executor_id
ON tasks(kind, json_extract(payload, '$.executor_id'), id DESC)
WHERE json_extract(payload, '$.executor_id') IS NOT NULL;

-- 2) Partial index for unexpanded deployment admission event polling.
CREATE INDEX IF NOT EXISTS idx_deployment_admission_events_unexpanded
ON deployment_admission_events(id, due_at)
WHERE expanded_at IS NULL;

-- migrate:down
DROP INDEX IF EXISTS idx_deployment_admission_events_unexpanded;
DROP INDEX IF EXISTS idx_tasks_kind_executor_id;
