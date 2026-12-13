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
