# Spec Delta

## Purpose

The mutual, consent-based relationship between two travellers that unlocks 1:1 messaging and
crew invites, and how users see and manage it.

## ADDED Requirements

### Requirement: Connections form only from mutual waves

A connection SHALL exist only after a wave is accepted or waved back, SHALL be symmetric, and
SHALL record `connected_at` and the trip from the wave's context if any. There SHALL be no
other way to create a connection.

#### Scenario: Symmetry

- **WHEN** A and B become connected
- **THEN** each appears in the other's connection list with the same `connected_at`

### Requirement: List connections

`GET /api/v1/users/me/connections` (authenticated) SHALL list the caller's connections, newest
`connected_at` first (ties by user ID), 1-50 per page (default 20), with optional `q` (at most
100 characters, case-insensitive substring on display name applied before pagination) and an
opaque cursor bound to caller and normalised `q`.

#### Scenario: Search

- **WHEN** the caller sends `q=riya`
- **THEN** only connections whose display name contains "riya" in any case are returned

#### Scenario: Cursor with another query

- **WHEN** a cursor issued for `q=riya` is sent with `q=amit`
- **THEN** the response is `400 invalid_argument` with `details.cursor`

### Requirement: Remove a connection

`DELETE /api/v1/users/me/connections/{user_id}` (authenticated) SHALL end the connection for both
users and return `204`, also when no connection existed. The other user SHALL NOT be told.
Either user MAY wave again afterwards without cooldown.

#### Scenario: Remove

- **WHEN** A removes B
- **THEN** neither appears in the other's connections and A can wave B again

### Requirement: Blocks and suspensions hide connections

Blocking SHALL end the connection between the two users. Connections with suspended or deleted
users SHALL be omitted from lists and SHALL NOT count, and SHALL reappear if the user is
unsuspended.

#### Scenario: Suspended connection

- **WHEN** a connected user is suspended
- **THEN** they disappear from the caller's connections until unsuspended

### Requirement: Cap connections

A user SHALL have at most 5000 connections; accepting a wave that would exceed either user's
cap SHALL return `409 conflict` and leave the wave pending.

#### Scenario: Cap reached

- **WHEN** a user with 5000 connections accepts a wave
- **THEN** the response is `409 conflict`

### Requirement: Connection state on traveller profiles

`GET /api/v1/users/{id}` SHALL include `viewer.connection_status` (`none`, `wave_sent`,
`wave_received`, `connected`) and `viewer.mutual_connections` (count of shared connections,
excluding users in a block relationship with the viewer). A declined wave SHALL show as
`wave_sent` to its sender until it expires.

#### Scenario: Pending wave from the viewer

- **WHEN** the viewer has a pending wave to the profile owner
- **THEN** `viewer.connection_status` is `wave_sent`

#### Scenario: Mutual count respects blocks

- **WHEN** A and B share connections C and D, and A has blocked D
- **THEN** A sees `mutual_connections: 1` on B's profile
