# Design: Notifications

## Context

See proposal.md. Producers exist after Phases 6-8: `social` (waves, connections) and `crews`
(requests, invites, membership). All run their writes through `database.TxManager`. Sessions
live in `auth_sessions` with `revoked_at`. The API can run as several instances; sweepers
already use an advisory-lock leader pattern.

The Krozd platform's outbox, push rules and FCM provider were used as a reference. Its known
defects are avoided on purpose: device tokens unique only per user (a shared phone kept the
previous user's pushes), devices not tied to sessions, whole-batch retries that let one bad
event block the queue, and FCM `android.notification.click_action`, which broke tap routing.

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

### D1. Transactional outbox with producer-resolved recipients

`notify.Append(ctx, db, Event{Type, ActorID, Recipients, Subject, Data, At})` inserts into
`outbox_events` using the transaction already in `ctx` and fails outside one, so an event can
never commit without its action or survive a rolled-back one. Producers resolve recipients in
their own transaction (they hold the locks that make the roster correct) and store them in the
payload `{recipients, subject, data}`; the relay is therefore generic and `notify` imports no
producer. The actor and duplicates are removed from recipients, and an event left with none is
not recorded. Unknown types are rejected. `Data` holds public display values only (crew name,
role), never wave notes or message text. An `AFTER INSERT ... FOR EACH STATEMENT` trigger runs
`pg_notify('outbox_events', '')` as a wake-up only.

### D2. Relay worker

Each API instance runs one relay goroutine. It listens on a pooled connection (`LISTEN
outbox_events`, `UNLISTEN *` before the connection returns to the pool, reconnecting with
backoff capped at 15 seconds) and also polls every 5 seconds, so a lost wake-up delays an
event by at most the poll interval.

A batch claims up to 100 rows `WHERE processed_at IS NULL AND failed_at IS NULL AND
next_attempt_at <= now ORDER BY id FOR UPDATE SKIP LOCKED` and handles each event inside its
own `SAVEPOINT`. Handling inserts one notification per recipient with `INSERT ... SELECT FROM
users ... ON CONFLICT (event_id, recipient_id) DO NOTHING`, skipping deleted recipients, the
actor, and pairs in a block relationship at that moment. Notification `created_at` is the
event time, not the relay time.

A failing event rolls back to its savepoint, gets `attempts + 1` and `next_attempt_at = now +
2^attempts seconds` (capped at 15 minutes), and is marked `failed_at` after 12 attempts; the
rest of the batch still commits. Logs carry the event ID and type only. Unknown types are
logged and marked processed.

### D3. Push deliveries as a table

`push_deliveries (notification_id, device_id)` unique; a push worker claims due rows with
`SKIP LOCKED`, applies rules (D4) at send time, calls the provider with a 5-second timeout,
and records `sent`, `skipped` (rule), `invalid_token` (device deleted) or retry with
`next_attempt_at` (1, 2, 4 ... minutes, giving up after 10 minutes as `failed`). Push payloads
are composed by the relay when it creates the notification.

### D4. Rules evaluated at send time

Push enabled -> category enabled -> quiet hours (IST; a window whose start is after its end
wraps midnight) -> device's session active (`auth_sessions.revoked_at IS NULL AND expires_at >
now()`). Self-actions never produce a notification at all (`notifications_not_self`).

### D5. Providers

`PUSH_PROVIDER` is `console` (logs type and IDs only; the default outside production) or
`live`. In live mode the provider is chosen per device: `expo` devices use the Expo push API
(optional `EXPO_ACCESS_TOKEN`), and `fcm` devices use the FCM HTTP v1 API when both
`FCM_PROJECT_ID` and `FCM_CREDENTIALS_JSON` (a service-account key) are set; the access token
comes from a service-account JWT exchanged at Google's OAuth endpoint. Production rejects
`console`. Secrets come from env, are validated at startup and are never logged or echoed in
errors.

FCM messages route taps from `data` only: no `click_action`, and no reserved data keys (`from`,
`collapse_key`, `notification`, `message_type`, `google*`, `gcm*`). Only `UNREGISTERED`,
`SenderIdMismatch` and the APNs-token-disabled error invalidate a token; 5xx, unavailable,
internal, quota and network errors are retried; `InvalidArgument` is a failure, not an invalid
token.

### D6. Retention

The sweeper deletes notifications older than 90 days, processed outbox events older than 7
days and finished push deliveries older than 7 days, in batches of 1000.

### SQL schema (migration 00009_notifications.sql)

`migrations/00009_notifications.sql` is authoritative. Beyond the tables listed below it has
CHECKs on type length, attempt counts, platform, provider, token length, categories, status,
`(status = 'pending') = (finished_at IS NULL)` and quiet hours (both or neither, and distinct).

```sql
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
    failed_at       TIMESTAMPTZ NULL
);
CREATE INDEX outbox_events_pending ON outbox_events (id) WHERE processed_at IS NULL AND failed_at IS NULL;
-- plus the notify_outbox_insert() statement trigger

CREATE TABLE notifications (
    id           UUID        PRIMARY KEY,
    event_id     UUID        NOT NULL,
    recipient_id UUID        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    actor_id     UUID        NULL REFERENCES users (id) ON DELETE SET NULL,
    type         TEXT        NOT NULL,
    category     TEXT        NOT NULL,          -- social | crews | messages
    subject_type TEXT        NOT NULL,
    subject_id   UUID        NOT NULL,
    data         JSONB       NOT NULL DEFAULT '{}',
    created_at   TIMESTAMPTZ NOT NULL,
    read_at      TIMESTAMPTZ NULL,
    CONSTRAINT notifications_once_per_event UNIQUE (event_id, recipient_id),
    CONSTRAINT notifications_not_self CHECK (actor_id IS NULL OR actor_id <> recipient_id)
);

CREATE TABLE push_devices (
    id         UUID        PRIMARY KEY,
    user_id    UUID        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    session_id UUID        NOT NULL REFERENCES auth_sessions (id) ON DELETE CASCADE,
    token      TEXT        NOT NULL UNIQUE,    -- registering elsewhere moves the token
    platform   TEXT        NOT NULL,           -- android | ios
    provider   TEXT        NOT NULL,           -- fcm | expo
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE notification_preferences (
    user_id          UUID        PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    push_enabled     BOOLEAN     NOT NULL DEFAULT true,
    social_enabled   BOOLEAN     NOT NULL DEFAULT true,
    crews_enabled    BOOLEAN     NOT NULL DEFAULT true,
    messages_enabled BOOLEAN     NOT NULL DEFAULT true,
    quiet_start      TIME        NULL,
    quiet_end        TIME        NULL,
    message_previews BOOLEAN     NOT NULL DEFAULT true,
    updated_at       TIMESTAMPTZ NOT NULL
);

CREATE TABLE push_deliveries (
    id              UUID        PRIMARY KEY,
    notification_id UUID        NULL REFERENCES notifications (id) ON DELETE CASCADE,
    device_id       UUID        NOT NULL REFERENCES push_devices (id) ON DELETE CASCADE,
    category        TEXT        NOT NULL,
    payload         JSONB       NOT NULL,
    status          TEXT        NOT NULL DEFAULT 'pending',
    attempts        INT         NOT NULL DEFAULT 0,
    next_attempt_at TIMESTAMPTZ NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL,
    finished_at     TIMESTAMPTZ NULL
);
CREATE UNIQUE INDEX push_deliveries_once ON push_deliveries (notification_id, device_id) WHERE notification_id IS NOT NULL;
```

`notification_id` is nullable so the messaging change can enqueue message pushes without an
inbox row (with its own dedup key); `category` lets rules apply to those too.

### Event producers

| Type | Recipients | Actor |
|---|---|---|
| `wave_received` | the target, on a new wave only | sender |
| `connection_created` | the other user, on a mutual wave or an accept | the user who completed it |
| `crew_join_requested` | owner and admins | requester |
| `crew_request_approved` | requester | approver |
| `crew_member_joined` | owner, on accepted invite or a non-owner approval | new member |
| `crew_invite_received` | invitee | inviter |
| `crew_role_changed` (`data.role`) | that member, when the role changes | owner |
| `crew_ownership_transferred` | new owner, on transfer or succession | previous owner |
| `crew_removed` | removed user | remover |
| `crew_disbanded` | members at disband time | owner |

Crew events carry `data.crew_name`. Declines, cancels and plain leaves are silent.

### API surface

- `GET /api/v1/notifications?limit&cursor`, `GET /api/v1/notifications/unread-count`,
  `POST /api/v1/notifications/read`
- `PUT /api/v1/users/me/devices`, `DELETE /api/v1/users/me/devices/{token}`
- `GET|PATCH /api/v1/users/me/notification-preferences`

## Risks / Trade-offs

- [Relay throughput on one table] -> batches of 100 with SKIP LOCKED scale across instances;
  revisit partitioning when events exceed millions per week.
- [One pooled connection per instance held for LISTEN] -> accounted for in pool sizing; the
  poll keeps events flowing if it drops.
- [FCM credentials handling] -> loaded from env at startup, validated, never logged; console
  provider is the default outside production.
- [Block check at event time vs read time] -> both applied (no creation if blocked; hidden on
  read if blocked later, and shown again if unblocked).

## Migration Plan

Additive migration. Producers start appending events in the same release; events created
before the relay deploys are processed on first start. Rollback: goose down drops the tables,
function and trigger; producers must be rolled back in the same deploy.
