# Design: Traveller matching and safety baseline

## Context

See proposal.md. Users, profiles and sessions exist (00001), travel profiles (00002) and the
catalogue with departures (00003); Phase 4 adds saved trips (00004). Suspension columns
(`users.status`, `suspended_at`, `suspension_reason`) and the session revoke reason
`suspended` already exist but nothing sets them. The auth middleware already rejects
revoked sessions and inactive users. Gin is the router; Krozd (Echo) code is reference only.

## Goals / Non-Goals

**Goals:**
- One block rule used by every people query (SQL helper + Go checker), so later phases cannot
  forget it.
- Matching reads that are a single indexed query per page; compatibility is a pure function.
- Admin moderation that reuses existing session revocation.

**Non-Goals:**
- Precomputed match tables, background matching jobs, or notifications (Phase 8).
- Reports on crews/messages (added by the crews and messaging changes).

## Decisions

### D1. Modules

- `internal/modules/plans`: plan CRUD and listing.
- `internal/modules/matching`: co-travellers, Travel Match, `compatibility.go` (pure).
- `internal/modules/safety`: blocks, reports, `Checker` (`EitherBlocked(ctx, a, b)`),
  `NotBlockedSQL(viewerArg, otherCol string) string`, `MatchingPausedSQL(userCol) string`,
  admin report/suspension handlers.
- `internal/modules/matching` also serves `GET /api/v1/users/:id` (public profile + viewer
  context), because the viewer context needs compatibility, shared plans, blocks and Travel
  DNA; keeping it out of `users` avoids `users` depending on those modules. Gin >= 1.8
  resolves `/users/me` vs `/users/:id`; a router test pins this.
- `internal/platform/pagecursor`: opaque keyset cursors bound to a scope (caller, trip,
  filters), shared by blocks, plans and matching.

*Alternative:* put blocks inside `users` - rejected; safety rules are consumed by many modules
and must not depend on the users handler.

### D2. Plan dates are stored, departure dates are preferred at read time

A plan stores `start_date`/`end_date` (month plans: first and last day of month). For
departure plans, reads use `COALESCE(d.start_date, p.start_date)` from `trip_departures` so
provider date corrections flow through; the stored copy keeps a plan meaningful if the
departure row is later marked removed. Active = `end_date >= today IST`.

### D3. Compatibility (weights sum to 1.0)

| Signal | Weight | Definition |
| --- | --- | --- |
| shared_interests | 0.35 | Jaccard of interest sets |
| shared_languages | 0.15 | 1 if any language shared |
| shared_styles | 0.15 | shared / min(len a, len b), 0 if either empty |
| similar_budget | 0.15 | 1 - abs(band index diff) / 4; 0 if either missing |
| same_pace | 0.10 | equal 1, adjacent 0.5, else 0 |
| habits_compatible | 0.10 | mean over smoking, drinking: 0 when one is `never` and the other `regularly`, else 1; missing counts 1 |

`match_percent = round(100 * score)`, but capped at 64 when no language is shared (two people
who cannot talk to each other should never look like a top match). Reason codes are emitted for signals at >= 0.5 of their own maximum. The function signature
takes only the two travel profiles, so protected attributes cannot leak in. Ordering within a
page uses the numeric score computed in Go after SQL returns candidates ordered by the
date-overlap tier; pages use keyset `(tier, score, updated_at, user_id)` held in the cursor.

### D4. Candidate query

Co-travellers: one query over `trip_plans p` for the trip with `p.visible AND p.end_date >=
today`, joined to `users` (`status='active' AND deleted_at IS NULL`), `user_profiles`
(age filters via `date_of_birth`, women-only via `gender`), travel profile and interests
(aggregated), with `NotBlockedSQL` and `NOT MatchingPausedSQL`. Tier computed in SQL:
0 same departure, 1 overlapping dates, 2 other. Candidates per trip are capped at 2000.
Travel Match: same predicates, self-joining the caller's visible active plans, grouped by user.

### D5. Report-based pause is computed, not stored

`MatchingPausedSQL(u)` = `(SELECT count(DISTINCT reporter_id) FROM user_reports r WHERE
r.target_user_id = u AND r.status = 'open' AND r.created_at > now() - interval '7 days') >= 3`.
No denormalised flag to drift; resolving reports lifts the pause automatically. Thresholds are
constants in `safety`.

### D6. Suspension reuses auth revocation

Admin suspend runs in one transaction: `users.status='suspended'`, `suspended_at`,
`suspension_reason`, then revokes all active sessions with reason `admin` via the auth store.
Unsuspend sets `status='active'` and clears suspension fields; it does not restore sessions.

### D7. Rate limits

Reports: durable count (`created_at > now()-24h`) checked in the insert transaction (20/day).
Plans and blocks have caps (20 active plans, 2000 blocks) enforced with per-user advisory locks.

### SQL schema (migration 00005_traveller_matching.sql)

```sql
CREATE TABLE trip_plans (
    id                  UUID        PRIMARY KEY,
    user_id             UUID        NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    trip_id             UUID        NOT NULL REFERENCES trips (id) ON DELETE CASCADE,
    departure_id        UUID        NULL REFERENCES trip_departures (id) ON DELETE SET NULL,
    month               DATE        NULL,
    start_date          DATE        NOT NULL,
    end_date            DATE        NOT NULL,
    stage               TEXT        NOT NULL,
    visible             BOOLEAN     NOT NULL DEFAULT false,
    created_at          TIMESTAMPTZ NOT NULL,
    updated_at          TIMESTAMPTZ NOT NULL,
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
```

`target_user_id` is the accountable user (equal to `target_id` for user reports); later
changes widen `target_type` and fill `target_user_id` with the crew owner or message sender.

### API surface

- `PUT|DELETE /api/v1/trips/{id}/plan`, `GET /api/v1/users/me/plans?when&limit&cursor`
- `GET /api/v1/trips/{id}/co-travellers?min_age&max_age&women_only&limit&cursor`
- `GET /api/v1/users/me/matches?min_age&max_age&women_only&limit&cursor`
- `GET /api/v1/users/{id}`
- `POST /api/v1/users/me/blocks`, `GET /api/v1/users/me/blocks`, `DELETE /api/v1/users/me/blocks/{user_id}`
- `POST /api/v1/reports`
- `GET /admin/v1/reports`, `POST /admin/v1/reports/{id}/resolve`,
  `POST /admin/v1/users/{id}/suspend|unsuspend`

## Risks / Trade-offs

- [Computed pause query cost] -> partial index on open reports; revisit with a flag column if
  report volume grows.
- [Women-only relies on self-declared gender] -> documented limitation; verification is out of
  scope; reports with `fake_profile` feed the admin queue.
- [Go-side scoring within SQL tiers] -> candidate cap per trip; cursor stores the score so
  pagination is stable even if profiles change mid-session (minor drift accepted).
- [Departure deleted by provider] -> `ON DELETE SET NULL` plus stored dates keep the plan.

## Migration Plan

Additive migration; goose down drops the three tables. Existing users remain `active`.
