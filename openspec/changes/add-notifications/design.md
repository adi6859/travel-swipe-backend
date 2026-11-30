# Design: Notifications

## Context

See proposal.md. Producers exist after Phases 6-7: `social` (waves, connections), `crews`
(requests, invites, membership) and `safety` (blocks). All run their writes through
`database.TxManager`. Sessions live in `auth_sessions` with `revoked_at`. The API can run as
several instances; the sweeper already uses an advisory-lock leader pattern.

## Goals / Non-Goals

**Goals:**
- Exactly-once inbox rows per (event, recipient) and at-most-once push per (notification,
  device), with at-least-once processing underneath.
- No new infrastructure (no Redis/queue): PostgreSQL outbox + LISTEN/NOTIFY wake-up.

**Non-Goals:**
- Realtime socket delivery of notifications (the messaging change adds the gateway and
  subscribes to the same events).
- Per-conversation mute (messaging change).

## Decisions

### D1. Transactional outbox

`notify.Append(ctx, Event{Type, ActorID, Payload})` inserts into `outbox_events` using the
transaction already in `ctx` (`database.Conn`). Producers call it inside their existing
transactions; an error aborts the action. An `AFTER INSERT` trigger runs
`pg_notify('outbox_events', '')` as a wake-up only.

### D2. Relay worker

Each API instance runs a relay goroutine: `LISTEN outbox_events` plus a 5-second poll; claims
up to 100 rows `WHERE processed_at IS NULL ORDER BY id FOR UPDATE SKIP LOCKED`, runs the
registered handler per event type (fan-out to recipients, block check at event time), inserts
notifications with `ON CONFLICT (event_id, recipient_id) DO NOTHING`, enqueues push deliveries,
marks the event processed - all in one transaction. Failures roll back that batch and retry
with exponential backoff capped at 15 seconds. Unknown event types are logged and marked
processed.

### D3. Push deliveries as a table

`push_deliveries (notification_id, device_id)` unique; a push worker claims due rows with
`SKIP LOCKED`, applies rules (D4) at send time, calls the provider with a 5-second timeout,
and records `sent`, `skipped` (rule), `invalid_token` (device deleted) or retry with
`next_attempt_at` (1, 2, 4 ... minutes, giving up after 10 minutes as `failed`).

### D4. Rules evaluated at send time

Push enabled -> category enabled -> quiet hours (IST, wrap-around) -> device's session active
(`auth_sessions.revoked_at IS NULL AND expires_at > now()`). Self-sends never produce a
notification at all.

### D5. Providers

`notify.PushProvider` interface `Send(ctx, Device, Payload) (Result, error)` with `console`
(logs type and IDs only), `fcm` (HTTP v1 API with service-account OAuth) and `expo` (Expo push
API) implementations selected by `PUSH_PROVIDER`. Secrets come from env and are never logged.

### D6. Retention

The sweeper deletes notifications older than 90 days, processed outbox events older than 7
days and finished push deliveries older than 7 days, in batches of 1000.

### SQL schema (migration 00008_notifications.sql)

```sql
CREATE TABLE outbox_events (
    id           BIGSERIAL   PRIMARY KEY,
    event_id     UUID        NOT NULL UNIQUE,
    type         TEXT        NOT NULL,
    actor_id     UUID        NULL,
    payload      JSONB       NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    processed_at TIMESTAMPTZ NULL
);
CREATE INDEX outbox_events_pending ON outbox_events (id) WHERE processed_at IS NULL;
-- +goose StatementBegin
CREATE FUNCTION notify_outbox_insert() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN PERFORM pg_notify('outbox_events', ''); RETURN NULL; END $$;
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
    CONSTRAINT notifications_category_valid CHECK (category IN ('social', 'crews', 'messages'))
);
CREATE INDEX notifications_by_recipient ON notifications (recipient_id, created_at DESC, id DESC);
CREATE INDEX notifications_unread ON notifications (recipient_id) WHERE read_at IS NULL;
CREATE INDEX notifications_retention ON notifications (created_at);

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
    CONSTRAINT notification_preferences_quiet_pair CHECK ((quiet_start IS NULL) = (quiet_end IS NULL))
);

CREATE TABLE push_deliveries (
    id              UUID        PRIMARY KEY,
    notification_id UUID        NULL REFERENCES notifications (id) ON DELETE CASCADE,
    device_id       UUID        NOT NULL REFERENCES push_devices (id) ON DELETE CASCADE,
    payload         JSONB       NOT NULL,
    status          TEXT        NOT NULL DEFAULT 'pending',
    attempts        INT         NOT NULL DEFAULT 0,
    next_attempt_at TIMESTAMPTZ NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL,
    CONSTRAINT push_deliveries_status_valid CHECK (status IN ('pending', 'sent', 'skipped', 'failed', 'invalid_token'))
);
CREATE UNIQUE INDEX push_deliveries_once ON push_deliveries (notification_id, device_id) WHERE notification_id IS NOT NULL;
CREATE INDEX push_deliveries_due ON push_deliveries (next_attempt_at) WHERE status = 'pending';
```

`notification_id` is nullable so the messaging change can enqueue message pushes without an
inbox row (with its own dedup key).

### API surface

- `GET /api/v1/notifications?limit&cursor`, `GET /api/v1/notifications/unread-count`,
  `POST /api/v1/notifications/read`
- `PUT /api/v1/users/me/devices`, `DELETE /api/v1/users/me/devices/{token}`
- `GET|PATCH /api/v1/users/me/notification-preferences`

## Risks / Trade-offs

- [Relay throughput on one table] -> batches of 100 with SKIP LOCKED scale across instances;
  revisit partitioning when events exceed millions per week.
- [FCM credentials handling] -> loaded from env at startup, validated, never logged; console
  provider is the default outside production.
- [Block check at event time vs read time] -> both applied (no creation if blocked; hidden on
  read if blocked later).

## Migration Plan

Additive migration. Producers start appending events in the same release; events created
before the relay deploys are processed on first start. Rollback: goose down drops the tables,
function and trigger; producers must be rolled back in the same deploy.
