-- A merged row must reach a visible root belonging to the same tracker.
WITH RECURSIVE rooted(id, tracker) AS (
    SELECT child.id, child.aggregate_tracker_id
    FROM tracker_release_history child JOIN tracker_release_history parent
      ON parent.id = child.merged_into_tracker_release_history_id
     AND parent.aggregate_tracker_id = child.aggregate_tracker_id
    WHERE child.merged_into_tracker_release_history_id IS NOT NULL
      AND parent.merged_into_tracker_release_history_id IS NULL
    UNION ALL
    SELECT child.id, rooted.tracker
    FROM rooted JOIN tracker_release_history child
      ON child.merged_into_tracker_release_history_id = rooted.id
     AND child.aggregate_tracker_id = rooted.tracker
)
SELECT id, aggregate_tracker_id, merged_into_tracker_release_history_id
FROM tracker_release_history
WHERE merged_into_tracker_release_history_id IS NOT NULL
  AND id NOT IN (SELECT id FROM rooted)
