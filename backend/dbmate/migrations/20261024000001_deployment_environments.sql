-- migrate:up
ALTER TABLE runtime_connections RENAME TO deployment_environments;
ALTER TABLE executors RENAME COLUMN runtime_connection_id TO deployment_environment_id;
DROP INDEX idx_executors_runtime_connection_id;
CREATE INDEX idx_executors_deployment_environment_id ON executors(deployment_environment_id);
UPDATE deployment_observations
SET executor_config = json_remove(json_set(executor_config, '$.deployment_environment_id',
    json_extract(executor_config, '$.runtime_connection_id')), '$.runtime_connection_id')
WHERE json_type(executor_config, '$.runtime_connection_id') IS NOT NULL;

-- migrate:down
ALTER TABLE deployment_environments RENAME TO runtime_connections;
ALTER TABLE executors RENAME COLUMN deployment_environment_id TO runtime_connection_id;
DROP INDEX idx_executors_deployment_environment_id;
CREATE INDEX idx_executors_runtime_connection_id ON executors(runtime_connection_id);
UPDATE deployment_observations
SET executor_config = json_remove(json_set(executor_config, '$.runtime_connection_id',
    json_extract(executor_config, '$.deployment_environment_id')), '$.deployment_environment_id')
WHERE json_type(executor_config, '$.deployment_environment_id') IS NOT NULL;
