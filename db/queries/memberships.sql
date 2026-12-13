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

-- Everyone who has ever been a member of a campaign: active members first,
-- chairs before leads, then by name. "active" needs both the campaign
-- membership and the organization membership to be in force.
-- name: ListCampaignMembers :many
SELECT cm.user_id,
       u.display_name,
       u.email,
       cm.role,
       cm.joined_at,
       cm.deactivated_at,
       (cm.deactivated_at IS NULL AND om.deactivated_at IS NULL)::boolean AS active
FROM campaign_members cm
JOIN users u ON u.id = cm.user_id
JOIN organization_members om
  ON om.organization_id = cm.organization_id AND om.user_id = cm.user_id
WHERE cm.campaign_id = $1
ORDER BY active DESC, cm.role, lower(u.display_name), cm.user_id;

-- The sender addresses registered to a campaign's members.
-- name: ListCampaignMemberAliases :many
SELECT a.id, a.user_id, a.address
FROM email_aliases a
JOIN campaign_members cm
  ON cm.organization_id = a.organization_id AND cm.user_id = a.user_id
WHERE cm.campaign_id = $1
ORDER BY a.address;

-- Locks one membership, together with whether the person is still active in
-- the organization, so a change is decided on what is true right now.
-- name: LockCampaignMember :one
SELECT cm.role,
       cm.deactivated_at,
       (om.deactivated_at IS NULL)::boolean AS organization_active
FROM campaign_members cm
JOIN organization_members om
  ON om.organization_id = cm.organization_id AND om.user_id = cm.user_id
WHERE cm.campaign_id = $1 AND cm.user_id = $2
FOR UPDATE OF cm;

-- name: UpdateCampaignMember :exec
UPDATE campaign_members
SET role = $3, deactivated_at = $4
WHERE campaign_id = $1 AND user_id = $2;
