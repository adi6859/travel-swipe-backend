-- +goose Up
-- Trip discovery: the swipe deck's per-user state. A swipe row holds the
-- caller's current action on a trip (one row per user and trip); saved trips
-- are the user's private keep list. Both are owner-scoped and never exposed
-- per user; only the aggregate interested count is shown on trips.

CREATE TABLE trip_swipes (
    user_id   UUID        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    trip_id   UUID        NOT NULL REFERENCES trips (id) ON DELETE CASCADE,
    action    TEXT        NOT NULL,
    swiped_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (user_id, trip_id),
    CONSTRAINT trip_swipes_action_valid CHECK (action IN ('skip', 'maybe', 'interested'))
);

-- Feed exclusion of recent skips.
CREATE INDEX trip_swipes_recent_skip ON trip_swipes (user_id, swiped_at) WHERE action = 'skip';
-- interested_count per trip.
CREATE INDEX trip_swipes_interested ON trip_swipes (trip_id) WHERE action = 'interested';
-- Travel DNA behaviour: a user's recent positive swipes.
CREATE INDEX trip_swipes_positive ON trip_swipes (user_id, swiped_at DESC) WHERE action IN ('maybe', 'interested');

CREATE TABLE saved_trips (
    user_id  UUID        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    trip_id  UUID        NOT NULL REFERENCES trips (id) ON DELETE CASCADE,
    saved_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (user_id, trip_id)
);

-- Saved list keyset order.
CREATE INDEX saved_trips_by_user ON saved_trips (user_id, saved_at DESC, trip_id DESC);
-- 30-day popularity (clicks are already indexed by trip_outbound_clicks_by_trip).
CREATE INDEX saved_trips_by_trip_recent ON saved_trips (trip_id, saved_at);

-- +goose Down
DROP TABLE IF EXISTS saved_trips;
DROP TABLE IF EXISTS trip_swipes;
