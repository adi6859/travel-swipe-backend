# Spec Delta

## Purpose

A durable in-app list of things that happened to the user - waves, connections and crew
decisions - with read state, so nothing important is missed even without push.

## ADDED Requirements

### Requirement: Notify on social and crew events

The system SHALL create inbox notifications for: `wave_received` (recipient),
`connection_created` (both users), `crew_join_requested` (owner and admins),
`crew_request_approved` (requester), `crew_invite_received` (invitee), `crew_member_joined`
(owner), `crew_role_changed` (that member), `crew_ownership_transferred` (new owner),
`crew_removed` (removed user) and `crew_disbanded` (all members at disband time).

#### Scenario: Wave received

- **WHEN** A waves B
- **THEN** B gets one `wave_received` notification with A as actor

#### Scenario: Declines are silent

- **WHEN** a wave or a crew join request is declined
- **THEN** no notification is created for the sender or requester

### Requirement: Never lose a notification for a committed action

A notification-producing action SHALL record its event in the same database transaction as the
action; if recording fails, the action SHALL fail. Each event SHALL produce each recipient's
notification exactly once, even if processing is retried.

#### Scenario: Retry after a crash

- **WHEN** event processing stops after creating some notifications and is retried
- **THEN** every recipient ends with exactly one notification for that event

### Requirement: List notifications

`GET /api/v1/notifications` (authenticated) SHALL return the caller's notifications newest first
(ties by ID), 1-50 per page (default 20), each with `id`, `type`, `actor` (public card or null),
`subject` (`{type, id}` of the wave, user, crew or request), `data`, `created_at` and `read_at`,
with an opaque caller-bound cursor.

#### Scenario: Paginate

- **WHEN** the caller has 30 notifications and requests pages of 20
- **THEN** the pages return 20 and 10 notifications without duplicates

### Requirement: Unread count

`GET /api/v1/notifications/unread-count` (authenticated) SHALL return `{"unread": n}` counting
unread notifications that the list would show.

#### Scenario: New wave

- **WHEN** a wave notification is created for the caller
- **THEN** the unread count increases by one

### Requirement: Mark notifications read

`POST /api/v1/notifications/read` (authenticated) with exactly one of `ids` (1-100 of the
caller's notification IDs) or `all: true` SHALL set `read_at` on unread ones and return `204`.
IDs not owned by the caller SHALL be ignored.

#### Scenario: Mark all

- **WHEN** the caller sends `all: true`
- **THEN** the unread count becomes 0

#### Scenario: Both selectors

- **WHEN** the body has both `ids` and `all`, or neither
- **THEN** the response is `400 invalid_argument`

### Requirement: Respect blocks and account state

No notification SHALL be created when actor and recipient are in a block relationship at
event time. Notifications whose actor is now blocked, suspended or deleted SHALL be omitted from
lists and counts.

#### Scenario: Block after notification

- **WHEN** B blocks A after receiving A's wave notification
- **THEN** that notification is no longer listed or counted for B

### Requirement: Retain for 90 days

Notifications older than 90 days SHALL be deleted.

#### Scenario: Old notification

- **WHEN** a notification is 91 days old
- **THEN** it no longer appears in the list
