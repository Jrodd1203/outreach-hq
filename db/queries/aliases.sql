-- Registers an address for a member unless someone in the organization already
-- has it. Returns the number of rows inserted: 0 means the address was taken.
-- name: AddEmailAliasIfFree :execrows
INSERT INTO email_aliases (organization_id, user_id, address, created_by)
VALUES ($1, $2, $3, $4)
ON CONFLICT (organization_id, address) DO NOTHING;

-- Who, if anyone, an address is registered to within an organization.
-- name: GetEmailAliasOwner :one
SELECT user_id FROM email_aliases
WHERE organization_id = $1 AND address = $2;

-- name: CreateEmailAlias :one
INSERT INTO email_aliases (organization_id, user_id, address, created_by)
VALUES ($1, $2, $3, $4)
RETURNING *;

-- Removes one alias, but only if it belongs to the named member of the named
-- organization. Returns the address so the removal can be audited.
-- name: DeleteEmailAlias :one
DELETE FROM email_aliases
WHERE id = $1 AND organization_id = $2 AND user_id = $3
RETURNING address;
