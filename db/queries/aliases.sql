-- Registers an address for a member unless someone in the organization already
-- has it. Returns the number of rows inserted: 0 means the address was taken.
-- name: AddEmailAliasIfFree :execrows
INSERT INTO email_aliases (organization_id, user_id, address, created_by)
VALUES ($1, $2, $3, $4)
ON CONFLICT (organization_id, address) DO NOTHING;
