# Proposal: Waves and connections (Phase 6)

## Why

After finding compatible co-travellers, users need a low-pressure, consent-based way to
connect. A wave signals interest; only when both people wave does a connection form, which
later unlocks 1:1 chat and crew invites. Nobody can be messaged by a stranger.

## What Changes

- Waves: send a wave (optionally about a trip, with a short note), wave back to accept,
  decline privately, cancel, and list received and sent waves; waves expire after 14 days.
- Connections: created only by mutual waves; list, search and remove connections.
- Connection state and mutual-connection count on traveller profiles.
- Anti-spam limits: daily wave quota, pending-wave cap and a re-wave cooldown.
- Block integration: a block cancels pending waves and removes the connection.
- UI mapping (one concept, no separate friend system): "Add Friend" and "Wave" both send a
  wave; the Friend Requests screen lists received and sent waves; My Friends lists
  connections; "It's a Wave Back!" is the `matched` response with compatibility reasons.
- Out of scope: separate friend requests, follow/followers, notifications about waves
  (Phase 8 notification change), 1:1 chat (Phase 8 messaging change), contact-book import,
  "people you may know" suggestions.

Adapted from Krozd's intent workflow (`sent -> accepted|rejected|cancelled|expired`, creation
gate with outgoing-pending cap and reject cooldown, partial unique index on pending pairs) and
its connection list (keyset on name, query-bound cursor). Unlike Krozd, duplicate protection is
pair-wide (a reverse pending wave completes the match instead of creating a second wave),
expiry is applied on read and by a sweeper, and a decline is never revealed to the sender.

## Capabilities

### New Capabilities

- `waves`: sending, answering, cancelling, expiring and listing waves, and their limits.
- `connections`: how connections form and end, listing and searching them, and connection
  state shown on traveller profiles.

### Modified Capabilities

None.

## Impact

- New migration: `waves`, `connections`.
- New `social` module; `safety` block side effects extended (cancel waves, remove connection);
  traveller profile response gains `viewer.connection_status` and `mutual_connections`.
- A small background sweeper marks expired waves (runs inside the API process).
- New endpoints documented in `api/openapi.yaml`.
