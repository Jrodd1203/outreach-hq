-- name: CreateUser :one
INSERT INTO users (oidc_issuer, oidc_subject, email, display_name)
VALUES ($1, $2, $3, $4)
RETURNING *;

-- name: GetUser :one
SELECT * FROM users
WHERE id = $1;

-- A person is identified by (issuer, subject), never by email.
-- name: GetUserByIdentity :one
SELECT * FROM users
WHERE oidc_issuer = $1 AND oidc_subject = $2;

-- name: RecordUserLogin :exec
UPDATE users
SET last_login_at = now()
WHERE id = $1;

-- Creates the user on their first sign-in and refreshes what the identity
-- provider says about them on every later one. The person is matched on
-- (issuer, subject) only: an email address can change hands, a subject cannot.
-- name: UpsertUserOnSignIn :one
INSERT INTO users (oidc_issuer, oidc_subject, email, display_name, email_verified)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (oidc_issuer, oidc_subject) DO UPDATE
SET email = EXCLUDED.email,
    display_name = EXCLUDED.display_name,
    email_verified = EXCLUDED.email_verified
RETURNING *;
