# Design: Trip discovery

## Context

See proposal.md for motivation. The catalogue already lives in `trips`, `trip_departures`,
`trip_interests`, `trip_media`, `trip_outbound_clicks` (migration 00003), and the travel
profile in `travel_profiles` / `travel_profile_interests` (00002). `catalog.Repository.List`
builds trip cards with a lateral "next open departure / min price" join and gates visibility
with `rightsGate`. The published catalogue is small (hundreds to low thousands of trips) and
India-first, so per-request scoring is affordable.

## Goals / Non-Goals

**Goals:**
- One ranking policy in Go that is unit-testable without a database and easy to re-weight.
- Reuse catalogue visibility rules and card shape; no second definition of "visible trip".
- Feed pages that never repeat a trip within one cursor chain.

**Non-Goals:**
- Precomputed per-user feeds, background jobs or caches.
- Cross-instance-exact swipe rate limits (best-effort per instance is acceptable here).

## Decisions

### D1. New `discovery` module, catalogue owns trip visibility

`internal/modules/discovery` (handler, service, repository, ranking) owns swipes, saves and the
feed. It calls two new exported `catalog` functions instead of re-implementing visibility:
`catalog.Repository.FeedCandidates(ctx, now, excludeUserID)` (eligible trips with the inputs
ranking needs) and `catalog.Repository.CardsByIDs(ctx, ids, now)` (cards in caller order), plus
the exported `catalog.CardResponse`. *Alternative:* a discovery-only SQL copy of the visibility
predicate - rejected because rights gating must stay in one place.

### D2. Candidate SQL + Go scoring

One query returns every eligible trip with: interest slugs, travel-style-relevant attributes
(difficulty, duration, country), min upcoming open price per day, next open departure date,
`published_at`, and 30-day popularity (saves + outbound clicks). Exclusions (saved, passed in
30 days) are applied in SQL with `NOT EXISTS`. Go scores candidates, sorts by
`(score DESC, trip_id ASC)`, slices the page after the cursor position and loads cards.
Candidate count is capped at 3000 (newest-published first beyond the cap) and logged when hit.
*Alternative:* scoring in SQL - harder to test, explain and tune.

### D3. Scoring policy (weights sum to 1.0; each signal normalised to [0,1])

| Signal | Weight | Definition |
| --- | --- | --- |
| shared_interests | 0.40 | distinct shared slugs / min(3, user interest count) capped at 1 |
| within_budget | 0.20 | 1 if min price/day <= band ceiling, linear decay to 0 at 2x ceiling |
| travel_style | 0.10 | style-to-trip rules below; 1 if any rule matches |
| departs_soon | 0.15 | 1 within 14 days, linear to 0 at 120 days |
| popular | 0.10 | log1p(30-day saves + clicks) / log1p(max over candidates) |
| new | 0.05 | 1 if published within 14 days, linear to 0 at 60 days |

Budget band ceilings per day (INR): shoestring 1500, budget 3000, mid_range 6000, premium
12000, luxury unlimited. Style rules: adventure -> difficulty difficult/challenging or interest
trekking/adventure_sports; backpacker -> within shoestring/budget ceiling; luxury/comfort ->
price/day >= 6000; slow -> duration >= 6 days; offbeat -> popularity below candidate median;
workation -> duration >= 7 days. Missing inputs contribute 0 (never negative). Gender, age and
DOB are not inputs (the ranking function signature does not accept them).

Match percent (the "96% match" on the card) measures profile fit only, so a trip does not look
like a better personal match just because it departs soon:
`match_percent = round(100 * Σ(weight*signal) / Σ weight)` over only the profile parts the
caller filled in (interests 0.40, budget band 0.20, travel styles 0.10). A caller with interests
only can therefore reach 100; an unset part neither helps nor caps the percent. Ranking still
uses the full score. Reasons are emitted for signals contributing at least 0.5 of their own
maximum, ordered by weighted contribution.

`popular` mode (no interests and no budget band): score = 0.6 * popular + 0.4 * departs_soon;
`match_percent` null; only `popular`, `departs_soon`, `new` reasons.

Weights and ceilings live in one `ranking.go` policy struct; env overrides are not added now.

### D4. Cursor

Base64url JSON `{v:1, u:<user_id hash prefix>, p:<travel_profile updated_at unix or 0>,
t:<snapshot unix seconds>, s:<last score>, id:<last trip id>}`. The snapshot time fixes "today"
and the soonness/freshness reference so scores are reproducible across pages; popularity and
exclusions are re-read (a newly saved/passed trip simply drops out). Keyset: next page starts
strictly after `(s, id)` in `(score DESC, id ASC)`. Mismatched user -> 400; mismatched profile
version -> 409. Cursors older than 24 hours -> 409 (snapshot too stale).

### D5. Swipe and save semantics in one transaction

All saving paths take `pg_advisory_xact_lock(hashtext('saved:'||user_id))` before the cap
count. `maybe` / `interested`: upsert swipe(action) + insert saved trip if absent (original
`saved_at` kept). `skip`: upsert swipe(action=skip, swiped_at=now) + delete saved trip.
`PUT saved` = insert saved (no swipe row). `DELETE saved` = delete saved and any `maybe` /
`interested` swipe row so the trip may return to the feed and stops counting as interested.

### D6b. Interested count

`interested_count` = `count(*) FROM trip_swipes s JOIN users u ON u.id = s.user_id WHERE
s.trip_id = t.id AND s.action = 'interested' AND u.status = 'active' AND u.deleted_at IS NULL`,
added as a lateral subquery to the card and detail queries (partial index below). The
caller's own `saved` / `interested` flags come from the same lateral join keyed by caller.

### D7. Travel DNA

Pure function in `discovery/dna.go`, inputs: interests, styles, group size, budget band, and
the interest slugs plus min price/day of the user's `maybe`/`interested` trips swiped in the
last 180 days (one query, capped at the 200 most recent).

| Dimension | Interests | Other declared signals |
| --- | --- | --- |
| adventure | trekking, camping, water_sports, cycling, road_trips | style adventure or offbeat +0.25 |
| nature | mountains, beaches, wildlife, camping, trekking | - |
| culture | heritage, architecture, museums, spirituality, festivals, local_culture, art | style slow +0.25 |
| food | street_food, fine_dining, cafes | - |
| social | nightlife, festivals, music | group_size large 1.0, medium 0.5 (max with interests) |
| photography | photography, wildlife | - |
| budget | - | band shoestring 1.0, budget 0.8, mid_range 0.5, premium 0.25, luxury 0.1; style backpacker +0.2 |

Declared part per dimension = min(1, matched interests / 2 + bonuses). Behaviour part = share
of positive-swipe trips tagged with any of the dimension's interests (budget: share with min
price/day <= 3000 INR). With N >= 5 positive swipes:
`score = round(100 * (0.6*declared + 0.4*behaviour))`, else `round(100*declared)`.
`based_on_swipes` = N when N >= 5, else 0.

### D6. Rate limit

Reuse `ratelimit.Limiter` keyed `swipe:<user_id>` (300/hour) inside the handler. Per-instance
memory; acceptable for an abuse brake. Disabled with the existing `RATE_LIMIT_ENABLED`.

### SQL schema (migration 00004_trip_discovery.sql)

```sql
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
-- Travel DNA behaviour (recent positive swipes per user).
CREATE INDEX trip_swipes_positive ON trip_swipes (user_id, swiped_at DESC) WHERE action IN ('maybe', 'interested');

CREATE TABLE saved_trips (
    user_id  UUID        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    trip_id  UUID        NOT NULL REFERENCES trips (id) ON DELETE CASCADE,
    saved_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (user_id, trip_id)
);
-- Saved list keyset order.
CREATE INDEX saved_trips_by_user ON saved_trips (user_id, saved_at DESC, trip_id DESC);
-- 30-day popularity (clicks already indexed by trip_outbound_clicks_by_trip).
CREATE INDEX saved_trips_by_trip_recent ON saved_trips (trip_id, saved_at);
```

Down migration drops both tables.

### API surface

- `GET /api/v1/feed?limit&cursor` -> `{mode, trips: [FeedCard], next_cursor}`;
  `FeedCard = TripCard + interested_count + match {match_percent, reasons[], shared_interests[]}`.
- `POST /api/v1/trips/{id}/swipe` `{action: skip|maybe|interested}` -> `{action, saved, interested}`.
- `PUT|DELETE /api/v1/users/me/saved-trips/{trip_id}` -> 204.
- `GET /api/v1/users/me/saved-trips?limit&cursor` -> `{trips: [TripCard + saved_at + bookable + interested], next_cursor}`.
- `GET /api/v1/users/me/travel-dna` -> `{dimensions: [{key, score}], based_on_swipes}`.
- `TripDetail.saved`, `TripDetail.interested`, `TripDetail.interested_count` (additive).

## Risks / Trade-offs

- [Per-request scoring cost grows with catalogue size] -> candidate cap + log; revisit with a
  materialised popularity table when candidates regularly exceed 3000.
- [Popularity drifts between pages] -> keyset on the snapshot score may skip or repeat at most
  a boundary trip; repeats are prevented by excluding IDs at or before the cursor position.
- [In-memory swipe limiter is per instance] -> acceptable abuse brake; durable limits are used
  where they matter (waves, Phase 6).
- [Hand-tuned weights] -> isolated policy with table-driven tests documenting intended order.

## Migration Plan

Additive migration only; rollback via goose down (drops the new tables). No backfill.
