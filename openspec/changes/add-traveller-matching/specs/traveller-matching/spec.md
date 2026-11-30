# Spec Delta

## Purpose

Shows a traveller the other visible travellers planning the same trip, departure or month,
ranked by explainable travel-profile compatibility, so they can find people to travel with.

## ADDED Requirements

### Requirement: Matching is reciprocal

Co-traveller and Travel Match results SHALL be available only to a caller who is visible on a
relevant plan: co-travellers for a trip require the caller's active plan on that trip with
`visible_to_co_travellers: true`, otherwise `403 forbidden`.

#### Scenario: Hidden caller asks for co-travellers

- **WHEN** a caller whose plan on the trip is not visible lists co-travellers
- **THEN** the response is `403 forbidden` and no traveller data is returned

#### Scenario: No plan on the trip

- **WHEN** a caller with no plan on the trip lists co-travellers
- **THEN** the response is `403 forbidden`

### Requirement: List co-travellers on a trip

`GET /api/v1/trips/{id}/co-travellers` (authenticated) SHALL return other users with an
active, visible plan on the trip, each with a public traveller card, their plan (departure
dates or month, stage) and `compatibility`, plus `total` matching the same filters.

#### Scenario: Same departure first

- **WHEN** the caller planned the 12 Dec departure and others planned 12 Dec, 19 Dec and "December"
- **THEN** the 12 Dec travellers are listed before the others

### Requirement: Order co-travellers

Co-travellers SHALL be ordered by: same departure as the caller, then overlapping dates (an
overlapping departure, or a month containing the caller's start date), then compatibility
score descending, then most recently updated plan, then user ID. Pages SHALL hold 1-50
(default 20) with an opaque cursor bound to the caller, trip and filters.

#### Scenario: Cursor reused on another trip

- **WHEN** a co-traveller cursor is sent for a different trip or different filters
- **THEN** the response is `400 invalid_argument` with `details.cursor`

### Requirement: Travel Match across plans

`GET /api/v1/users/me/matches` (authenticated) SHALL list each other user at most once who has an
active visible plan overlapping any of the caller's active visible plans (same departure, or
same trip with overlapping dates), with the shared trips and compatibility, ordered by number
of overlapping plans, then compatibility, then user ID.

#### Scenario: Two shared trips

- **WHEN** another traveller overlaps the caller on two trips
- **THEN** they appear once, with both trips in `shared_plans`

#### Scenario: Caller has no visible plans

- **WHEN** none of the caller's active plans is visible
- **THEN** the response is `200` with an empty list and `reason: no_visible_plans`

### Requirement: Explain compatibility

`compatibility` SHALL contain `match_percent` (integer 0-100), shared interests, shared
languages, shared travel styles, and reason codes from `shared_interests`, `shared_languages`,
`similar_budget`, `same_pace`, `shared_styles`, `habits_compatible`. Without a shared language
`match_percent` SHALL be at most 64.

#### Scenario: No shared language

- **WHEN** two travellers have identical profiles except that they share no language
- **THEN** their `match_percent` is 64

#### Scenario: Identical profiles

- **WHEN** two travellers have identical, fully filled travel profiles
- **THEN** their `match_percent` is 100

### Requirement: Compatibility excludes protected attributes

Compatibility and ordering SHALL NOT use gender, age, date of birth, home city or phone
number. Filters MAY narrow results by these only as specified in the filter requirement.

#### Scenario: Gender change

- **WHEN** a co-traveller changes only their gender
- **THEN** their `match_percent` and position relative to other travellers are unchanged

### Requirement: Filter co-travellers

Both lists SHALL accept `min_age` and `max_age` (18-100, min not above max) and `women_only`.
`women_only=true` SHALL be accepted only from callers whose profile gender is `female`
(otherwise `403 forbidden`) and SHALL return only travellers whose gender is `female`.

#### Scenario: Women-only by a female caller

- **WHEN** a caller with gender `female` sends `women_only=true`
- **THEN** only travellers with gender `female` are returned

#### Scenario: Women-only by another caller

- **WHEN** a caller whose gender is not `female` sends `women_only=true`
- **THEN** the response is `403 forbidden`

#### Scenario: Inverted age range

- **WHEN** `min_age` is greater than `max_age`
- **THEN** the response is `400 invalid_argument` with `details.min_age`

### Requirement: Exclude unsafe or ineligible travellers

Matching results SHALL exclude the caller, users in a block relationship with the caller in
either direction, suspended or deleted users, users whose matching visibility is paused by
reports, and plans that are not active.

#### Scenario: Blocked traveller

- **WHEN** either user has blocked the other
- **THEN** neither appears in the other's co-traveller, Travel Match results or `total`
