# Design: Waves and connections

## Context

See proposal.md. Phase 5 provides `user_blocks`, `safety.NotBlockedSQL`, the block service and
`GET /api/v1/users/{id}`. Krozd's intent model is generic (multi-stage, many types); travel
needs only one 1:1 type, so a dedicated `waves` table is simpler and keeps constraints tight.

## Goals / Non-Goals

**Goals:**
- Concurrency-safe pair semantics (two simultaneous waves become one match, never two waves).
- Durable limits counted from the database, not process memory.

**Non-Goals:**
- Generic multi-stage approvals (crew join requests get their own model in Phase 7).
- Event emission for notifications (added by the notifications change).

## Decisions

### D1. Pair lock for every wave/connection write

All wave and connection writes for users `a`,`b` take
`pg_advisory_xact_lock(hashtextextended('pair:' || least(a,b) || ':' || greatest(a,b), 0))`
first. Inside the lock: re-check blocks, connection, reverse pending wave (-> match), own
pending wave (-> idempotent 200), cooldown, quotas. A partial unique index backs the rule.
*Alternative:* rely only on the unique index and retry on 23505 - rejected, because the
reverse-wave case needs a different outcome (match), not an error.

### D2. Expiry: computed on read plus sweeper

Reads treat `status='pending' AND expires_at <= now()` as expired. A sweeper goroutine (every
10 minutes, `FOR UPDATE SKIP LOCKED`, batches of 500) persists `status='expired'` so the
partial unique index frees the pair. Wave creation also expires the pair's stale pending wave
inside the lock, so correctness never depends on the sweeper.

### D3. Decline privacy

Sender-facing projection maps `declined` to `pending` while `now() < expires_at`, then to
`expired`. `responded_at` records when the recipient answered. Everything the sender can
observe treats a live declined wave as pending: re-waving returns it (200), it counts toward
the pending cap, cancelling it works, and the cooldown runs to `expires_at + 30 days` for
declined and expired waves alike, so a decline cannot be inferred from timing. A reverse wave
over a live declined wave completes the match, because its sender still sees it as pending.
The per-recipient limit (3 per 30 days) bounds cancel-and-resend loops.

### D4. Connections stored once per pair

`connections(user_low, user_high)` with `user_low < user_high`. Listing for a user unions both
sides through an expression index-friendly query
(`WHERE user_low = $1 UNION ALL ... WHERE user_high = $1`). Mutual count: intersect the two
users' connection sets with block exclusion relative to the viewer.

### D5. Block side effects

`safety` block transaction calls a `social` hook (interface injected at wiring) that cancels
pending waves both ways and deletes the connection, under the pair lock. Unblock restores
nothing (Krozd rule).

### D6. Sweeper hosting

Runs in the API process. Each tick runs in a transaction that first takes
`pg_try_advisory_xact_lock(hashtext('sweeper:waves'))`; if another instance holds it the tick
is skipped. A transaction-scoped lock suits the connection pool (a session lock would need a
pinned connection). It stops on shutdown context cancellation.

### D7. Module boundaries

`social` imports `matching` (traveller cards, compatibility for the match screen) and
`safety` (block SQL). `matching` defines a `RelationReader` interface for
`viewer.connection_status` and `viewer.mutual_connections` that `social` implements, and
`safety` defines a `BlockHook` that `social` implements, so neither imports `social`.

### SQL schema (migration 00006_social_waves.sql)

```sql
CREATE TABLE waves (
    id           UUID        PRIMARY KEY,
    sender_id    UUID        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    recipient_id UUID        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    trip_id      UUID        NULL REFERENCES trips (id) ON DELETE SET NULL,
    note         TEXT        NULL,
    status       TEXT        NOT NULL DEFAULT 'pending',
    created_at   TIMESTAMPTZ NOT NULL,
    expires_at   TIMESTAMPTZ NOT NULL,
    responded_at TIMESTAMPTZ NULL,
    CONSTRAINT waves_not_self CHECK (sender_id <> recipient_id),
    CONSTRAINT waves_status_valid CHECK (status IN ('pending', 'matched', 'declined', 'cancelled', 'expired')),
    CONSTRAINT waves_note_length CHECK (note IS NULL OR char_length(note) <= 140)
);
-- At most one pending wave per unordered pair.
CREATE UNIQUE INDEX waves_one_pending_per_pair
    ON waves (LEAST(sender_id, recipient_id), GREATEST(sender_id, recipient_id)) WHERE status = 'pending';
CREATE INDEX waves_received ON waves (recipient_id, created_at DESC, id DESC) WHERE status = 'pending';
CREATE INDEX waves_sent ON waves (sender_id, created_at DESC, id DESC);
CREATE INDEX waves_pair ON waves (sender_id, recipient_id, created_at DESC);
CREATE INDEX waves_expiry ON waves (expires_at) WHERE status = 'pending';

CREATE TABLE connections (
    user_low     UUID        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    user_high    UUID        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    trip_id      UUID        NULL REFERENCES trips (id) ON DELETE SET NULL,
    connected_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (user_low, user_high),
    CONSTRAINT connections_ordered CHECK (user_low < user_high)
);
CREATE INDEX connections_by_high ON connections (user_high, connected_at DESC);
CREATE INDEX connections_by_low ON connections (user_low, connected_at DESC);
```

### API surface

- `POST /api/v1/users/{id}/waves` `{trip_id?, note?}` -> 201 wave | 200 matched/existing
- `POST /api/v1/waves/{id}/accept` -> 200 `{connection}`; `POST /api/v1/waves/{id}/decline` -> 204
- `DELETE /api/v1/waves/{id}` -> 204
- `GET /api/v1/waves/received`, `GET /api/v1/waves/sent`
- `GET /api/v1/users/me/connections?q&limit&cursor`, `DELETE /api/v1/users/me/connections/{user_id}`
- `GET /api/v1/users/{id}` adds `viewer.connection_status`, `viewer.mutual_connections`

## Risks / Trade-offs

- [Advisory-lock contention for celebrities] -> per-pair locks only; daily quota caps fan-in.
- [Sweeper lag] -> correctness enforced on read and inside the creation lock.
- [Mutual count cost] -> bounded by 5000 connections; computed only on profile reads.

## Migration Plan

Additive migration; goose down drops both tables.
