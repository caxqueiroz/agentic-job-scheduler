-- name: ClaimUnclassifiedFailedRuns :many
-- Background classifier only: one namespace's failed runs with no stored
-- cause, newest settled first (settled_at is finished_at, or created_at when
-- a failed run has none), settled after @after_at and strictly before the
-- keyset (@before_at, @before_id). The classifier drains old runs by moving
-- the keyset down, then reads only recent ones with @after_at. "No bound" is
-- a far-future keyset or a zero @after_at, never an OR, so every bound stays
-- an index condition on runs_failed_settled_idx. Run inside a transaction:
-- the row locks keep API replicas from classifying the same run, and NO KEY
-- UPDATE still lets other tables insert rows that reference the run
-- (retries, alerts, summaries). A run that finished in the last 10 seconds
-- waits, so task rows the orchestrator indexes late land before it is
-- classified.
SELECT r.namespace_id, r.id, COALESCE(r.finished_at, r.created_at)::timestamptz AS settled_at
FROM runs r
WHERE r.namespace_id = @namespace_id
  AND r.status = 'failed'
  AND COALESCE(r.finished_at, r.created_at) < now() - interval '10 seconds'
  AND COALESCE(r.finished_at, r.created_at) > @after_at::timestamptz
  AND (COALESCE(r.finished_at, r.created_at), r.id) < (@before_at::timestamptz, @before_id::uuid)
  AND NOT EXISTS (
      SELECT 1 FROM run_failure_classes c
      WHERE c.namespace_id = r.namespace_id AND c.run_id = r.id)
ORDER BY COALESCE(r.finished_at, r.created_at) DESC, r.id DESC
LIMIT @row_limit
FOR NO KEY UPDATE OF r SKIP LOCKED;

-- name: InsertFailureClass :execrows
INSERT INTO run_failure_classes (namespace_id, run_id, failure_class, task_id)
VALUES (@namespace_id, @run_id, @failure_class, @task_id)
ON CONFLICT DO NOTHING;
