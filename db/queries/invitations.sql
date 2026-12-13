-- name: CreateInvitation :one
INSERT INTO invitations (
    organization_id, campaign_id, campaign_role, grants_admin,
    email, token_hash, invited_by, expires_at
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
RETURNING *;

-- What the acceptance screen shows. An invitation that has been accepted or
-- revoked, or has expired, is not returned: all three look like "not found".
-- name: GetUsableInvitationPreview :one
SELECT i.campaign_role,
       i.grants_admin,
       i.expires_at,
       o.name AS organization_name,
       c.name AS campaign_name
FROM invitations i
JOIN organizations o ON o.id = i.organization_id
LEFT JOIN campaigns c ON c.id = i.campaign_id
WHERE i.token_hash = $1
  AND i.accepted_at IS NULL
  AND i.revoked_at IS NULL
  AND i.expires_at > now();

-- Locks the row so the same invitation cannot be accepted twice at once.
-- name: LockUsableInvitation :one
SELECT * FROM invitations
WHERE token_hash = $1
  AND accepted_at IS NULL
  AND revoked_at IS NULL
  AND expires_at > now()
FOR UPDATE;

-- name: MarkInvitationAccepted :exec
UPDATE invitations
SET accepted_at = now(), accepted_by = $2
WHERE id = $1;

-- Bootstrap invitations are the organization-level admin invitations that
-- nobody inside the application sent. Issuing a new one cancels the old ones,
-- so a lost or leaked link stops working.
-- name: RevokePendingBootstrapInvitations :execrows
UPDATE invitations
SET revoked_at = now()
WHERE organization_id = $1
  AND campaign_id IS NULL
  AND invited_by IS NULL
  AND accepted_at IS NULL
  AND revoked_at IS NULL;

-- A campaign's invitations, newest first, each with its current status.
-- The status is worked out here so that "expired" uses the database's clock,
-- the same one that decides whether an invitation can be accepted.
-- name: ListCampaignInvitations :many
SELECT i.id,
       i.email,
       i.campaign_role,
       i.created_at,
       i.expires_at,
       i.accepted_at,
       inviter.display_name AS invited_by_name,
       (CASE
            WHEN i.accepted_at IS NOT NULL THEN 'accepted'
            WHEN i.revoked_at IS NOT NULL THEN 'revoked'
            WHEN i.expires_at <= now() THEN 'expired'
            ELSE 'pending'
        END)::text AS status
FROM invitations i
LEFT JOIN users inviter ON inviter.id = i.invited_by
WHERE i.campaign_id = $1
ORDER BY i.created_at DESC, i.id;

-- Scoped to the campaign: an invitation ID from another campaign finds nothing.
-- name: LockCampaignInvitation :one
SELECT * FROM invitations
WHERE id = $1 AND campaign_id = $2
FOR UPDATE;

-- name: RevokeInvitation :exec
UPDATE invitations
SET revoked_at = now()
WHERE id = $1 AND revoked_at IS NULL;

-- Invitations to the organization itself, as opposed to a campaign: the
-- bootstrap invitation and any admin invitations. Newest first.
-- name: ListOrganizationInvitations :many
SELECT i.id,
       i.email,
       i.grants_admin,
       i.created_at,
       i.expires_at,
       i.accepted_at,
       inviter.display_name AS invited_by_name,
       (CASE
            WHEN i.accepted_at IS NOT NULL THEN 'accepted'
            WHEN i.revoked_at IS NOT NULL THEN 'revoked'
            WHEN i.expires_at <= now() THEN 'expired'
            ELSE 'pending'
        END)::text AS status
FROM invitations i
LEFT JOIN users inviter ON inviter.id = i.invited_by
WHERE i.organization_id = $1
  AND i.campaign_id IS NULL
ORDER BY i.created_at DESC, i.id;

-- Scoped to organization-level invitations: a campaign invitation's ID finds nothing.
-- name: LockOrganizationInvitation :one
SELECT * FROM invitations
WHERE id = $1 AND organization_id = $2 AND campaign_id IS NULL
FOR UPDATE;
