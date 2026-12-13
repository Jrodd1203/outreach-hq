-- name: CreateCampaign :one
INSERT INTO campaigns (
    organization_id, name, timezone, starts_on, ends_on, event_starts_on, event_ends_on
)
VALUES ($1, $2, $3, $4, $5, $6, $7)
RETURNING *;

-- Callers must have established access to the campaign first; see GetCampaignAccess.
-- name: GetCampaign :one
SELECT * FROM campaigns
WHERE id = $1;

-- Every campaign in an organization. Only for organization admins.
-- name: ListOrganizationCampaigns :many
SELECT * FROM campaigns
WHERE organization_id = $1
ORDER BY starts_on DESC, name;

-- The campaigns a user is an active member of, with their role in each.
-- name: ListMemberCampaigns :many
SELECT sqlc.embed(c), cm.role
FROM campaign_members cm
JOIN campaigns c ON c.id = cm.campaign_id
JOIN organization_members om
  ON om.organization_id = cm.organization_id AND om.user_id = cm.user_id
WHERE cm.user_id = $1
  AND cm.deactivated_at IS NULL
  AND om.deactivated_at IS NULL
ORDER BY c.starts_on DESC, c.name;

-- Everything needed to decide what a user may do in a campaign, in one read.
-- No row means the campaign does not exist. A row is not access by itself:
-- the caller needs an active organization membership, and then either admin
-- rights or an active campaign membership.
-- name: GetCampaignAccess :one
SELECT c.organization_id,
       (om.user_id IS NOT NULL)::boolean AS organization_member,
       COALESCE(om.is_admin, false)::boolean AS organization_admin,
       cm.role AS campaign_role
FROM campaigns c
LEFT JOIN organization_members om
  ON om.organization_id = c.organization_id
 AND om.user_id = sqlc.arg(user_id)
 AND om.deactivated_at IS NULL
LEFT JOIN campaign_members cm
  ON cm.campaign_id = c.id
 AND cm.user_id = sqlc.arg(user_id)
 AND cm.deactivated_at IS NULL
WHERE c.id = sqlc.arg(campaign_id);

-- name: LockCampaign :one
SELECT * FROM campaigns
WHERE id = $1
FOR UPDATE;

-- Replaces every setting of a campaign. A NULL date clears it.
-- name: UpdateCampaignSettings :one
UPDATE campaigns
SET name = $2,
    timezone = $3,
    starts_on = $4,
    ends_on = $5,
    event_starts_on = $6,
    event_ends_on = $7
WHERE id = $1
RETURNING *;
