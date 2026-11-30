# trip-catalog Specification

## Purpose

The published trip catalogue for the app - Explore search and filters, categories, trip detail
and the hand-off to the provider's booking site - plus admin moderation of trips.

## Requirements

### Requirement: Explore published trips

`GET /api/v1/trips` (authenticated) SHALL list only published trips whose source rights are
current, filtered by `q`, `category`, `interest`, `difficulty`, `min_days`, `max_days`,
`max_price_inr`, `month` and `departure_city`, combined with AND.

#### Scenario: Departure filters apply to one departure

- **WHEN** `month`, `departure_city` and `max_price_inr` are all given
- **THEN** only trips with a single upcoming, not sold-out departure satisfying all three are returned

#### Scenario: Typo-tolerant search

- **WHEN** `q` contains a misspelt destination
- **THEN** trips whose title or destination are similar are still returned

### Requirement: Sort and paginate Explore

Explore SHALL sort by `relevance` (default with `q`, requires `q`), `popular` (default),
`price_asc` or `soonest`, return 1-50 trips per page (default 20) and a `next_cursor` bound to
the filters and sort.

#### Scenario: Cursor reused with other filters

- **WHEN** a cursor is sent with different filters or sort
- **THEN** the response is `400 invalid_argument` with `details.cursor`

### Requirement: Explore categories

`GET /api/v1/trips/categories` (authenticated) SHALL return the fixed categories (treks,
mountains, beaches, road_trips, weekend, international) in display order with published trip
counts.

#### Scenario: Category counts

- **WHEN** the client requests categories
- **THEN** each category's `count` equals the number of published trips matching it

### Requirement: Trip detail

`GET /api/v1/trips/{id}` (authenticated) SHALL return published and expired trips (expired
with `bookable: false`), only displayable images and only upcoming departures; drafts and
hidden trips SHALL return `404 not_found`.

#### Scenario: Draft trip

- **WHEN** a client requests a draft trip
- **THEN** the response is `404 not_found`

### Requirement: Booking hand-off

`POST /api/v1/trips/{id}/outbound` (authenticated) SHALL record a click (optionally for a
current departure) and return the provider's `https` booking URL.

#### Scenario: Expired trip

- **WHEN** the trip is expired
- **THEN** the response is `409 conflict` and no URL is returned

#### Scenario: Departure of another trip

- **WHEN** `departure_id` is not a current departure of this trip
- **THEN** the response is `400 invalid_argument` with `details.departure_id`

### Requirement: Admin trip moderation

Admin routes SHALL list trips in any status, publish a trip only when its source rights allow
it (otherwise `409 conflict`), and hide a trip with a 1-200 character reason; imports SHALL
never un-hide a trip.

#### Scenario: Publish a research-only trip

- **WHEN** an admin publishes a trip from a `research_only` source
- **THEN** the response is `409 conflict` and the trip stays a draft
