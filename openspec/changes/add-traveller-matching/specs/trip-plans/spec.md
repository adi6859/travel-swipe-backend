# Spec Delta

## Purpose

Lets a traveller record which trip they intend to take - a specific departure or a flexible
month - how committed they are, and whether co-travellers may see it.

## ADDED Requirements

### Requirement: Create or update a plan

`PUT /api/v1/trips/{id}/plan` (authenticated) SHALL upsert the caller's single plan for a
published trip with exactly one of `departure_id` or `month` (`YYYY-MM`), `stage`
(`interested` or `booked`) and `visible_to_co_travellers` (default false), returning `200`.

#### Scenario: Plan a departure

- **WHEN** the caller sends a current upcoming departure of the trip with `stage: interested`
- **THEN** the response is `200` with the plan, `visible_to_co_travellers: false` and the departure dates

#### Scenario: Both or neither date choice

- **WHEN** the body has both `departure_id` and `month`, or neither
- **THEN** the response is `400 invalid_argument` with `details.departure_id`

#### Scenario: Unknown or past date choice

- **WHEN** `departure_id` is not an upcoming departure of this trip, or `month` is before the current month in IST
- **THEN** the response is `400 invalid_argument` with the offending field in `details`

#### Scenario: Trip not published

- **WHEN** the trip is unknown, draft, hidden or expired
- **THEN** the response is `404 not_found` for unknown, draft or hidden trips and `409 conflict` for expired trips

### Requirement: Booked departures stay valid when sold out

Plan creation and updates SHALL accept an upcoming departure that is sold out, so travellers
who already booked remain matchable.

#### Scenario: Mark a sold-out departure as booked

- **WHEN** the caller plans a sold-out upcoming departure with `stage: booked`
- **THEN** the response is `200`

### Requirement: Visibility requires a complete profile

Setting `visible_to_co_travellers: true` SHALL require `profile_complete` (display name and
date of birth) and SHALL be refused with `409 conflict` otherwise. Visibility SHALL take effect
immediately in both directions when changed.

#### Scenario: Incomplete profile opts in

- **WHEN** a user without a display name sets `visible_to_co_travellers: true`
- **THEN** the response is `409 conflict` and the plan is unchanged

#### Scenario: Opt out

- **WHEN** a visible user sets `visible_to_co_travellers: false`
- **THEN** they disappear from every co-traveller and Travel Match result on their next request

### Requirement: Cap active plans

A user SHALL have at most 20 active plans; creating another SHALL return `409 conflict`.
Updating an existing plan SHALL never be refused by the cap.

#### Scenario: Twenty-first plan

- **WHEN** a user with 20 active plans plans a new trip
- **THEN** the response is `409 conflict`

### Requirement: Remove a plan

`DELETE /api/v1/trips/{id}/plan` (authenticated) SHALL delete the caller's plan for the trip
and return `204`, also when no plan exists.

#### Scenario: Delete twice

- **WHEN** the caller deletes the same plan twice
- **THEN** both responses are `204`

### Requirement: Plans end with their dates

A plan SHALL be active until the end date of its departure, or the last day of its month, in
IST, and past afterwards. Past plans SHALL NOT appear in matching. A departure removed by the
provider SHALL keep the plan active until its recorded end date.

#### Scenario: Departure finished

- **WHEN** today in IST is after the plan's departure end date
- **THEN** the plan is listed as past and the user no longer appears as a co-traveller for it

### Requirement: List my plans

`GET /api/v1/users/me/plans` (authenticated) SHALL return the caller's plans, `when=upcoming`
(default, soonest start first) or `when=past` (most recent end first), ties by trip ID, 1-50
per page (default 20), each with a trip card, dates, stage, visibility and an opaque
caller-bound `next_cursor`.

#### Scenario: Upcoming order

- **WHEN** a user has plans starting in December and in November
- **THEN** the November plan is listed first

#### Scenario: Invalid filter

- **WHEN** `when` is not `upcoming` or `past`
- **THEN** the response is `400 invalid_argument` with `details.when`

### Requirement: Plans are private unless visible

A plan with `visible_to_co_travellers: false` SHALL NOT be revealed to any other user by any
endpoint, including counts.

#### Scenario: Hidden plan

- **WHEN** another traveller lists co-travellers for the same departure
- **THEN** the hidden plan's owner is not listed and not counted
