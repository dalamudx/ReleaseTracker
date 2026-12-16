-- migrate:up
ALTER TABLE executors RENAME COLUMN runtime_type TO deployment_environment_type;
UPDATE deployment_observations
SET executor_config = json_remove(json_set(executor_config, '$.deployment_environment_type',
    json_extract(executor_config, '$.runtime_type')), '$.runtime_type')
WHERE json_type(executor_config, '$.runtime_type') IS NOT NULL;
UPDATE executor_notification_intents
SET payload = json_remove(json_set(payload, '$.deployment_environment_type',
    json_extract(payload, '$.runtime_type')), '$.runtime_type')
WHERE json_type(payload, '$.runtime_type') IS NOT NULL;
UPDATE executor_notification_outbox
SET payload = json_remove(json_set(payload, '$.deployment_environment_type',
    json_extract(payload, '$.runtime_type')), '$.runtime_type')
WHERE json_type(payload, '$.runtime_type') IS NOT NULL;
UPDATE deployment_admission_notification_outbox
SET payload = json_remove(json_set(payload, '$.deployment_environment_type',
    json_extract(payload, '$.runtime_type')), '$.runtime_type')
WHERE json_type(payload, '$.runtime_type') IS NOT NULL;

-- migrate:down
ALTER TABLE executors RENAME COLUMN deployment_environment_type TO runtime_type;
UPDATE deployment_observations
SET executor_config = json_remove(json_set(executor_config, '$.runtime_type',
    json_extract(executor_config, '$.deployment_environment_type')), '$.deployment_environment_type')
WHERE json_type(executor_config, '$.deployment_environment_type') IS NOT NULL;
UPDATE executor_notification_intents
SET payload = json_remove(json_set(payload, '$.runtime_type',
    json_extract(payload, '$.deployment_environment_type')), '$.deployment_environment_type')
WHERE json_type(payload, '$.deployment_environment_type') IS NOT NULL;
UPDATE executor_notification_outbox
SET payload = json_remove(json_set(payload, '$.runtime_type',
    json_extract(payload, '$.deployment_environment_type')), '$.deployment_environment_type')
WHERE json_type(payload, '$.deployment_environment_type') IS NOT NULL;
UPDATE deployment_admission_notification_outbox
SET payload = json_remove(json_set(payload, '$.runtime_type',
    json_extract(payload, '$.deployment_environment_type')), '$.deployment_environment_type')
WHERE json_type(payload, '$.deployment_environment_type') IS NOT NULL;
