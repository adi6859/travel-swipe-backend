# Proposal: Messaging and realtime (Phase 8b)

## Why

A crew forms but cannot plan the trip without talking, and connected travellers need a private
way to talk before deciding to travel together. Chat must follow crew membership and
connections exactly, respect blocks, survive retries on bad mobile networks, and deliver
instantly when the app is open.

## What Changes

- Every crew gets a group conversation that follows membership automatically, with system
  messages for joins, exits and ownership changes.
- Direct conversations between connected users; they become read-only when the connection
  ends or either user blocks the other.
- Messages with idempotent sending, sequence-based history, deletion, read positions, unread
  counts and mute.
- A WebSocket gateway for live events (new and deleted messages, read updates, notifications,
  typing) authenticated with short-lived one-time tickets.
- Push for offline recipients through the notifications push pipeline.
- Out of scope: attachments and images, voice, reactions, message editing, search, read
  receipts visible to others, chat with non-connections, end-to-end encryption.

Adapted from Krozd: per-conversation server sequence, read positions with unread = latest minus
last read, history visible from the member's join point, AES-GCM encryption at rest with key
rotation, Postgres LISTEN/NOTIFY fan-out, push skip rules (self, muted, online, collapse).
Deliberately not copied: creating conversations from client-supplied participant lists (direct
chat here takes one `user_id` and requires a connection); 401 for forbidden actions. New
relative to Krozd: `client_message_id` idempotency, typing, socket tickets, rate limits.

## Capabilities

### New Capabilities

- `conversations`: crew and direct conversations, access rules, listing, read positions,
  unread counts, mute.
- `chat-messages`: sending, history, deletion, system messages, privacy and offline push.
- `realtime-gateway`: tickets, WebSocket connection lifecycle, server events, typing.

### Modified Capabilities

None.

## Impact

- New migration: `conversations`, `conversation_members`, `messages`, `realtime_tickets`,
  `realtime_presence`; `push_deliveries` gains `dedup_key`.
- New `chat` and `realtime` modules; `crews` calls chat membership hooks inside its
  transactions; `social` and `safety` mark direct conversations read-only.
- New config: `CHAT_ENCRYPTION_KEYS` (secret), `CHAT_ENCRYPTION_ACTIVE_KEY`,
  `REALTIME_ALLOWED_ORIGINS`.
- Dependency: a WebSocket library (`github.com/coder/websocket`).
- New endpoints documented in `api/openapi.yaml`; WebSocket events documented in
  `api/realtime.md`.
