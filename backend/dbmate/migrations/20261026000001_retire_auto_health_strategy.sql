-- migrate:up
-- 'none' disables the supplemental probe, not native readiness. Make the
-- switch explicit before retiring profiles that previously implied it.
UPDATE executors
SET health_check = json_set(json_insert(health_check, '$.readiness_enabled', json('true')),
    '$.strategy', 'none', '$.use_default_strategy', json('false'))
WHERE json_extract(health_check, '$.strategy') = 'auto'
   OR (coalesce(json_extract(health_check, '$.strategy'), 'none') = 'none'
       AND json_extract(health_check, '$.use_default_strategy') = 1);

-- Pending writes freeze the profile. Queue deduplication compares sorted JSON
-- bytes, so preserve spacing when the edit changes only the intended fields.
WITH pending AS (
    SELECT id,
        replace(replace(payload, '"strategy": "auto"', '"strategy": "none"'),
            '"use_default_strategy": true', '"use_default_strategy": false') AS spaced,
        json_set(json_insert(payload, '$.health_check.readiness_enabled', json('true')),
            '$.health_check.strategy', 'none', '$.health_check.use_default_strategy', json('false')) AS updated
    FROM tasks
    WHERE kind IN ('deploy', 'recover')
      AND state NOT IN ('succeeded', 'failed', 'cancelled', 'skipped', 'superseded', 'no_change')
      AND (json_extract(payload, '$.health_check.strategy') = 'auto'
           OR (coalesce(json_extract(payload, '$.health_check.strategy'), 'none') = 'none'
               AND json_extract(payload, '$.health_check.use_default_strategy') = 1))
)
UPDATE tasks SET payload = CASE WHEN json(spaced) = updated THEN spaced ELSE updated END
FROM pending WHERE tasks.id = pending.id;

-- Completed and blocked observations are reused by inspections and rechecks.
UPDATE deployment_observations
SET executor_config = json_set(json_insert(executor_config, '$.health_check.readiness_enabled', json('true')),
    '$.health_check.strategy', 'none', '$.health_check.use_default_strategy', json('false'))
WHERE json_extract(executor_config, '$.health_check.strategy') = 'auto'
   OR (coalesce(json_extract(executor_config, '$.health_check.strategy'), 'none') = 'none'
       AND json_extract(executor_config, '$.health_check.use_default_strategy') = 1);

-- migrate:down
-- Earlier versions support native-only readiness. Do not re-enable inferred probes.
