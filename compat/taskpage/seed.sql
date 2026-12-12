PRAGMA foreign_keys=ON;
WITH RECURSIVE series(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM series WHERE n<12)
INSERT INTO tasks(kind,resource_key,dedupe_key,target_label,payload,state,max_retries,attempts,due_at,created_at,updated_at,owner,message,result)
SELECT 'fetch','tracker:private-fixture-marker','private-fixture-marker:'||n,'Preview item '||n,
       '{"tracker_id":1,"tracker_name":"synthetic","source_ids":[1],"private":"private-fixture-marker"}',
       CASE n%3 WHEN 0 THEN 'succeeded' WHEN 1 THEN 'queued' ELSE 'failed' END,3,0,101+n,100,101+n,NULL,
       CASE WHEN n=6 THEN '100%' END,CASE WHEN n=6 THEN '{"observed":true}' END FROM series;
-- The stored outcome of a registry 401 is a task failure, never a local HTTP 401.
UPDATE tasks SET error_code='registry_authentication_failed' WHERE target_label='Preview item 11';
