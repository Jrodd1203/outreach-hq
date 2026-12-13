-- +goose Up

-- Campaigns, the people in them, and the audit log.
-- See docs/DATABASE.md sections 3.2 and 3.5.

CREATE TABLE campaigns (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL REFERENCES organizations (id),
    name            text NOT NULL,
    -- IANA timezone name, validated by the application.
    timezone        text NOT NULL,
    starts_on       date NOT NULL,
    ends_on         date,
    event_starts_on date,
    event_ends_on   date,
    archived_at     timestamptz,
    created_at      timestamptz NOT NULL DEFAULT now(),
    UNIQUE (organization_id, name),
    -- Target for composite foreign keys that pin a row to the campaign's organization.
    UNIQUE (id, organization_id),
    CHECK (ends_on IS NULL OR ends_on >= starts_on)
);

CREATE TABLE campaign_members (
    campaign_id     uuid NOT NULL,
    organization_id uuid NOT NULL,
    user_id         uuid NOT NULL,
    role            text NOT NULL CHECK (role IN ('chair', 'lead')),
    joined_at       timestamptz NOT NULL DEFAULT now(),
    deactivated_at  timestamptz,
    PRIMARY KEY (campaign_id, user_id),
    -- Together these make a membership outside the campaign's organization impossible.
    FOREIGN KEY (campaign_id, organization_id) REFERENCES campaigns (id, organization_id),
    FOREIGN KEY (organization_id, user_id) REFERENCES organization_members (organization_id, user_id)
);

CREATE TABLE invitations (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL REFERENCES organizations (id),
    -- NULL for an organization-level (admin) invitation.
    campaign_id     uuid,
    campaign_role   text CHECK (campaign_role IN ('chair', 'lead')),
    grants_admin    boolean NOT NULL DEFAULT false,
    email           text NOT NULL CHECK (email = lower(email)),
    -- SHA-256 of the link token. The raw token is never stored.
    token_hash      bytea NOT NULL UNIQUE,
    -- NULL for the bootstrap invitation.
    invited_by      uuid REFERENCES users (id),
    expires_at      timestamptz NOT NULL,
    accepted_at     timestamptz,
    accepted_by     uuid REFERENCES users (id),
    revoked_at      timestamptz,
    created_at      timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (campaign_id, organization_id) REFERENCES campaigns (id, organization_id),
    -- A campaign invitation names a role; an organization invitation does not.
    CHECK ((campaign_id IS NULL) = (campaign_role IS NULL)),
    -- An invitation must grant something.
    CHECK (campaign_id IS NOT NULL OR grants_admin),
    CHECK ((accepted_at IS NULL) = (accepted_by IS NULL))
);

CREATE INDEX invitations_campaign_id_idx ON invitations (campaign_id);

CREATE TABLE email_aliases (
    id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    organization_id uuid NOT NULL,
    user_id         uuid NOT NULL,
    address         text NOT NULL CHECK (address = lower(address)),
    created_by      uuid REFERENCES users (id),
    created_at      timestamptz NOT NULL DEFAULT now(),
    -- An address identifies exactly one member within an organization.
    UNIQUE (organization_id, address),
    FOREIGN KEY (organization_id, user_id) REFERENCES organization_members (organization_id, user_id)
);

CREATE INDEX email_aliases_user_idx ON email_aliases (organization_id, user_id);

CREATE TABLE audit_logs (
    id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    organization_id uuid NOT NULL REFERENCES organizations (id),
    campaign_id     uuid REFERENCES campaigns (id),
    -- NULL for actions taken by the system.
    actor_user_id   uuid REFERENCES users (id),
    -- For example 'invitation.create' or 'member.deactivate'.
    action          text NOT NULL,
    entity_type     text NOT NULL,
    entity_id       text NOT NULL,
    -- Before and after values. Never message content.
    detail          jsonb NOT NULL DEFAULT '{}',
    created_at      timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX audit_logs_organization_idx ON audit_logs (organization_id, created_at);
CREATE INDEX audit_logs_campaign_idx ON audit_logs (campaign_id, created_at) WHERE campaign_id IS NOT NULL;

-- The audit log is append-only. No application query updates or deletes it;
-- this trigger is the backstop if one is ever written by mistake.
-- +goose StatementBegin
CREATE FUNCTION audit_logs_reject_change() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'audit_logs is append-only'
        USING ERRCODE = 'restrict_violation';
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER audit_logs_append_only
    BEFORE UPDATE OR DELETE ON audit_logs
    FOR EACH ROW EXECUTE FUNCTION audit_logs_reject_change();
