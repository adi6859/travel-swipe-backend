# Spec Delta

## Purpose

Controls who is in a crew and what they may do: admission by request or invitation, roles,
leaving, removal and ownership, with capacity and safety enforced on every change.

## ADDED Requirements

### Requirement: Eligibility to join

A user SHALL be eligible to join a crew only if their profile is complete, they satisfy
`women_only` and the age range, they are not in a block relationship with any member, they were
not removed from the crew, and they are a member of fewer than 10 active crews.

#### Scenario: Removed member

- **WHEN** a user removed from a crew requests to join it again
- **THEN** the response is `403 forbidden`

### Requirement: Request to join

`POST /api/v1/crews/{id}/join-requests` (authenticated) with optional `message` (at most 280)
SHALL create a pending request and return `201`, or `200` with the existing pending request.
The crew SHALL be `open` with policy `request`, else `409 conflict`; ineligible callers SHALL
get `403 forbidden` with `details.reason`, except that a caller in a block relationship with a
member SHALL get `404 not_found`, so a block is never revealed.

#### Scenario: Blocked requester

- **WHEN** a user blocked by the crew's owner requests to join
- **THEN** the response is `404 not_found`

#### Scenario: Request an open crew

- **WHEN** an eligible user requests to join an open crew
- **THEN** the response is `201` with `status: pending`

#### Scenario: Crew full or closed

- **WHEN** the crew is `full`, `closed` or `invite_only`
- **THEN** the response is `409 conflict`

### Requirement: Limit pending requests

A user SHALL hold at most 10 pending join requests and a crew at most 50; beyond either the
response SHALL be `429 too_many_requests`. Requests SHALL expire after 14 days or when the crew
becomes closed, archived or disbanded.

#### Scenario: Eleventh pending request

- **WHEN** a user with 10 pending requests requests another crew
- **THEN** the response is `429 too_many_requests`

### Requirement: Review join requests

`GET /api/v1/crews/{id}/join-requests` (owner or admin) SHALL list pending requests oldest
first with requester cards. `POST .../join-requests/{rid}/approve` SHALL add the member and
return `200`; `POST .../{rid}/decline` SHALL return `204`. Eligibility SHALL be re-checked at
approval; a requester who no longer qualifies SHALL get `409 conflict` with
`details.reason = "requester_ineligible"`.

#### Scenario: Requester blocked a member after asking

- **WHEN** an admin approves a request whose requester is now in a block relationship with a
  member
- **THEN** the response is `409 conflict` with `details.reason = "requester_ineligible"`

#### Scenario: Approve into the last spot

- **WHEN** an admin approves a request when one spot is left
- **THEN** the requester becomes a member and the crew becomes `full`

#### Scenario: Approve when full

- **WHEN** an admin approves a request for a full crew
- **THEN** the response is `409 conflict` and the request stays pending

#### Scenario: Member tries to approve

- **WHEN** a plain member approves a request
- **THEN** the response is `403 forbidden`

### Requirement: Cancel a join request

`DELETE /api/v1/crews/{id}/join-requests/mine` (authenticated) SHALL cancel the caller's
pending request and return `204`, also when none exists.

#### Scenario: Cancel

- **WHEN** the requester cancels
- **THEN** the request no longer appears to the crew's owner and admins

### Requirement: Invite a connection

`POST /api/v1/crews/{id}/invites` (owner or admin) with `{user_id}` SHALL invite one of the
caller's connections and return `201`, or `200` with the existing pending invite. The crew
SHALL be `open` with a spot left, else `409 conflict`. The invitee SHALL be eligible (a removed
member MAY be re-invited by the owner only). Invites SHALL expire after 14 days. A crew SHALL
have at most 50 pending invites.

#### Scenario: Invite a non-connection

- **WHEN** an owner invites a user they are not connected to
- **THEN** the response is `403 forbidden`

### Requirement: Answer an invite

`GET /api/v1/users/me/crew-invites` SHALL list the caller's pending invites; `POST
/api/v1/crew-invites/{id}/accept` SHALL make the caller a member (`200`, `409 conflict` if the
crew is full or not accepting) after re-checking eligibility; `POST .../decline` SHALL return
`204`.

#### Scenario: Accept an invite

- **WHEN** an eligible invitee accepts while spots remain
- **THEN** they become a member with role `member`

### Requirement: Roles and permissions

Each crew SHALL have exactly one owner. The owner SHALL manage everything; admins SHALL review
requests, invite, edit the crew and remove members (not admins or the owner); members SHALL
only leave. `PATCH /api/v1/crews/{id}/members/{user_id}` with `{role: admin|member}` SHALL be
owner-only.

#### Scenario: Admin removes an admin

- **WHEN** an admin removes another admin
- **THEN** the response is `403 forbidden`

### Requirement: Transfer ownership

`POST /api/v1/crews/{id}/transfer` (owner only) with `{user_id}` of a current member SHALL make
that member owner and the previous owner an admin, returning `200`.

#### Scenario: Transfer to a non-member

- **WHEN** the owner transfers to a user who is not a member
- **THEN** the response is `400 invalid_argument` with `details.user_id`

### Requirement: Leave a crew

`DELETE /api/v1/crews/{id}/members/me` (authenticated member) SHALL end the caller's membership
and return `204`. When the owner leaves, the oldest admin, else the oldest member, SHALL become
owner. When the last member leaves, the crew SHALL be disbanded.

#### Scenario: Owner leaves

- **WHEN** the owner leaves a crew with one admin and two members
- **THEN** the admin becomes owner

#### Scenario: Last member leaves

- **WHEN** the only member leaves
- **THEN** the crew becomes `disbanded`

### Requirement: Remove a member

`DELETE /api/v1/crews/{id}/members/{user_id}` (owner, or admin for plain members) SHALL end the
member's membership with reason `removed` and return `204`; the removed user SHALL NOT be able
to request to join again.

#### Scenario: Removal is sticky

- **WHEN** a removed user requests to join the same crew
- **THEN** the response is `403 forbidden`

### Requirement: Membership changes respect capacity atomically

Approvals and invite acceptances SHALL never make a crew exceed its capacity, including under
concurrent requests.

#### Scenario: Two approvals for the last spot

- **WHEN** two admins approve different requests at the same time for the last spot
- **THEN** exactly one succeeds and the other gets `409 conflict`

### Requirement: Blocks between existing members

A block between two users who are already members of the same crew SHALL NOT remove either
from the crew; it SHALL prevent future admissions where the requester or invitee is in a block
relationship with any current member.

#### Scenario: Members block each other

- **WHEN** two members of the same crew block each other
- **THEN** both remain members
