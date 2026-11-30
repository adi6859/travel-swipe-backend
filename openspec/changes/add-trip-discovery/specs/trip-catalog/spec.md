# Spec Delta

## MODIFIED Requirements

### Requirement: Trip detail

`GET /api/v1/trips/{id}` (authenticated) SHALL return published and expired trips (expired
with `bookable: false`), only displayable images, only upcoming departures, `saved` and
`interested` for the caller, and `interested_count` as defined by the trip feed; drafts and
hidden trips SHALL return `404 not_found`.

#### Scenario: Draft trip

- **WHEN** a client requests a draft trip
- **THEN** the response is `404 not_found`

#### Scenario: Saved trip detail

- **WHEN** the caller has saved the trip and requests its detail
- **THEN** the response has `saved: true`, and another user requesting the same trip gets `saved: false`

#### Scenario: Interested count on detail

- **WHEN** two users marked the trip `interested` and one marked it `maybe`
- **THEN** the detail shows `interested_count: 2`
