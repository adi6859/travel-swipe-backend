-- +goose Up
-- Travel crews: small groups around one trip and date, with one row per membership stint.

CREATE TABLE crews (
    id           UUID        PRIMARY KEY,
    trip_id      UUID        NOT NULL REFERENCES trips (id) ON DELETE RESTRICT,
    departure_id UUID        NULL REFERENCES trip_departures (id) ON DELETE SET NULL,
    month        DATE        NULL,
    start_date   DATE        NOT NULL,
    end_date     DATE        NOT NULL,
    name         TEXT        NOT NULL,
    description  TEXT        NOT NULL DEFAULT '',
    capacity     INT         NOT NULL,
    join_policy  TEXT        NOT NULL,
    women_only   BOOLEAN     NOT NULL DEFAULT false,
    min_age      INT         NULL,
    max_age      INT         NULL,
    status       TEXT        NOT NULL DEFAULT 'open',
    created_by   UUID        NOT NULL REFERENCES users (id) ON DELETE RESTRICT,
    created_at   TIMESTAMPTZ NOT NULL,
    updated_at   TIMESTAMPTZ NOT NULL,
    archived_at  TIMESTAMPTZ NULL,
    disbanded_at TIMESTAMPTZ NULL,
    -- Exactly one is required at creation (validated in the service); departure_id may later
    -- become NULL if the provider's departure row is deleted, leaving the stored dates.
    CONSTRAINT crews_date_choice CHECK (departure_id IS NULL OR month IS NULL),
    CONSTRAINT crews_dates_valid CHECK (end_date >= start_date),
    CONSTRAINT crews_name_length CHECK (char_length(name) BETWEEN 3 AND 60),
    CONSTRAINT crews_description_length CHECK (char_length(description) <= 1000),
    CONSTRAINT crews_capacity_range CHECK (capacity BETWEEN 2 AND 20),
    CONSTRAINT crews_join_policy_valid CHECK (join_policy IN ('request', 'invite_only')),
    CONSTRAINT crews_age_range CHECK ((min_age IS NULL OR min_age BETWEEN 18 AND 100)
        AND (max_age IS NULL OR max_age BETWEEN 18 AND 100)
        AND (min_age IS NULL OR max_age IS NULL OR min_age <= max_age)),
    CONSTRAINT crews_status_valid CHECK (status IN ('open', 'closed', 'archived', 'disbanded'))
);
CREATE INDEX crews_discoverable ON crews (trip_id, start_date) WHERE status = 'open' AND join_policy = 'request';
CREATE INDEX crews_to_archive ON crews (end_date) WHERE status IN ('open', 'closed');
CREATE INDEX crews_by_creator ON crews (created_by);

CREATE TABLE crew_members (
    id          UUID        PRIMARY KEY,
    crew_id     UUID        NOT NULL REFERENCES crews (id) ON DELETE CASCADE,
    user_id     UUID        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    role        TEXT        NOT NULL,
    joined_at   TIMESTAMPTZ NOT NULL,
    left_at     TIMESTAMPTZ NULL,
    exit_reason TEXT        NULL,
    exited_by   UUID        NULL REFERENCES users (id) ON DELETE SET NULL,
    CONSTRAINT crew_members_role_valid CHECK (role IN ('owner', 'admin', 'member')),
    CONSTRAINT crew_members_exit_valid CHECK (exit_reason IS NULL OR exit_reason IN ('left', 'removed', 'disbanded')),
    CONSTRAINT crew_members_exit_pair CHECK ((left_at IS NULL) = (exit_reason IS NULL))
);
CREATE UNIQUE INDEX crew_members_one_active ON crew_members (crew_id, user_id) WHERE left_at IS NULL;
CREATE UNIQUE INDEX crew_members_one_owner ON crew_members (crew_id) WHERE left_at IS NULL AND role = 'owner';
CREATE INDEX crew_members_by_user_active ON crew_members (user_id) WHERE left_at IS NULL;
CREATE INDEX crew_members_by_user ON crew_members (user_id, crew_id);
CREATE INDEX crew_members_removed ON crew_members (crew_id, user_id) WHERE exit_reason = 'removed';

CREATE TABLE crew_join_requests (
    id           UUID        PRIMARY KEY,
    crew_id      UUID        NOT NULL REFERENCES crews (id) ON DELETE CASCADE,
    user_id      UUID        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    message      TEXT        NULL,
    status       TEXT        NOT NULL DEFAULT 'pending',
    created_at   TIMESTAMPTZ NOT NULL,
    expires_at   TIMESTAMPTZ NOT NULL,
    decided_at   TIMESTAMPTZ NULL,
    decided_by   UUID        NULL REFERENCES users (id) ON DELETE SET NULL,
    CONSTRAINT crew_join_requests_status_valid CHECK (status IN ('pending', 'approved', 'declined', 'cancelled', 'expired')),
    CONSTRAINT crew_join_requests_message_length CHECK (message IS NULL OR char_length(message) <= 280),
    CONSTRAINT crew_join_requests_expiry_after_creation CHECK (expires_at > created_at)
);
CREATE UNIQUE INDEX crew_join_requests_one_pending ON crew_join_requests (crew_id, user_id) WHERE status = 'pending';
CREATE INDEX crew_join_requests_queue ON crew_join_requests (crew_id, created_at) WHERE status = 'pending';
CREATE INDEX crew_join_requests_by_user ON crew_join_requests (user_id) WHERE status = 'pending';
CREATE INDEX crew_join_requests_expiry ON crew_join_requests (expires_at) WHERE status = 'pending';

CREATE TABLE crew_invites (
    id          UUID        PRIMARY KEY,
    crew_id     UUID        NOT NULL REFERENCES crews (id) ON DELETE CASCADE,
    invitee_id  UUID        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    inviter_id  UUID        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    status      TEXT        NOT NULL DEFAULT 'pending',
    created_at  TIMESTAMPTZ NOT NULL,
    expires_at  TIMESTAMPTZ NOT NULL,
    answered_at TIMESTAMPTZ NULL,
    CONSTRAINT crew_invites_status_valid CHECK (status IN ('pending', 'accepted', 'declined', 'cancelled', 'expired')),
    CONSTRAINT crew_invites_not_self CHECK (invitee_id <> inviter_id),
    CONSTRAINT crew_invites_expiry_after_creation CHECK (expires_at > created_at)
);
CREATE UNIQUE INDEX crew_invites_one_pending ON crew_invites (crew_id, invitee_id) WHERE status = 'pending';
CREATE INDEX crew_invites_by_invitee ON crew_invites (invitee_id, created_at DESC) WHERE status = 'pending';
CREATE INDEX crew_invites_queue ON crew_invites (crew_id) WHERE status = 'pending';
CREATE INDEX crew_invites_expiry ON crew_invites (expires_at) WHERE status = 'pending';

ALTER TABLE user_reports DROP CONSTRAINT user_reports_target_type_valid;
ALTER TABLE user_reports ADD CONSTRAINT user_reports_target_type_valid CHECK (target_type IN ('user', 'crew'));

-- +goose Down
-- Crew reports cannot satisfy the narrower check, so they are deleted first.
DELETE FROM user_reports WHERE target_type = 'crew';
ALTER TABLE user_reports DROP CONSTRAINT user_reports_target_type_valid;
ALTER TABLE user_reports ADD CONSTRAINT user_reports_target_type_valid CHECK (target_type IN ('user'));
DROP TABLE crew_invites;
DROP TABLE crew_join_requests;
DROP TABLE crew_members;
DROP TABLE crews;
