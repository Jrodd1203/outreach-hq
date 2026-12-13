-- name: CreateOrganization :one
INSERT INTO organizations (name)
VALUES ($1)
RETURNING *;

-- A deployment has one organization (see P-07).
-- name: GetFirstOrganization :one
SELECT * FROM organizations
ORDER BY created_at
LIMIT 1;

-- name: CountActiveAdmins :one
SELECT count(*) FROM organization_members
WHERE organization_id = $1
  AND is_admin
  AND deactivated_at IS NULL;

-- name: GetOrganizationMember :one
SELECT * FROM organization_members
WHERE organization_id = $1 AND user_id = $2;

-- name: CreateOrganizationMember :exec
INSERT INTO organization_members (organization_id, user_id, is_admin)
VALUES ($1, $2, $3);

-- name: GrantOrganizationAdmin :exec
UPDATE organization_members
SET is_admin = true
WHERE organization_id = $1 AND user_id = $2;

-- Serializes bootstrap attempts so two concurrent runs cannot both create an
-- organization. The lock is released when the transaction ends.
-- name: LockBootstrap :exec
SELECT pg_advisory_xact_lock(7272740010);
