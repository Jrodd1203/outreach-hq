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

-- Everyone in an organization: active members first, admins before others,
-- then by name.
-- name: ListOrganizationMembers :many
SELECT om.user_id,
       u.display_name,
       u.email,
       om.is_admin,
       om.created_at,
       om.deactivated_at
FROM organization_members om
JOIN users u ON u.id = om.user_id
WHERE om.organization_id = $1
ORDER BY (om.deactivated_at IS NULL) DESC, om.is_admin DESC, lower(u.display_name), om.user_id;

-- Locks every active admin of an organization, in a fixed order. Any change
-- that could reduce the number of admins takes this lock first, so two such
-- changes cannot both see "there is another admin" and remove the last two.
-- name: LockActiveAdmins :many
SELECT user_id FROM organization_members
WHERE organization_id = $1
  AND is_admin
  AND deactivated_at IS NULL
ORDER BY user_id
FOR UPDATE;

-- name: LockOrganizationMember :one
SELECT * FROM organization_members
WHERE organization_id = $1 AND user_id = $2
FOR UPDATE;

-- name: UpdateOrganizationMember :exec
UPDATE organization_members
SET is_admin = $3, deactivated_at = $4
WHERE organization_id = $1 AND user_id = $2;

-- name: GetOrganization :one
SELECT * FROM organizations
WHERE id = $1;

-- name: LockOrganization :one
SELECT * FROM organizations
WHERE id = $1
FOR UPDATE;

-- name: UpdateOrganization :one
UPDATE organizations
SET name = $2, internal_domains = $3
WHERE id = $1
RETURNING *;
