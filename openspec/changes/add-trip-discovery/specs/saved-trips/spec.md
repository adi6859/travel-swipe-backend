# Spec Delta

## Purpose

A user's private list of trips they want to keep, filled by `maybe` or `interested` swipes in
the feed or by saving from trip detail, and the base signal for later matching and crews.

## ADDED Requirements

### Requirement: Save a trip

`PUT /api/v1/users/me/saved-trips/{trip_id}` (authenticated) SHALL save a published trip for the
caller and return `204`. Saving an already saved trip SHALL return `204` and keep the original
saved time.

#### Scenario: Save from trip detail

- **WHEN** the caller saves a published trip
- **THEN** the response is `204` and the trip is listed in saved trips

#### Scenario: Save a hidden trip

- **WHEN** the trip is unknown, a draft, hidden or expired
- **THEN** the response is `404 not_found` for unknown, draft or hidden trips and `409 conflict` for expired trips

### Requirement: Unsave a trip

`DELETE /api/v1/users/me/saved-trips/{trip_id}` (authenticated) SHALL remove the trip from the
caller's saved trips and return `204`, also when it was not saved. Unsaving SHALL clear a
`maybe` or `interested` swipe and SHALL NOT record a skip, so the trip may return to the feed.

#### Scenario: Unsave twice

- **WHEN** the caller unsaves the same trip twice
- **THEN** both responses are `204`

### Requirement: Cap saved trips

A user SHALL have at most 500 saved trips; saving, or swiping `maybe` or `interested`, beyond
the cap SHALL return `409 conflict` without recording the swipe.

#### Scenario: Cap reached

- **WHEN** a user with 500 saved trips swipes `interested` on another trip
- **THEN** the response is `409 conflict` and saved trips still has 500 entries

### Requirement: List saved trips

`GET /api/v1/users/me/saved-trips` (authenticated) SHALL return the caller's saved trips newest
saved first (ties by trip ID), 1-50 per page (default 20), each as a trip card with `saved_at`
and `bookable`, plus an opaque `next_cursor` bound to the caller.

#### Scenario: Page through saved trips

- **WHEN** a user with 45 saved trips requests pages of 20
- **THEN** three pages return 20, 20 and 5 trips with no duplicates, and the last page has `next_cursor: null`

#### Scenario: Cursor from another user

- **WHEN** a cursor issued to another user is sent
- **THEN** the response is `400 invalid_argument` with `details.cursor`

### Requirement: Show saved trips that changed status

Saved trips that expired SHALL stay listed with `bookable: false`. Saved trips that became
draft or hidden SHALL be omitted from the list but kept, and SHALL reappear if published again.

#### Scenario: Source loses publish rights

- **WHEN** a saved trip moves to draft because its source lost publish rights
- **THEN** it is absent from saved trips, and it is listed again with its original `saved_at` once republished

### Requirement: Keep saved trips private

Saved trips SHALL be visible only to their owner; no endpoint SHALL reveal which users saved a
trip. Aggregate save counts SHALL be used only for ranking and SHALL NOT be returned per
trip; the separate `interested_count` is defined by the trip feed.

#### Scenario: Another user's saved list

- **WHEN** any client requests saved trips
- **THEN** only the authenticated caller's saved trips are returned
