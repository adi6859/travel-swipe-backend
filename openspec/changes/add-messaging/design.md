# Design: Messaging and realtime

## Context

See proposal.md. Available after Phases 6-8a: connections (`connections(user_low, user_high)`),
blocks (`safety`), crews with membership mutations under a crew row lock, the outbox/relay and
push pipeline (`push_deliveries`, preferences, providers), `auth_sessions` with revocation.

## Goals / Non-Goals

**Goals:**
- Access is always decided from membership rows inside the same transaction that changes crew
  membership or the relationship - no eventual consistency for losing access.
- Ordered, gap-detectable history per conversation; idempotent sends.
- Multi-instance live delivery with PostgreSQL only.

**Non-Goals:**
- Guaranteed socket delivery (REST catch-up with `after_seq` is the recovery path).
- Attachments, edits, reactions, search.

## Decisions

### D1. Sequence allocation by row lock

Send runs in one transaction: lock-free access check, then
`UPDATE conversations SET last_seq = last_seq + 1, last_message_at = now() WHERE id = $1 AND
state = 'active' RETURNING last_seq`, then insert the message. The row lock serialises
sequence per conversation only. Idempotency: unique `(conversation_id, sender_id,
client_message_id)`; on conflict the transaction is rolled back and the original is returned
with `200`.

### D2. Membership rows with join point

`conversation_members` has one row per stint with `joined_seq` (the conversation's `last_seq`
at join) and `left_at`. Visible messages are `seq > joined_seq` and, for a stint that ended,
`seq <= left_seq`. Crew read-only state keeps the final stints readable by storing
`left_at = NULL` for members at archive/disband time and setting the conversation `read_only`.

### D3. Crew hooks inside crew transactions

`crews.Service` receives a `ChatHooks` interface (`CrewCreated`, `MemberJoined`, `MemberLeft`,
`OwnershipTransferred`, `CrewEnded`) implemented by `chat`; calls run in the crew transaction
so membership and chat access change atomically, including system messages. `social`
(connection removed/created) and `safety` (block/unblock) call `chat` to flip direct
conversation state in their transactions; block hiding is a read-time `safety.NotBlockedSQL`
filter so unblocking restores visibility without extra writes.

### D4. Encryption at rest

AES-256-GCM per message, random 96-bit nonce, AAD = `conversation_id || message_id`, stored as
`body_ciphertext`, `body_nonce`, `key_id`. Keys come from `CHAT_ENCRYPTION_KEYS`
(`id:base64key,...`); `CHAT_ENCRYPTION_ACTIVE_KEY` selects the key for new messages; old keys
stay for decryption. Startup fails if the active key is missing or not 32 bytes. Deletion sets
the ciphertext columns to NULL.

### D5. Realtime fan-out

After commit, the send path calls `pg_notify('realtime', payload)` with
`{type, conversation_id, seq|message_id, actor_id}` (no body; well under 8 KB). Every instance
`LISTEN`s, loads the message once, and for each local socket whose user has access and is not
in a block relationship with the actor, writes the event. Notifications from the relay are
published the same way after their transaction commits. Typing events go through the same
channel and are never stored.

### D6. Tickets, presence and session control

`realtime_tickets` stores `SHA-256(ticket)`; upgrade consumes it with
`UPDATE ... SET used_at = now() WHERE token_hash = $1 AND used_at IS NULL AND expires_at >
now() RETURNING session_id`. `realtime_presence` has one row per session (`instance_id`,
`last_seen_at`), upserted on connect and every 30 seconds; a different instance's row for the
same session triggers a `socket_replaced` notify (close 4001). Online = a presence row seen in
the last 60 seconds. Session revocation in `auth` emits `pg_notify('realtime',
{type:"session_revoked", session_id})` (close 4003); each instance also re-checks its sessions
every 5 seconds as a fallback.

### D7. Push for messages

A message enqueues `push_deliveries` with `notification_id = NULL` and
`dedup_key = 'msg:' || conversation_id || ':' || recipient_id || ':' || floor(epoch / 60)` per
eligible recipient device; the unique dedup key implements the 60-second collapse. The push
worker applies the existing preference rules with category `messages`.

### D8. Origin and limits

`REALTIME_ALLOWED_ORIGINS` (comma list) checks browser upgrades. Message sends use a
`ratelimit.Limiter` keyed by user (30/min), typing 1 per 3 seconds per user and conversation,
ticket issuing 10/min per user.

### SQL schema (migration 00009_messaging.sql)

```sql
CREATE TABLE conversations (
    id              UUID        PRIMARY KEY,
    kind            TEXT        NOT NULL,
    crew_id         UUID        NULL UNIQUE REFERENCES crews (id) ON DELETE CASCADE,
    user_low        UUID        NULL REFERENCES users (id) ON DELETE CASCADE,
    user_high       UUID        NULL REFERENCES users (id) ON DELETE CASCADE,
    state           TEXT        NOT NULL DEFAULT 'active',
    last_seq        BIGINT      NOT NULL DEFAULT 0,
    last_message_at TIMESTAMPTZ NULL,
    created_at      TIMESTAMPTZ NOT NULL,
    CONSTRAINT conversations_kind_valid CHECK (kind IN ('crew', 'direct')),
    CONSTRAINT conversations_state_valid CHECK (state IN ('active', 'read_only')),
    CONSTRAINT conversations_shape CHECK (
        (kind = 'crew' AND crew_id IS NOT NULL AND user_low IS NULL AND user_high IS NULL)
        OR (kind = 'direct' AND crew_id IS NULL AND user_low < user_high))
);
CREATE UNIQUE INDEX conversations_direct_pair ON conversations (user_low, user_high) WHERE kind = 'direct';

CREATE TABLE conversation_members (
    id              UUID        PRIMARY KEY,
    conversation_id UUID        NOT NULL REFERENCES conversations (id) ON DELETE CASCADE,
    user_id         UUID        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    joined_seq      BIGINT      NOT NULL DEFAULT 0,
    left_seq        BIGINT      NULL,
    left_at         TIMESTAMPTZ NULL,
    last_read_seq   BIGINT      NOT NULL DEFAULT 0,
    muted_until     TIMESTAMPTZ NULL,
    created_at      TIMESTAMPTZ NOT NULL,
    CONSTRAINT conversation_members_left_pair CHECK ((left_at IS NULL) = (left_seq IS NULL))
);
CREATE UNIQUE INDEX conversation_members_one_active ON conversation_members (conversation_id, user_id) WHERE left_at IS NULL;
CREATE INDEX conversation_members_by_user ON conversation_members (user_id) WHERE left_at IS NULL;

CREATE TABLE messages (
    id                UUID        PRIMARY KEY,
    conversation_id   UUID        NOT NULL REFERENCES conversations (id) ON DELETE CASCADE,
    seq               BIGINT      NOT NULL,
    kind              TEXT        NOT NULL,
    sender_id         UUID        NULL REFERENCES users (id) ON DELETE SET NULL,
    client_message_id UUID        NULL,
    body_ciphertext   BYTEA       NULL,
    body_nonce        BYTEA       NULL,
    key_id            TEXT        NULL,
    system_data       JSONB       NULL,
    reply_to_id       UUID        NULL REFERENCES messages (id) ON DELETE SET NULL,
    created_at        TIMESTAMPTZ NOT NULL,
    deleted_at        TIMESTAMPTZ NULL,
    deleted_by        UUID        NULL REFERENCES users (id) ON DELETE SET NULL,
    CONSTRAINT messages_seq_unique UNIQUE (conversation_id, seq),
    CONSTRAINT messages_kind_valid CHECK (kind IN ('text', 'system')),
    CONSTRAINT messages_shape CHECK (
        (kind = 'system' AND sender_id IS NULL AND system_data IS NOT NULL)
        OR (kind = 'text' AND client_message_id IS NOT NULL))
);
CREATE UNIQUE INDEX messages_idempotency ON messages (conversation_id, sender_id, client_message_id) WHERE client_message_id IS NOT NULL;

CREATE TABLE realtime_tickets (
    token_hash BYTEA       PRIMARY KEY,
    session_id UUID        NOT NULL REFERENCES auth_sessions (id) ON DELETE CASCADE,
    expires_at TIMESTAMPTZ NOT NULL,
    used_at    TIMESTAMPTZ NULL
);
CREATE INDEX realtime_tickets_expiry ON realtime_tickets (expires_at);

CREATE TABLE realtime_presence (
    session_id   UUID        PRIMARY KEY REFERENCES auth_sessions (id) ON DELETE CASCADE,
    user_id      UUID        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    instance_id  TEXT        NOT NULL,
    connected_at TIMESTAMPTZ NOT NULL,
    last_seen_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX realtime_presence_by_user ON realtime_presence (user_id, last_seen_at);

ALTER TABLE push_deliveries ADD COLUMN dedup_key TEXT NULL;
CREATE UNIQUE INDEX push_deliveries_dedup ON push_deliveries (dedup_key, device_id) WHERE dedup_key IS NOT NULL;
```

Existing crews get conversations in the same migration (`INSERT ... SELECT` over `crews` and
active `crew_members`, `joined_seq = 0`).

### API surface

- `GET /api/v1/conversations`, `GET /api/v1/conversations/unread-count`,
  `GET /api/v1/conversations/{id}`, `POST /api/v1/conversations/direct`,
  `GET /api/v1/crews/{id}/conversation`
- `POST|GET /api/v1/conversations/{id}/messages`,
  `DELETE /api/v1/conversations/{id}/messages/{message_id}`
- `PUT /api/v1/conversations/{id}/read`, `PUT|DELETE /api/v1/conversations/{id}/mute`
- `POST /api/v1/realtime/ticket`, `GET /api/v1/realtime` (WebSocket)

## Risks / Trade-offs

- [In-memory send rate limit is per instance] -> effective limit is 30/min x instances;
  acceptable until a shared limiter exists.
- [LISTEN/NOTIFY drops events on reconnect] -> clients catch up via `after_seq`; the gateway
  sends `conversation.updated` hints on resubscribe.
- [Hot crew conversation row] -> at most 20 members, so contention is bounded.
- [Key loss makes history unreadable] -> keys are deployment secrets with documented backup;
  rotation keeps old keys for decryption.

## Migration Plan

Additive; backfills conversations for existing crews. Rollback: goose down drops the new
tables and the `dedup_key` column after deleting message push rows.
