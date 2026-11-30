-- +goose Up
-- Waves (consent-based interest signals) and the connections they create.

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
    CONSTRAINT waves_note_length CHECK (note IS NULL OR char_length(note) <= 140),
    CONSTRAINT waves_expiry_after_creation CHECK (expires_at > created_at)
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

-- +goose Down
DROP TABLE IF EXISTS connections;
DROP TABLE IF EXISTS waves;
