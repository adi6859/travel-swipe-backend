-- +goose Up
-- Trip plans, blocks and reports: the basis for traveller matching and safety.

CREATE TABLE trip_plans (
    id           UUID        PRIMARY KEY,
    user_id      UUID        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    trip_id      UUID        NOT NULL REFERENCES trips (id) ON DELETE CASCADE,
    departure_id UUID        NULL REFERENCES trip_departures (id) ON DELETE SET NULL,
    month        DATE        NULL,
    start_date   DATE        NOT NULL,
    end_date     DATE        NOT NULL,
    stage        TEXT        NOT NULL,
    visible      BOOLEAN     NOT NULL DEFAULT false,
    created_at   TIMESTAMPTZ NOT NULL,
    updated_at   TIMESTAMPTZ NOT NULL,
    CONSTRAINT trip_plans_one_per_trip UNIQUE (user_id, trip_id),
    CONSTRAINT trip_plans_stage_valid CHECK (stage IN ('interested', 'booked')),
    CONSTRAINT trip_plans_dates_valid CHECK (end_date >= start_date),
    CONSTRAINT trip_plans_month_first_day CHECK (month IS NULL OR date_trunc('month', month) = month)
);
CREATE INDEX trip_plans_visible_by_trip ON trip_plans (trip_id, end_date) WHERE visible;
CREATE INDEX trip_plans_by_user ON trip_plans (user_id, start_date, trip_id);

CREATE TABLE user_blocks (
    blocker_id UUID        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    blocked_id UUID        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    reason     TEXT        NULL,
    created_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (blocker_id, blocked_id),
    CONSTRAINT user_blocks_not_self CHECK (blocker_id <> blocked_id),
    CONSTRAINT user_blocks_reason_length CHECK (reason IS NULL OR char_length(reason) <= 200)
);
CREATE INDEX user_blocks_by_blocked ON user_blocks (blocked_id, blocker_id);
CREATE INDEX user_blocks_list ON user_blocks (blocker_id, created_at DESC, blocked_id DESC);

-- target_user_id is the accountable user (target_id itself for user reports).
CREATE TABLE user_reports (
    id                UUID        PRIMARY KEY,
    reporter_id       UUID        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    target_type       TEXT        NOT NULL,
    target_id         UUID        NOT NULL,
    target_user_id    UUID        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    reason            TEXT        NOT NULL,
    details           TEXT        NULL,
    status            TEXT        NOT NULL DEFAULT 'open',
    resolution_action TEXT        NULL,
    resolution_note   TEXT        NULL,
    resolved_at       TIMESTAMPTZ NULL,
    created_at        TIMESTAMPTZ NOT NULL,
    CONSTRAINT user_reports_target_type_valid CHECK (target_type IN ('user')),
    CONSTRAINT user_reports_reason_valid CHECK (reason IN ('spam', 'harassment', 'inappropriate_content',
        'fake_profile', 'scam', 'safety_concern', 'underage', 'other')),
    CONSTRAINT user_reports_status_valid CHECK (status IN ('open', 'actioned', 'dismissed')),
    CONSTRAINT user_reports_details_length CHECK (details IS NULL OR char_length(details) <= 1000),
    CONSTRAINT user_reports_resolution_pair CHECK ((status = 'open') = (resolved_at IS NULL))
);
CREATE UNIQUE INDEX user_reports_one_open ON user_reports (reporter_id, target_type, target_id) WHERE status = 'open';
CREATE INDEX user_reports_open_by_target ON user_reports (target_user_id, created_at) WHERE status = 'open';
CREATE INDEX user_reports_queue ON user_reports (status, created_at);
CREATE INDEX user_reports_by_reporter ON user_reports (reporter_id, created_at);

-- +goose Down
DROP TABLE IF EXISTS user_reports;
DROP TABLE IF EXISTS user_blocks;
DROP TABLE IF EXISTS trip_plans;
