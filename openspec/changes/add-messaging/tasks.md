# Tasks

## 1. Schema, config and crypto

- [ ] 1.1 Add `migrations/00009_messaging.sql` per design (incl. crew backfill) and extend the migration test; verify up/down/up
- [ ] 1.2 Add `CHAT_ENCRYPTION_KEYS`, `CHAT_ENCRYPTION_ACTIVE_KEY`, `REALTIME_ALLOWED_ORIGINS` to `internal/config` with validation tests and `.env.example`; keys never printed
- [ ] 1.3 Implement the AES-GCM box with key rotation and AAD; tests for round trip, wrong AAD, unknown key and rotation
- [ ] 1.4 Run `gofmt`, `go vet ./...`, `go test ./...` and `go build ./...`; all pass

## 2. Conversations

- [ ] 2.1 Implement crew hooks (create, join with `joined_seq`, leave/remove, transfer, end) called from `crews` transactions; tests for history-from-join, rejoin and read-only after disband/archive
- [ ] 2.2 Implement direct conversations (connection required, pair uniqueness, read-only on disconnect, hidden while blocked) with hooks in `social` and `safety`; tests for every `conversations` scenario
- [ ] 2.3 Implement list (views, cursor), detail, crew conversation lookup, read position, unread totals and mute with handler tests; document in `api/openapi.yaml`
- [ ] 2.4 Run `gofmt`, `go vet ./...`, `go test ./...` and `go build ./...`; all pass

## 3. Messages

- [ ] 3.1 Implement send (sequence lock, idempotency, reply validation, rate limit), history (before/after), delete (tombstone, admin rights) and system messages; Postgres tests incl. concurrent sends and retry idempotency
- [ ] 3.2 Implement blocked-sender hiding and message push enqueue with 60-second collapse and preview preference; tests for burst, muted, online and previews off
- [ ] 3.3 Add handlers with handler tests for 200/201/204/400/403/404/409/429; document in `api/openapi.yaml`; assert bodies never appear in logs
- [ ] 3.4 Run `gofmt`, `go vet ./...`, `go test ./...` and `go build ./...`; all pass

## 4. Realtime gateway

- [ ] 4.1 Implement tickets (hash, one-time, 60 s) and the upgrade endpoint with origin check; tests for reuse, expiry, revoked session and bad origin
- [ ] 4.2 Implement the hub: presence, one socket per session (4001), revocation close (4003), keepalive, client frame validation (4400), typing throttle
- [ ] 4.3 Implement LISTEN/NOTIFY fan-out for message, read, conversation, notification and typing events with access and block filtering; test with two hub instances on one database
- [ ] 4.4 Document events and close codes in `api/realtime.md`
- [ ] 4.5 Run `gofmt`, `go vet ./...`, `go test ./...` and `go build ./...`; all pass

## 5. Integration check

- [ ] 5.1 Smoke test with two API instances: crew chat between members on different instances, idempotent retry, new member sees only later history, removed member loses socket events and REST access, block hides messages, direct chat read-only after disconnect, logout closes the socket; logs contain no bodies or tokens

## Workflow follow-up

- Archive after review so `conversations`, `chat-messages` and `realtime-gateway` move into `openspec/specs/`.
