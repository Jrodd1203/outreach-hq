-- Everything the classification rules look at, and the writes that store
-- their decisions. See docs/ARCHITECTURE.md section 6.1.

-- Every message of a campaign, with the decision stored for it so far.
-- name: ListMessagesForClassification :many
SELECT id, thread_id, sent_at, from_address, subject, auto_generated, delivery_report,
       attributed_user_id, attribution_source,
       classification, classification_source, classification_rule, review_reason
FROM email_messages
WHERE campaign_id = $1;

-- name: ListRecipientsForClassification :many
SELECT r.message_id, r.address, r.kind, r.is_internal
FROM message_recipients r
JOIN email_messages m ON m.id = r.message_id
WHERE m.campaign_id = $1;

-- Every address registered in the campaign's organization, and whether its
-- owner is a member of this campaign. Deactivated members count: their
-- history is still theirs.
-- name: ListAliasesForClassification :many
SELECT a.address, a.user_id, (cm.user_id IS NOT NULL)::boolean AS campaign_member
FROM campaigns c
JOIN email_aliases a ON a.organization_id = c.organization_id
LEFT JOIN campaign_members cm ON cm.campaign_id = c.id AND cm.user_id = a.user_id
WHERE c.id = $1;

-- The addresses of every mailbox the campaign's organization has connected,
-- including disconnected ones: mail already copied to them is still internal.
-- name: ListMailboxAddressesForClassification :many
SELECT DISTINCT mc.account_email
FROM campaigns c
JOIN mailbox_connections mc ON mc.organization_id = c.organization_id
WHERE c.id = $1;

-- Stores the rules' decisions for many messages at once. The arrays are
-- parallel: one element per message. An absent member is the nil UUID and an
-- absent review reason is the empty string, because an array parameter cannot
-- carry NULLs here.
-- name: ApplyClassifications :execrows
UPDATE email_messages m
SET classification = d.classification,
    classification_rule = d.classification_rule,
    attributed_user_id = NULLIF(d.attributed_user_id, '00000000-0000-0000-0000-000000000000'::uuid),
    review_reason = NULLIF(d.review_reason, ''),
    updated_at = now()
FROM (
    SELECT unnest(sqlc.arg(ids)::uuid[]) AS id,
           unnest(sqlc.arg(classifications)::text[]) AS classification,
           unnest(sqlc.arg(classification_rules)::text[]) AS classification_rule,
           unnest(sqlc.arg(attributed_user_ids)::uuid[]) AS attributed_user_id,
           unnest(sqlc.arg(review_reasons)::text[]) AS review_reason
) d
WHERE m.id = d.id
  AND m.campaign_id = sqlc.arg(campaign_id);

-- Stores which recipients are internal, for many recipients at once. The
-- arrays are parallel: one element per recipient.
-- name: SetRecipientsInternal :execrows
UPDATE message_recipients r
SET is_internal = d.is_internal
FROM (
    SELECT unnest(sqlc.arg(message_ids)::uuid[]) AS message_id,
           unnest(sqlc.arg(addresses)::text[]) AS address,
           unnest(sqlc.arg(internal)::boolean[]) AS is_internal
) d
JOIN email_messages m ON m.id = d.message_id
WHERE r.message_id = d.message_id
  AND r.address = d.address
  AND m.campaign_id = sqlc.arg(campaign_id);
