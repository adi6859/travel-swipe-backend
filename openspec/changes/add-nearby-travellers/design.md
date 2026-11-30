# Design: Nearby travellers

## Context

See proposal.md. Available after Phases 5-6: complete-profile rule, `safety.NotBlockedSQL` and
`MatchingPausedSQL`, `matching.Compatibility`, active visible `trip_plans`, waves for "Wave"
buttons, and the sweeper. PostgreSQL has no PostGIS in the dev stack, and India-scale nearby
queries are small (radius at most 20 km). Krozd's proximity pipeline (H3 cells in Redis,
ring lookup, encounters within ~350 m) is the reference for cell handling; its encounter
("crossed paths") model is out of scope here.

## Goals / Non-Goals

**Goals:**
- Exact coordinates never persist anywhere (DB, logs, responses, errors).
- Results that are useful at 2-20 km but cannot pinpoint someone below ~1 km.

**Non-Goals:**
- Sub-kilometre accuracy, background tracking, PostGIS.

## Decisions

### D1. H3 cells instead of coordinates

The handler converts the point to an H3 resolution-8 cell (`github.com/uber/h3-go/v4`, about
0.74 km² per hexagon, roughly 1 km across) and keeps only that cell, stored as `BIGINT`. This
follows Krozd's location pipeline (H3 bucketing, ring lookup around the caller's cell) but at a
coarser resolution, and unlike Krozd no coordinates are kept anywhere, not even with a TTL.
The request body is never logged (the request logger already omits bodies), the response does
not echo the cell, and validation errors name the field only. Cell centre = `CellToLatLng`.
h3-go is pure Go since v4.6 (earlier v4 releases, as used by Krozd, needed cgo), so the
static `CGO_ENABLED=0` build is unchanged.

### D2. Ring lookup, distance in Go

The caller's cell is expanded with `GridDisk(cell, k)`, where `k = ceil(radius / 0.6 km) + 1`
(0.6 km is below the ~0.8 km spacing of adjacent cell centres), about 3,800 cells at 20 km; a
test checks across India that no cell outside the disk is within the radius. SQL selects fresh
candidates with `h3_cell = ANY($cells)` plus the safety and settings filters. Go computes the
great-circle distance between cell centres, rounds it with `max(1, round(d))`, and applies each
candidate's reach (2/5/10/20 km from `distance_visibility`) as `d <= min(radius, reach)`.

### D3. Ordering and cursor

Go computes compatibility, sorts by
`(distance_bucket ASC NULLS LAST, match_percent DESC, user_id ASC)` and slices after the cursor.
Cursors use `pagecursor` with a scope of caller, radius and filters (mismatch -> 400); the
caller's cell travels in the cursor position so a move gives 409 `location_changed`.
Candidate cap 2000 per query (most recently located first).

### D3a. Module boundaries

`nearby` selects candidates itself (its tables plus `safety.NotBlockedSQL`,
`safety.MatchingPausedSQL`, active user, complete profile) and loads their profiles through
`matching.Repository.Travellers`, scoring with `matching.Compatible`. Hidden interests are
blanked before scoring; trip filters require `show_common_trips`.

### D4. Map fuzzing

Offset = HMAC-SHA256(server secret `NEARBY_PIN_SECRET`, user_id || IST date) mapped to a bearing
and a distance up to 500 m, applied to the cell centre. Deterministic per day, unpredictable to
clients, and never equal to a reported point.

### D5. Limits

`ratelimit.Limiter` keyed by user: location updates 1/60 s, list+map 60/hour combined. As in
Krozd's same-cell skip, an update whose cell equals the stored cell and whose stored
`updated_at` is under 10 minutes old is accepted without writing.

### SQL schema (migration 0000N_nearby_travellers.sql)

```sql
CREATE TABLE user_locations (
    user_id    UUID        PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    h3_cell    BIGINT      NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    CONSTRAINT user_locations_cell_positive CHECK (h3_cell > 0)
);
CREATE INDEX user_locations_cells ON user_locations (h3_cell, updated_at);

CREATE TABLE nearby_settings (
    user_id             UUID        PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    discoverable        BOOLEAN     NOT NULL DEFAULT false,
    distance_visibility TEXT        NOT NULL DEFAULT 'nearby_only',
    show_interests      BOOLEAN     NOT NULL DEFAULT true,
    show_common_trips   BOOLEAN     NOT NULL DEFAULT true,
    updated_at          TIMESTAMPTZ NOT NULL,
    CONSTRAINT nearby_settings_visibility_valid CHECK (distance_visibility IN ('nearby_only', 'within_5km', 'within_10km', 'hidden'))
);
CREATE INDEX nearby_settings_discoverable ON nearby_settings (user_id) WHERE discoverable;
```

The migration takes the next free number when applied (00007 if it follows waves).
The Go code checks that a stored cell is a valid resolution-8 cell before using it.

### API surface

- `PUT|DELETE /api/v1/users/me/location`
- `GET|PATCH /api/v1/users/me/nearby-settings`
- `GET /api/v1/nearby?radius_km&filter&interest&trip_id&limit&cursor`
- `GET /api/v1/nearby/map?radius_km`

## Risks / Trade-offs

- [Cell boundary: two people 50 m apart in adjacent cells show 1 km] -> acceptable; privacy
  over precision.
- [New geo dependency] -> h3-go v4.6+ is pure Go, so `deploy/Dockerfile` keeps its static,
  cross-compiled `CGO_ENABLED=0` build; pinning below v4.6 would reintroduce cgo.
- [Repeated queries while moving could narrow a position] -> 60/hour limit, whole-km rounding
  and cell-centre distances bound what can be learned to the ~1 km cell.
- [Self-reported location can be spoofed] -> no trust is placed in it beyond discovery; reports
  and blocks still apply.
- [Per-instance in-memory limits] -> same trade-off as other limits.

## Migration Plan

Additive tables. Rollback drops both tables; no other data depends on them.
