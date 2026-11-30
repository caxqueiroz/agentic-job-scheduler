-- name: BeatComponent :exec
-- Upserts the beat of this replica. In the same statement it deletes the
-- rows of the component that are over a day older than the beat; they come
-- from dead replicas.
WITH pruned AS (
    DELETE FROM component_heartbeats
    WHERE component_heartbeats.component = @component
      AND component_heartbeats.replica_id <> @replica_id
      AND component_heartbeats.last_ok_at < sqlc.arg(last_ok_at)::timestamptz - interval '1 day'
)
INSERT INTO component_heartbeats (component, replica_id, interval_ms, last_ok_at)
VALUES (@component, @replica_id, @interval_ms, @last_ok_at)
ON CONFLICT (component, replica_id) DO UPDATE
SET interval_ms = EXCLUDED.interval_ms, last_ok_at = EXCLUDED.last_ok_at;

-- name: ListComponentHeartbeats :many
SELECT DISTINCT ON (component) component, last_ok_at, interval_ms
FROM component_heartbeats
ORDER BY component, last_ok_at DESC;
