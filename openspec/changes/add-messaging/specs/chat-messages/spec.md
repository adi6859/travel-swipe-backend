# Spec Delta

## Purpose

Defines sending, reading and deleting chat messages so they are delivered exactly once in a
stable order, stay private, and reach offline members through push.

## ADDED Requirements

### Requirement: Send a message

`POST /api/v1/conversations/{id}/messages` (authenticated) with `{client_message_id (UUID),
body (1-4000 characters after trimming), reply_to (message ID, optional)}` SHALL store the
message with the next conversation sequence and return `201` with `id`, `seq`, `sender`,
`body`, `reply_to` and `created_at`.

#### Scenario: Sequence

- **WHEN** two members send messages concurrently
- **THEN** they receive distinct consecutive sequence numbers

#### Scenario: Empty body

- **WHEN** the body is only whitespace
- **THEN** the response is `400 invalid_argument` with `details.body`

### Requirement: Idempotent send

A repeat send with the same sender, conversation and `client_message_id` SHALL return `200`
with the original message and SHALL NOT create another message.

#### Scenario: Network retry

- **WHEN** a client retries a send after a timeout
- **THEN** exactly one message exists and both responses carry the same `id` and `seq`

### Requirement: Send rules

Sending SHALL require access to an `active` conversation (`404` without access, `409` with
`details.reason = "conversation_read_only"`). `reply_to` SHALL reference a visible message in
the same conversation (else `400`). Sends SHALL be limited to 30 per minute per user (`429`).

#### Scenario: Reply to another conversation

- **WHEN** `reply_to` belongs to a different conversation
- **THEN** the response is `400 invalid_argument`

### Requirement: Read history

`GET /api/v1/conversations/{id}/messages` SHALL return visible messages with at most one of
`before_seq` (older, newest first) or `after_seq` (newer, oldest first), 1-100 per page
(default 50). Without either it SHALL return the newest page. Both returns `400`.

#### Scenario: Catch up

- **WHEN** a client that last saw seq 120 requests `after_seq=120`
- **THEN** it receives messages 121 onward in ascending order

### Requirement: Delete a message

`DELETE /api/v1/conversations/{id}/messages/{message_id}` SHALL be allowed for the sender, and
in crew conversations for the owner or an admin; others get `403`. The body SHALL be erased and
the message returned as a tombstone (`deleted: true`, no body). Repeat returns `204`.

#### Scenario: Admin removes spam

- **WHEN** a crew admin deletes a member's message
- **THEN** everyone sees a tombstone at that sequence

### Requirement: System messages

Crew conversations SHALL receive system messages (no sender, `kind: system`) for member
joined, left, removed, ownership transferred and crew disbanded or archived.

#### Scenario: Member leaves

- **WHEN** a member leaves a crew
- **THEN** the conversation gets a system message naming that member

### Requirement: Blocked senders in crew chat

When the caller and a sender are in a block relationship, that sender's messages SHALL be
returned to the caller as `hidden: true` without body or sender card, and SHALL NOT trigger
push or live events to the caller.

#### Scenario: Blocked member speaks

- **WHEN** a member the caller blocked sends a crew message
- **THEN** the caller sees a hidden placeholder at that sequence

### Requirement: Message privacy

Message bodies SHALL be encrypted at rest and SHALL NOT appear in logs or error responses.
Former members SHALL NOT receive messages sent after they left.

#### Scenario: Database read

- **WHEN** the messages table is read directly
- **THEN** bodies are ciphertext

### Requirement: Push for offline recipients

A message SHALL push to members who are not the sender, not online, not muted, not blocked
with the sender, and allowed by their preferences; at most one push per conversation per
recipient per 60 seconds. The body preview SHALL be included only if `message_previews` is on.

#### Scenario: Burst of messages

- **WHEN** five messages arrive within 60 seconds for an offline member
- **THEN** that member receives one push

#### Scenario: Previews off

- **WHEN** the recipient disabled message previews
- **THEN** the push says only who wrote in which conversation
