# Spec Delta

## Purpose

Lets a user stop all contact with another user immediately and symmetrically, so neither can
find, see or reach the other through any people feature.

## ADDED Requirements

### Requirement: Block a user

`POST /api/v1/users/me/blocks` (authenticated) with `{user_id, reason?}` (reason at most 200
characters) SHALL block the target and return `201`, or `200` if already blocked. Blocking SHALL
re-apply every block side effect each time.

#### Scenario: First block

- **WHEN** the caller blocks an existing user
- **THEN** the response is `201` and the two users stop seeing each other immediately

#### Scenario: Block self

- **WHEN** `user_id` is the caller
- **THEN** the response is `400 invalid_argument` with `details.user_id`

#### Scenario: Unknown user

- **WHEN** `user_id` does not exist
- **THEN** the response is `404 not_found`

### Requirement: Blocks hide both directions

A block by either user SHALL hide each user from the other in every people feature: traveller
profiles, co-travellers, Travel Match, and every later user-to-user capability, which SHALL
check blocks through the same rule. The blocked user SHALL NOT be told about the block.

#### Scenario: Blocked user looks up the blocker

- **WHEN** the blocked user requests the blocker's profile
- **THEN** the response is `404 not_found`

### Requirement: Unblock

`DELETE /api/v1/users/me/blocks/{user_id}` (authenticated) SHALL remove the caller's block and return
`204`, also when no block existed. Unblocking SHALL NOT restore anything ended by the block.

#### Scenario: Unblock then view

- **WHEN** the caller unblocks a user and no block exists the other way
- **THEN** both users can see each other's profiles again

### Requirement: List my blocks

`GET /api/v1/users/me/blocks` (authenticated) SHALL list users the caller blocked, newest first (ties
by user ID), 1-50 per page (default 20), each with `user_id`, `blocked_at`, `reason` and a
nullable display card, with an opaque caller-bound cursor.

#### Scenario: Blocked user later deleted

- **WHEN** a blocked user deletes their account
- **THEN** the entry remains with `profile: null` so it can still be unblocked

### Requirement: Cap blocks

A user SHALL have at most 2000 blocks; blocking beyond that SHALL return `409 conflict`.

#### Scenario: Block limit

- **WHEN** a user with 2000 blocks blocks another user
- **THEN** the response is `409 conflict`
