-- +goose Up
-- Notifications: a transactional outbox, the in-app inbox, push devices bound to sessions,
-- preferences and push deliveries.

CREATE TABLE outbox_events (
    id              BIGSERIAL   PRIMARY KEY,
    event_id        UUID        NOT NULL UNIQUE,
    type            TEXT        NOT NULL,
    actor_id        UUID        NULL,
    payload         JSONB       NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL,
    attempts        INT         NOT NULL DEFAULT 0,
    next_attempt_at TIMESTAMPTZ NOT NULL,
    processed_at    TIMESTAMPTZ NULL,
    -- Set when processing kept failing; the event is kept for inspection and never retried.
    failed_at       TIMESTAMPTZ NULL,
    CONSTRAINT outbox_events_type_length CHECK (char_length(type) BETWEEN 1 AND 64),
    CONSTRAINT outbox_events_attempts_valid CHECK (attempts >= 0)
);
CREATE INDEX outbox_events_pending ON outbox_events (id) WHERE processed_at IS NULL AND failed_at IS NULL;
CREATE INDEX outbox_events_retention ON outbox_events (processed_at) WHERE processed_at IS NOT NULL;

-- +goose StatementBegin
CREATE FUNCTION notify_outbox_insert() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_notify('outbox_events', '');
    RETURN NULL;
END $$;
-- +goose StatementEnd
CREATE TRIGGER outbox_events_notify AFTER INSERT ON outbox_events
    FOR EACH STATEMENT EXECUTE FUNCTION notify_outbox_insert();

CREATE TABLE notifications (
    id           UUID        PRIMARY KEY,
    event_id     UUID        NOT NULL,
    recipient_id UUID        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    actor_id     UUID        NULL REFERENCES users (id) ON DELETE SET NULL,
    type         TEXT        NOT NULL,
    category     TEXT        NOT NULL,
    subject_type TEXT        NOT NULL,
    subject_id   UUID        NOT NULL,
    data         JSONB       NOT NULL DEFAULT '{}',
    created_at   TIMESTAMPTZ NOT NULL,
    read_at      TIMESTAMPTZ NULL,
    CONSTRAINT notifications_once_per_event UNIQUE (event_id, recipient_id),
    CONSTRAINT notifications_category_valid CHECK (category IN ('social', 'crews', 'messages')),
    CONSTRAINT notifications_not_self CHECK (actor_id IS NULL OR actor_id <> recipient_id)
);
CREATE INDEX notifications_by_recipient ON notifications (recipient_id, created_at DESC, id DESC);
CREATE INDEX notifications_unread ON notifications (recipient_id) WHERE read_at IS NULL;
CREATE INDEX notifications_retention ON notifications (created_at);

-- A token belongs to exactly one session: registering it elsewhere moves it, so a shared
-- phone never receives the previous user's pushes.
CREATE TABLE push_devices (
    id         UUID        PRIMARY KEY,
    user_id    UUID        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    session_id UUID        NOT NULL REFERENCES auth_sessions (id) ON DELETE CASCADE,
    token      TEXT        NOT NULL UNIQUE,
    platform   TEXT        NOT NULL,
    provider   TEXT        NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    CONSTRAINT push_devices_platform_valid CHECK (platform IN ('android', 'ios')),
    CONSTRAINT push_devices_provider_valid CHECK (provider IN ('fcm', 'expo')),
    CONSTRAINT push_devices_token_length CHECK (char_length(token) BETWEEN 1 AND 4096)
);
CREATE INDEX push_devices_by_user ON push_devices (user_id);
CREATE INDEX push_devices_by_session ON push_devices (session_id);

CREATE TABLE notification_preferences (
    user_id          UUID        PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    push_enabled     BOOLEAN     NOT NULL DEFAULT true,
    social_enabled   BOOLEAN     NOT NULL DEFAULT true,
    crews_enabled    BOOLEAN     NOT NULL DEFAULT true,
    messages_enabled BOOLEAN     NOT NULL DEFAULT true,
    quiet_start      TIME        NULL,
    quiet_end        TIME        NULL,
    message_previews BOOLEAN     NOT NULL DEFAULT true,
    updated_at       TIMESTAMPTZ NOT NULL,
    CONSTRAINT notification_preferences_quiet_pair CHECK ((quiet_start IS NULL) = (quiet_end IS NULL)),
    CONSTRAINT notification_preferences_quiet_distinct CHECK (quiet_start IS NULL OR quiet_start <> quiet_end)
);

CREATE TABLE push_deliveries (
    id              UUID        PRIMARY KEY,
    -- NULL for pushes without an inbox row (chat messages, added by the messaging change).
    notification_id UUID        NULL REFERENCES notifications (id) ON DELETE CASCADE,
    device_id       UUID        NOT NULL REFERENCES push_devices (id) ON DELETE CASCADE,
    category        TEXT        NOT NULL,
    payload         JSONB       NOT NULL,
    status          TEXT        NOT NULL DEFAULT 'pending',
    attempts        INT         NOT NULL DEFAULT 0,
    next_attempt_at TIMESTAMPTZ NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL,
    finished_at     TIMESTAMPTZ NULL,
    CONSTRAINT push_deliveries_status_valid CHECK (status IN ('pending', 'sent', 'skipped', 'failed', 'invalid_token')),
    CONSTRAINT push_deliveries_category_valid CHECK (category IN ('social', 'crews', 'messages')),
    CONSTRAINT push_deliveries_finished_pair CHECK ((status = 'pending') = (finished_at IS NULL))
);
CREATE UNIQUE INDEX push_deliveries_once ON push_deliveries (notification_id, device_id) WHERE notification_id IS NOT NULL;
CREATE INDEX push_deliveries_due ON push_deliveries (next_attempt_at) WHERE status = 'pending';
CREATE INDEX push_deliveries_retention ON push_deliveries (finished_at) WHERE finished_at IS NOT NULL;

-- +goose Down
DROP TABLE push_deliveries;
DROP TABLE notification_preferences;
DROP TABLE push_devices;
DROP TABLE notifications;
DROP TRIGGER outbox_events_notify ON outbox_events;
DROP FUNCTION notify_outbox_insert();
DROP TABLE outbox_events;
