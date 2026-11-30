# Spec Delta

## Purpose

Small traveller groups formed around one trip and date, with eligibility rules that keep them
safe and a lifecycle that follows the trip.

## ADDED Requirements

### Requirement: Create a crew

`POST /api/v1/crews` (authenticated) SHALL create a crew and return `201`, with the creator as
owner. Body: `trip_id` (published), exactly one of `departure_id` (upcoming departure of the
trip) or `month` (`YYYY-MM`, not past), `name` (3-60), `description` (at most 1000), `capacity`
(2-20), `join_policy` (`request` or `invite_only`), `women_only` (default false), optional
`min_age`/`max_age` (18-100).

#### Scenario: Create for a departure

- **WHEN** a user with a complete profile creates a crew for an upcoming departure with capacity 6
- **THEN** the response is `201` with `status: open`, `member_count: 1` and the caller as `owner`

#### Scenario: Invalid fields

- **WHEN** capacity is 1 or 21, the name is 2 characters, or both `departure_id` and `month` are sent
- **THEN** the response is `400 invalid_argument` with every invalid field in `details`

### Requirement: Creator must satisfy the crew's own rules

The creator SHALL have a complete profile, SHALL satisfy the age range, and SHALL have gender
`female` to create a women-only crew; otherwise `409 conflict` for an incomplete profile and
`403 forbidden` for rule violations.

#### Scenario: Women-only crew by a non-female creator

- **WHEN** a user whose gender is not `female` creates a crew with `women_only: true`
- **THEN** the response is `403 forbidden`

#### Scenario: Creator outside the age range

- **WHEN** a 35-year-old creates a crew with `max_age: 30`
- **THEN** the response is `403 forbidden`

### Requirement: Cap owned crews

A user SHALL own at most 5 crews in `open`, `full` or `closed` status; creating more SHALL
return `409 conflict`.

#### Scenario: Sixth crew

- **WHEN** a user owning 5 active crews creates another
- **THEN** the response is `409 conflict`

### Requirement: Discover crews on a trip

`GET /api/v1/trips/{id}/crews` (authenticated) SHALL list crews with `join_policy: request` in
`open` or `full` status whose dates are not over and that the caller is eligible to join or
already belongs to (with `my_role`), ordered by same departure as the caller's plan first, then
crews with free spots, then newest, then crew ID; 1-50 per page (default 20); optional
`departure_id` or `month` (crews starting in that month) filter; cursor bound to caller, trip,
filters.

#### Scenario: Own crew is listed

- **WHEN** a member lists crews on the trip of their open crew
- **THEN** the crew is listed with their role in `my_role`

#### Scenario: Ineligible crews are hidden

- **WHEN** a male caller lists crews on a trip that has a women-only crew
- **THEN** the women-only crew is not listed

#### Scenario: Crew with a blocked member

- **WHEN** any member of a crew is in a block relationship with the caller
- **THEN** that crew is not listed for the caller

### Requirement: View a crew

`GET /api/v1/crews/{id}` (authenticated) SHALL return the crew to members, and to non-members
only if the crew would be listed to them in discovery or they hold a pending invite. Members SHALL see all members with roles;
non-members SHALL see the owner card, `member_count` and `spots_left` only. Otherwise
`404 not_found`.

#### Scenario: Non-member view

- **WHEN** an eligible non-member opens a discoverable crew
- **THEN** the response has the owner card and `member_count` but no member list

#### Scenario: Invite-only crew

- **WHEN** a non-member without an invite opens an invite-only crew
- **THEN** the response is `404 not_found`

### Requirement: Edit a crew

`PATCH /api/v1/crews/{id}` (owner or admin) SHALL update `name`, `description`, `capacity` (not
below current members), `join_policy` and `status` (`open` or `closed`). `women_only`, the age
range, trip and date SHALL be immutable after creation (`400 invalid_argument`). Members SHALL
get `403 forbidden`.

#### Scenario: Shrink below members

- **WHEN** an owner sets capacity 3 for a crew with 4 members
- **THEN** the response is `409 conflict`

#### Scenario: Change women-only

- **WHEN** an owner patches `women_only`
- **THEN** the response is `400 invalid_argument` with `details.women_only`

### Requirement: Crew lifecycle states

A crew SHALL be `open` (accepting), `full` (members equal capacity, derived), `closed` (owner
stopped accepting), `archived` (read-only, 7 days after the departure end date or month end in
IST) or `disbanded`. Archived and disbanded crews SHALL reject every membership change with
`409 conflict`. Once its end date has passed in IST, a crew SHALL admit no new members.

#### Scenario: Trip over but not yet archived

- **WHEN** a user requests to join an open crew the day after its end date
- **THEN** the response is `409 conflict`

#### Scenario: Crew fills up

- **WHEN** an approval brings members to capacity
- **THEN** the crew status is `full` and it reopens to `open` when a member leaves

#### Scenario: Trip finished

- **WHEN** 7 days have passed since the crew's departure end date
- **THEN** the crew is `archived` and pending requests and invites are expired

### Requirement: Disband a crew

`DELETE /api/v1/crews/{id}` (owner only) SHALL disband the crew and return `204`; members SHALL
lose membership, pending requests and invites SHALL be cancelled, and the crew SHALL return
`404 not_found` to non-members afterwards.

#### Scenario: Admin tries to disband

- **WHEN** an admin calls disband
- **THEN** the response is `403 forbidden`

### Requirement: List my crews

`GET /api/v1/users/me/crews` (authenticated) SHALL list crews the caller belongs to, `when=active`
(default; open/full/closed, soonest start first) or `when=past` (archived/disbanded, most recent
first), 1-50 per page with an opaque caller-bound cursor, each with the caller's role.

#### Scenario: Past crews

- **WHEN** the caller lists `when=past`
- **THEN** only archived or disbanded crews they belonged to at the end are returned

### Requirement: Report a crew

`POST /api/v1/reports` SHALL accept `target_type: crew` with the same reasons, limits and
confidentiality as user reports, attributing the report to the crew owner for moderation.
Crews the reporter cannot view SHALL be `404 not_found`; the owner reporting their own crew
SHALL be `400 invalid_argument`. Crew reports SHALL NOT count toward the owner's automatic
matching pause.

#### Scenario: Report an abusive crew

- **WHEN** a user reports a crew they can view
- **THEN** the response is `201` and the report appears in the admin queue with the crew and its owner

#### Scenario: Crew reports do not pause the owner

- **WHEN** three different users report the same crew
- **THEN** the owner's matching is not paused
