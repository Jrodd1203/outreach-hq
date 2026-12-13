-- The audit log is append-only: this is the only statement that writes to it.
-- name: InsertAuditLog :exec
INSERT INTO audit_logs (
    organization_id, campaign_id, actor_user_id, action, entity_type, entity_id, detail
)
VALUES ($1, $2, $3, $4, $5, $6, $7);

-- Audit entries for an organization, newest first, optionally narrowed to one
-- campaign, one action, or one actor. Pagination is by id: pass the id of the
-- last entry of the previous page as before_id.
-- name: ListAuditLogs :many
SELECT a.id,
       a.campaign_id,
       a.actor_user_id,
       actor.display_name AS actor_name,
       a.action,
       a.entity_type,
       a.entity_id,
       a.detail,
       a.created_at
FROM audit_logs a
LEFT JOIN users actor ON actor.id = a.actor_user_id
WHERE a.organization_id = sqlc.arg(organization_id)
  AND (sqlc.narg(campaign_id)::uuid IS NULL OR a.campaign_id = sqlc.narg(campaign_id))
  AND (sqlc.narg(action)::text IS NULL OR a.action = sqlc.narg(action))
  AND (sqlc.narg(actor_user_id)::uuid IS NULL OR a.actor_user_id = sqlc.narg(actor_user_id))
  AND (sqlc.narg(before_id)::bigint IS NULL OR a.id < sqlc.narg(before_id))
ORDER BY a.id DESC
LIMIT sqlc.arg(row_limit);
