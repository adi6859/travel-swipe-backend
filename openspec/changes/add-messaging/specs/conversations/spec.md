# Spec Delta

## Purpose

Defines who can talk where: one group conversation per crew that follows membership, and
direct conversations between connected travellers, plus listing, read positions and mute.

## ADDED Requirements

### Requirement: Crew conversation follows membership

Each crew SHALL have exactly one conversation created with the crew. Joining SHALL grant access
from the join point onward; leaving or removal SHALL revoke access immediately. Rejoining SHALL
grant access from the new join point only.

#### Scenario: New member history

- **WHEN** a member joins after 40 messages were sent
- **THEN** they can read messages sent after joining and not the earlier 40

#### Scenario: Removed member

- **WHEN** a removed member requests the crew conversation
- **THEN** the response is `404 not_found`

### Requirement: Crew conversation state

A crew conversation SHALL be `active` while the crew is open, full or closed, and `read_only`
once archived or disbanded; members at that moment keep read access.

#### Scenario: Disbanded crew

- **WHEN** a member sends a message after the crew is disbanded
- **THEN** the response is `409 conflict` with `details.reason = "conversation_read_only"`

### Requirement: Get the crew conversation

`GET /api/v1/crews/{id}/conversation` (authenticated) SHALL return the conversation for a
current member, or for a former member if they were a member when it became read-only, and
`404 not_found` otherwise.

#### Scenario: Non-member

- **WHEN** a non-member requests it
- **THEN** the response is `404 not_found`

### Requirement: Open a direct conversation

`POST /api/v1/conversations/direct` (authenticated) with `{user_id}` SHALL return the single
conversation for that pair, `201` when created and `200` when it exists. Not connected returns
`403 forbidden`; blocked, suspended or unknown users and self return `404 not_found`.

#### Scenario: Repeat open

- **WHEN** connected users A and B both open a direct conversation
- **THEN** both receive the same conversation ID

#### Scenario: Not connected

- **WHEN** A opens a conversation with a user who is not a connection
- **THEN** the response is `403 forbidden`

### Requirement: Direct conversation follows the relationship

A direct conversation SHALL become `read_only` when the connection is removed and `active`
again when the users reconnect. While either user blocks the other it SHALL be hidden from both
users' lists and return `404 not_found`.

#### Scenario: Disconnected

- **WHEN** A removes B as a connection
- **THEN** the conversation stays listed for both as `read_only` and sending returns `409`

#### Scenario: Blocked

- **WHEN** A blocks B
- **THEN** neither A nor B can list or open the conversation

### Requirement: List conversations

`GET /api/v1/conversations` (authenticated) with `view` (`all` default, `crews`, `direct`,
`unread`) SHALL return accessible conversations ordered by last activity descending then ID,
1-50 per page (default 20), each with type, title, crew or other-user card, last message
preview, `unread`, `muted_until` and `state`, with a caller- and view-bound cursor.

#### Scenario: Unread view

- **WHEN** the caller uses `view=unread`
- **THEN** only conversations with `unread > 0` are returned

#### Scenario: Cursor from another view

- **WHEN** a cursor issued for `view=crews` is used with `view=direct`
- **THEN** the response is `400 invalid_argument`

### Requirement: Read position and unread count

`PUT /api/v1/conversations/{id}/read` with `{seq}` SHALL move the caller's read position
forward only (clamped to the latest sequence) and return `204`. `unread` SHALL equal messages
after the read position; sending a message SHALL move the sender's read position to it.

#### Scenario: Backwards

- **WHEN** the caller sends a `seq` lower than their position
- **THEN** the position is unchanged and the response is `204`

### Requirement: Total unread

`GET /api/v1/conversations/unread-count` (authenticated) SHALL return `{"conversations": n,
"messages": m}` over accessible, unmuted conversations.

#### Scenario: Muted excluded

- **WHEN** the only unread conversation is muted
- **THEN** both counts are 0

### Requirement: Mute a conversation

`PUT /api/v1/conversations/{id}/mute` with `{until}` (future RFC 3339 time, or null for
indefinitely) SHALL mute pushes for the caller; `DELETE` SHALL unmute. Both return `204`.

#### Scenario: Muted

- **WHEN** the caller muted a conversation
- **THEN** new messages there produce no push for the caller but still count as unread in the
  conversation
