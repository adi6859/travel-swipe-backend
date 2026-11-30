-- +goose Up
-- Only the H3 resolution-8 cell (~1 km) of a reported location is kept; raw
-- coordinates never reach the database.
CREATE TABLE user_locations (
    user_id    UUID        PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    h3_cell    BIGINT      NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    CONSTRAINT user_locations_cell_positive CHECK (h3_cell > 0)
);
CREATE INDEX user_locations_cells ON user_locations (h3_cell, updated_at);
CREATE INDEX user_locations_updated ON user_locations (updated_at);

CREATE TABLE nearby_settings (
    user_id             UUID        PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    discoverable        BOOLEAN     NOT NULL DEFAULT false,
    distance_visibility TEXT        NOT NULL DEFAULT 'nearby_only',
    show_interests      BOOLEAN     NOT NULL DEFAULT true,
    show_common_trips   BOOLEAN     NOT NULL DEFAULT true,
    updated_at          TIMESTAMPTZ NOT NULL,
    CONSTRAINT nearby_settings_visibility_valid
        CHECK (distance_visibility IN ('nearby_only', 'within_5km', 'within_10km', 'hidden'))
);
CREATE INDEX nearby_settings_discoverable ON nearby_settings (user_id) WHERE discoverable;

-- +goose Down
DROP TABLE nearby_settings;
DROP TABLE user_locations;
