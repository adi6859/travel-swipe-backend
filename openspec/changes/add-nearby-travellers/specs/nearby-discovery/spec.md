# Spec Delta

## Purpose

Shows a traveller other discoverable travellers around them as a list and a map, with
compatibility and common trips, without ever revealing anyone's exact location.

## ADDED Requirements

### Requirement: Nearby is reciprocal

Nearby list and map SHALL require the caller to be discoverable (`403 forbidden` otherwise)
and to have a location younger than 24 hours (`409 conflict` with
`details.reason = "location_required"` otherwise).

#### Scenario: Caller not discoverable

- **WHEN** a caller with `discoverable: false` requests nearby travellers
- **THEN** the response is `403 forbidden`

### Requirement: List nearby travellers

`GET /api/v1/nearby` with `radius_km` (2, 5, 10 or 20; default 5) SHALL return discoverable
travellers within that radius and within their own reach, each with a public card,
`distance_km`, `compatibility` and `common_trips`, plus `total`, 1-50 per page (default 20).

#### Scenario: Radius chips

- **WHEN** a caller switches from 5 km to 20 km
- **THEN** the results include travellers between 5 and 20 km whose reach allows it

#### Scenario: Invalid radius

- **WHEN** `radius_km=3` is sent
- **THEN** the response is `400 invalid_argument` with `details.radius_km`

### Requirement: Filter nearby travellers

The list SHALL accept `filter` (`all` default, or `same_trips`: only travellers sharing an
active visible plan with the caller), optional `interest` (a known interest slug the traveller
selected) and optional `trip_id` (only travellers with an active visible plan on that trip).

#### Scenario: People nearby on a trip

- **WHEN** the caller requests `trip_id` of Kedarkantha with a 20 km radius
- **THEN** only nearby travellers with a visible Kedarkantha plan are returned and `total` counts them

#### Scenario: Unknown interest

- **WHEN** `interest=skydiving` is not a known interest
- **THEN** the response is `400 invalid_argument` with `details.interest`

### Requirement: Order nearby travellers

Results SHALL be ordered by displayed distance ascending (hidden distances last), then
`compatibility.match_percent` descending, then user ID, with an opaque cursor bound to the
caller, radius, filters and the caller's location cell.

#### Scenario: Caller moved

- **WHEN** a cursor is used after the caller's location cell changed
- **THEN** the response is `409 conflict` with `details.reason = "location_changed"` and the client restarts from the first page

### Requirement: Distances resist triangulation

`distance_km` SHALL be computed between H3 cell centres, rounded to a whole kilometre and at
least 1. Nearby list and map requests SHALL be limited to 60 per hour per user (`429`).

#### Scenario: Same building

- **WHEN** two travellers are in the same H3 cell
- **THEN** each sees the other at `distance_km: 1`

### Requirement: Respect what travellers share

A traveller's card SHALL omit interests when `show_interests` is false and SHALL return empty
`common_trips` when `show_common_trips` is false. Basic card fields SHALL always be shown.
Hidden interests SHALL NOT count toward compatibility (so `shared_interests` cannot reveal them),
and `filter=same_trips` and `trip_id` SHALL NOT match travellers who hide their common trips.

#### Scenario: Interests hidden

- **WHEN** a nearby traveller has `show_interests: false`
- **THEN** their card has no interests, their compatibility has no shared interests, and the `interest` filter never matches them

#### Scenario: Common trips hidden

- **WHEN** a nearby traveller with `show_common_trips: false` visibly plans Kedarkantha
- **THEN** a `trip_id` search for Kedarkantha does not return them

### Requirement: Exclude unsafe or ineligible travellers

Nearby results SHALL exclude the caller, users in a block relationship with the caller,
suspended or deleted users, users whose matching visibility is paused by reports, and users
whose profile is no longer complete.

#### Scenario: Blocked user nearby

- **WHEN** either user has blocked the other
- **THEN** neither appears in the other's nearby list, map or `total`

### Requirement: Map pins are fuzzed

`GET /api/v1/nearby/map` with `radius_km` SHALL return up to 100 pins (`user_id`, avatar,
`latitude`, `longitude`) for the same eligible travellers except `hidden` ones, plus `total`.
Pin coordinates SHALL be the cell centre moved by a per-user, per-day offset of up to 500 m.

#### Scenario: Pin stability

- **WHEN** the caller loads the map twice on the same day without anyone moving
- **THEN** each pin has the same coordinates both times and none equals a reported location
