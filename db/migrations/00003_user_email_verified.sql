-- +goose Up

-- Whether the identity provider vouched for the user's email address at their
-- last sign-in. An invitation can only be accepted by a verified address if
-- it is the address the invitation was sent to. See docs/ARCHITECTURE.md
-- section 7.1.
--
-- False for existing rows and for dev-login users, whose addresses nobody
-- has verified.
ALTER TABLE users
    ADD COLUMN email_verified boolean NOT NULL DEFAULT false;
