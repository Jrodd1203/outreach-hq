-- Stores a message unless the campaign already has one with the same dedupe
-- key. Returns no row when it already exists; the caller then looks it up.
-- name: InsertMessage :one
INSERT INTO email_messages (
    campaign_id, thread_id, origin, dedupe_key, internet_message_id, in_reply_to,
    reference_ids, subject, sent_at, from_address, from_name, auto_generated, delivery_report
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
ON CONFLICT (campaign_id, dedupe_key) DO NOTHING
RETURNING id;

-- name: GetMessageIDByDedupeKey :one
SELECT id FROM email_messages
WHERE campaign_id = $1 AND dedupe_key = $2;

-- Threads of the messages this one answers: those whose Message-ID it names.
-- name: FindThreadsOfMessageIDs :many
SELECT DISTINCT thread_id FROM email_messages
WHERE campaign_id = sqlc.arg(campaign_id)
  AND internet_message_id = ANY(sqlc.arg(message_ids)::text[]);

-- Threads of the messages that answer this one: those that name its
-- Message-ID. This is what joins a thread when a reply was stored before the
-- message it replies to.
-- name: FindThreadsReferencing :many
SELECT DISTINCT thread_id FROM email_messages
WHERE campaign_id = sqlc.arg(campaign_id)
  AND (in_reply_to = sqlc.arg(message_id)::text OR sqlc.arg(message_id)::text = ANY(reference_ids));

-- Threads the provider itself groups this message with. A provider's thread
-- ID means something only within one mailbox, so the match is limited to
-- copies seen through the same mailbox connection.
-- name: FindThreadsByProviderThread :many
SELECT DISTINCT m.thread_id
FROM message_sources s
JOIN sync_sources ss ON ss.id = s.sync_source_id
JOIN email_messages m ON m.id = s.message_id
WHERE ss.mailbox_connection_id = sqlc.arg(mailbox_connection_id)
  AND m.campaign_id = sqlc.arg(campaign_id)
  AND s.provider_thread_id = sqlc.arg(provider_thread_id)::text;

-- Of several threads, the one holding the earliest message. When threads turn
-- out to be one conversation, the others are merged into it.
-- name: OldestThread :one
SELECT thread_id FROM email_messages
WHERE campaign_id = sqlc.arg(campaign_id)
  AND thread_id = ANY(sqlc.arg(thread_ids)::uuid[])
ORDER BY sent_at, id
LIMIT 1;

-- name: MergeThreads :execrows
UPDATE email_messages
SET thread_id = sqlc.arg(into_thread_id), updated_at = now()
WHERE campaign_id = sqlc.arg(campaign_id)
  AND thread_id = ANY(sqlc.arg(thread_ids)::uuid[])
  AND thread_id <> sqlc.arg(into_thread_id);

-- An address listed twice on one message is kept once, as first given.
-- name: InsertRecipient :exec
INSERT INTO message_recipients (message_id, address, kind, display_name, is_internal)
VALUES ($1, $2, $3, $4, false)
ON CONFLICT (message_id, address) DO NOTHING;

-- Records that a message was seen in a folder. Seeing a known copy again
-- refreshes it and clears any earlier removal: the copy is back.
-- name: UpsertMessageSource :exec
INSERT INTO message_sources (message_id, sync_source_id, provider_message_id, provider_thread_id, received_at)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (sync_source_id, provider_message_id) DO UPDATE
SET provider_thread_id = EXCLUDED.provider_thread_id,
    received_at = EXCLUDED.received_at,
    removed_at = NULL;

-- Marks copies as gone from their folder. The messages themselves are kept.
-- name: MarkSourcesRemoved :execrows
UPDATE message_sources
SET removed_at = now()
WHERE sync_source_id = sqlc.arg(sync_source_id)
  AND provider_message_id = ANY(sqlc.arg(provider_message_ids)::text[])
  AND removed_at IS NULL;

-- name: SetSyncCursor :exec
UPDATE sync_sources
SET sync_cursor = $2
WHERE id = $1;
