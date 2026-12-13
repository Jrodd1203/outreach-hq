-- A deployment has one organization (see P-07), so a user has at most one
-- active organization membership. LIMIT 1 keeps the query total if that changes.
-- name: GetActiveOrganizationMembership :one
SELECT o.id, o.name, m.is_admin
FROM organization_members m
JOIN organizations o ON o.id = m.organization_id
WHERE m.user_id = $1
  AND m.deactivated_at IS NULL
ORDER BY m.created_at
LIMIT 1;

-- Campaigns the user currently belongs to. Deactivating either the campaign
-- membership or the organization membership removes the campaign from the list.
-- name: ListActiveCampaignMemberships :many
SELECT c.id,
       c.name,
       cm.role,
       (c.archived_at IS NOT NULL)::boolean AS archived
FROM campaign_members cm
JOIN campaigns c ON c.id = cm.campaign_id
JOIN organization_members om
  ON om.organization_id = cm.organization_id AND om.user_id = cm.user_id
WHERE cm.user_id = $1
  AND cm.deactivated_at IS NULL
  AND om.deactivated_at IS NULL
ORDER BY c.starts_on DESC, c.name;

-- name: GetCampaignMember :one
SELECT * FROM campaign_members
WHERE campaign_id = $1 AND user_id = $2;

-- name: CreateCampaignMember :exec
INSERT INTO campaign_members (campaign_id, organization_id, user_id, role)
VALUES ($1, $2, $3, $4);
