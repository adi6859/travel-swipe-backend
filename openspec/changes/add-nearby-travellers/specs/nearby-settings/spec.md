# Spec Delta

## Purpose

Lets a traveller share an approximate location and decide whether, how far away and with what
details other travellers can find them nearby.

## ADDED Requirements

### Requirement: Report approximate location

`PUT /api/v1/users/me/location` (authenticated) with `latitude` (-90..90) and `longitude`
(-180..180) SHALL store only the H3 resolution-8 cell (~1 km) containing the point and return `204`. Raw
coordinates SHALL NOT be stored, logged or returned. Updates SHALL be limited to 1 per 60
seconds per user (`429`).

#### Scenario: Location stored coarsely

- **WHEN** the app reports a precise location
- **THEN** only the H3 cell is stored and no response or log contains the reported coordinates or the cell

#### Scenario: Out of range

- **WHEN** `latitude` is 91
- **THEN** the response is `400 invalid_argument` with `details.latitude`

### Requirement: Location goes stale

A location older than 24 hours SHALL be ignored for nearby discovery, and locations older than
7 days SHALL be deleted.

#### Scenario: Stale location

- **WHEN** a discoverable user last reported their location 25 hours ago
- **THEN** they do not appear in anyone's nearby results

### Requirement: Clear location

`DELETE /api/v1/users/me/location` (authenticated) SHALL delete the stored location and return `204`
in every case; the user SHALL disappear from nearby results immediately.

#### Scenario: Clear

- **WHEN** a user clears their location
- **THEN** their next nearby search returns `409 conflict` with `details.reason = "location_required"`

### Requirement: Nearby settings

`GET /api/v1/users/me/nearby-settings` SHALL return and `PATCH` SHALL merge `discoverable` (default
false), `distance_visibility` (`nearby_only` default, `within_5km`, `within_10km`, `hidden`),
`show_interests` (default true) and `show_common_trips` (default true). Unknown keys or values
SHALL return `400 invalid_argument`.

#### Scenario: Defaults

- **WHEN** a user who never changed settings reads them
- **THEN** `discoverable` is false and `distance_visibility` is `nearby_only`

### Requirement: Becoming discoverable needs a complete profile

Setting `discoverable: true` SHALL require a complete profile (otherwise `409 conflict` with
`details.reason = "profile_incomplete"`). Turning it off SHALL remove the user from nearby
results immediately.

#### Scenario: Incomplete profile

- **WHEN** a user without a display name patches `discoverable: true`
- **THEN** the response is `409 conflict` and the setting stays false

### Requirement: Distance visibility limits who can find you

A discoverable user SHALL be found only by searchers within their reach: 2 km for
`nearby_only`, 5 km for `within_5km`, 10 km for `within_10km` and 20 km for `hidden`. With
`hidden`, their distance SHALL never be shown and they SHALL NOT appear on the map.

#### Scenario: Nearby only

- **WHEN** a `nearby_only` user is 4 km from a searcher using a 5 km radius
- **THEN** that user is not in the searcher's results

#### Scenario: Hidden distance

- **WHEN** a `hidden` user appears in a searcher's results
- **THEN** their `distance_km` is null and they are absent from map pins
