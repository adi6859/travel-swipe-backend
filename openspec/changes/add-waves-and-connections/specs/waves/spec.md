# Spec Delta

## Purpose

A consent-based signal of interest between travellers: one user waves, and a connection forms
only when the other waves back.

## ADDED Requirements

### Requirement: Send a wave

`POST /api/v1/users/{id}/waves` (authenticated) with optional `trip_id` (a published trip,
otherwise `400 invalid_argument` with `details.trip_id`) and `note` (at most 140 characters)
SHALL create a pending wave and return `201` with the wave, which expires 14 days after
creation.

#### Scenario: Wave a co-traveller

- **WHEN** the caller waves an active traveller with `trip_id` of a shared trip
- **THEN** the response is `201` with `status: pending` and `expires_at` 14 days later

#### Scenario: Wave self or an unavailable user

- **WHEN** the target is the caller, does not exist, is suspended or deleted, or either user blocked the other
- **THEN** the response is `400 invalid_argument` for self and `404 not_found` otherwise

### Requirement: Mutual waves create a connection

When the target already has a live wave to the caller (pending, or declined by the caller but
not yet expired, since the target still sees it as pending), sending a wave SHALL instead accept
that wave, create the connection and return `200` with `status: matched`, the connection, and
`compatibility` (match percent, shared interests and reasons) for the match screen.

#### Scenario: Wave back

- **WHEN** B waves A while A's wave to B is pending
- **THEN** the response is `200` with `status: matched`, A's wave becomes `matched`, and A and B are connected

#### Scenario: Match screen reasons

- **WHEN** A and B both love trekking and wave each other
- **THEN** the matched response's `compatibility.shared_interests` contains `trekking`

### Requirement: One pending wave per pair

There SHALL be at most one pending wave between two users in either direction. Waving again
while the caller's own wave is pending SHALL return `200` with that wave; waving an existing
connection SHALL return `409 conflict`.

#### Scenario: Repeat wave

- **WHEN** A waves B twice while the first wave is pending
- **THEN** the second response is `200` with the first wave's `id`

#### Scenario: Already connected

- **WHEN** A waves B and they are connected
- **THEN** the response is `409 conflict`

### Requirement: Limit waves

A user SHALL send at most 20 waves per 24 hours, at most 3 waves to the same user per 30 days,
and hold at most 50 pending sent waves (as the sender sees them, so declined waves count until
they expire); beyond any limit the response SHALL be `429 too_many_requests`. After a wave from
A to B is declined or expires, A SHALL NOT wave B again until 30 days after that wave's
`expires_at` (`429 too_many_requests`). Declined and ignored waves SHALL behave identically for
the sender.

#### Scenario: Daily quota

- **WHEN** a user sends a 21st wave within 24 hours
- **THEN** the response is `429 too_many_requests` and no wave is created

#### Scenario: Re-wave while a declined wave is live

- **WHEN** A waves B 10 days after B declined A's previous wave, before it expires
- **THEN** the response is `200` with the previous wave shown as `pending`, exactly as if B had not answered

#### Scenario: Re-wave after expiry

- **WHEN** A waves B 20 days after A's declined or ignored wave expired
- **THEN** the response is `429 too_many_requests`

### Requirement: Accept a wave

`POST /api/v1/waves/{id}/accept` (authenticated, recipient only) SHALL accept a pending wave,
create the connection and return `200` with the connection.

#### Scenario: Accept

- **WHEN** the recipient accepts a pending wave
- **THEN** the response is `200` and both users appear in each other's connections

#### Scenario: Not pending or not the recipient

- **WHEN** the wave is not pending, or the caller is not its recipient
- **THEN** the response is `409 conflict` if the wave is no longer pending and `404 not_found` for anyone but the recipient

### Requirement: Decline privately

`POST /api/v1/waves/{id}/decline` (recipient only, `404` for anyone else) SHALL mark a pending
wave declined and return `204`; declining an already declined wave SHALL return `204`, and any
other non-pending wave `409 conflict`. The sender SHALL keep seeing the wave as `pending` until its `expires_at`, then
`expired`; a decline SHALL never be revealed to the sender.

#### Scenario: Sender's view after decline

- **WHEN** B declines A's wave and A lists sent waves before expiry
- **THEN** the wave shows `status: pending`

### Requirement: Cancel a sent wave

`DELETE /api/v1/waves/{id}` (sender only, `404` for anyone else) SHALL cancel a wave the sender
sees as pending and return `204`; cancelling SHALL NOT start the re-wave cooldown. Cancelling
any other wave SHALL return `204` without changes.

#### Scenario: Cancel

- **WHEN** A cancels a pending wave to B
- **THEN** B no longer sees it in received waves and A may wave B again immediately

### Requirement: List waves

`GET /api/v1/waves/received` SHALL list pending, unexpired waves to the caller, newest first;
`GET /api/v1/waves/sent` SHALL list the caller's waves from the last 30 days, newest first. Both
SHALL return 1-50 per page (default 20) with sender or recipient card, trip card if any, note,
status, `expires_at`, and an opaque cursor bound to caller and list kind.

#### Scenario: Expired wave leaves the inbox

- **WHEN** a received wave passes its `expires_at`
- **THEN** it is absent from received waves and shows `expired` in the sender's sent list

### Requirement: Blocks and suspensions end waves

Blocking SHALL cancel every pending wave between the two users in both directions. Waves from
or to suspended or deleted users SHALL be omitted from all lists and SHALL NOT be acceptable.

#### Scenario: Block with pending wave

- **WHEN** B blocks A while A's wave to B is pending
- **THEN** the wave is cancelled and absent from both users' lists
