-- The audit log is append-only: this is the only statement that writes to it.
-- name: InsertAuditLog :exec
INSERT INTO audit_logs (
    organization_id, campaign_id, actor_user_id, action, entity_type, entity_id, detail
)
VALUES ($1, $2, $3, $4, $5, $6, $7);
