# Tasks

## 1. Schema

- [x] 1.1 Add `migrations/00006_social_waves.sql` per design and extend the migration test; verify up/down/up and that the pair unique index rejects a second pending wave in reverse direction
- [x] 1.2 Run `gofmt`, `go vet ./...`, `go test ./...` and `go build ./...`; all pass

## 2. Waves

- [x] 2.1 Implement `social` wave repository/service with the pair lock (send, reverse-wave match, idempotent repeat, connected 409, quotas, cooldown, accept, private decline projection, cancel) with Postgres tests incl. two concurrent opposite waves producing exactly one connection
- [x] 2.2 Add wave handlers (`POST /users/{id}/waves`, accept, decline, cancel, received, sent lists with cursors) with handler tests for 200/201/204/400/404/409/429; document in `api/openapi.yaml`
- [x] 2.3 Add the wave expiry sweeper with single-instance advisory lock and graceful shutdown; test that expired waves are persisted and free the pair
- [x] 2.4 Run `gofmt`, `go vet ./...`, `go test ./...` and `go build ./...`; all pass

## 3. Connections

- [x] 3.1 Implement connection listing with `q` and query-bound cursor, removal, cap, suspended/deleted omission, with repository tests
- [x] 3.2 Add `GET /api/v1/users/me/connections` and `DELETE /api/v1/users/me/connections/{user_id}` with handler tests; document in `api/openapi.yaml`
- [x] 3.3 Extend `GET /api/v1/users/{id}` (matching module, via its `RelationReader`) with `viewer.connection_status` and block-aware `viewer.mutual_connections`; tests cover each status and the blocked-mutual case; update `api/openapi.yaml`
- [x] 3.4 Run `gofmt`, `go vet ./...`, `go test ./...` and `go build ./...`; all pass

## 4. Block integration

- [x] 4.1 Wire the block hook so blocking cancels pending waves both ways and removes the connection; test re-block re-applies and unblock restores nothing
- [x] 4.2 Run `gofmt`, `go vet ./...`, `go test ./...` and `go build ./...`; all pass

## 5. Integration check

- [x] 5.1 Smoke test: wave/wave-back match, accept, private decline as seen by sender, cooldown, quota, cancel, remove connection, block cleanup; logs contain no notes, phone numbers or tokens

## Workflow follow-up

- Archive after review so `waves` and `connections` move into `openspec/specs/`.
