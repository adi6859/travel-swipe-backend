# Tasks

## 1. Schema

- [x] 1.1 Add `migrations/00005_traveller_matching.sql` per design and extend the migration test; verify up/down/up passes
- [x] 1.2 Run `gofmt`, `go vet ./...`, `go test ./...` and `go build ./...`; all pass

## 2. Safety foundation (blocks)

- [x] 2.1 Implement `safety` blocks repository/service (`EitherBlocked`, `NotBlockedSQL`, block/unblock/list with cap and keyset) with repository tests for idempotency, self-block, cap and deleted targets
- [x] 2.2 Add `POST/GET/DELETE /api/v1/users/me/blocks` handlers with handler tests for 201/200/204/400/404/409; document in `api/openapi.yaml`
- [x] 2.3 Run `gofmt`, `go vet ./...`, `go test ./...` and `go build ./...`; all pass

## 3. Public traveller profiles

- [x] 3.1 Add `GET /api/v1/users/{id}` (age in IST, gender masking, travel profile subset, viewer context, 404 for blocked/suspended/deleted) with handler tests proving phone and DOB never appear and a router test for `/users/me` vs `/users/:id`; document in `api/openapi.yaml`
- [x] 3.2 Run `gofmt`, `go vet ./...`, `go test ./...` and `go build ./...`; all pass

## 4. Trip plans

- [x] 4.1 Implement `plans` repository/service (upsert with departure-or-month validation, sold-out allowed, completeness gate for visibility, 20-plan cap, delete, list upcoming/past with keyset) with repository and service tests for every trip-plans scenario
- [x] 4.2 Add `PUT/DELETE /api/v1/trips/{id}/plan` and `GET /api/v1/users/me/plans` handlers with handler tests; document in `api/openapi.yaml`
- [x] 4.3 Run `gofmt`, `go vet ./...`, `go test ./...` and `go build ./...`; all pass

## 5. Matching

- [x] 5.1 Implement `matching/compatibility.go` as a pure function with table-driven tests (match percent, 64 cap without a shared language, habits, missing data, protected attributes not accepted)
- [x] 5.2 Implement co-traveller and Travel Match queries (reciprocity, tiers, filters, women-only gate, exclusions incl. blocks/suspension/pause, `total`, keyset cursor) with repository tests against Postgres
- [x] 5.3 Add `GET /api/v1/trips/{id}/co-travellers` and `GET /api/v1/users/me/matches` handlers with handler tests for 200/400/403; document in `api/openapi.yaml`
- [x] 5.4 Run `gofmt`, `go vet ./...`, `go test ./...` and `go build ./...`; all pass

## 6. Reporting and moderation

- [x] 6.1 Implement reports (create, dedupe, 20/day limit, confidentiality, computed pause) with repository tests including the third-reporter pause and its lifting on resolve
- [x] 6.2 Implement admin report queue, resolve, suspend/unsuspend (session revocation reason `admin`) with handler tests incl. 409 on resolved reports and suspended-user token rejection; document user and admin endpoints in `api/openapi.yaml`
- [x] 6.3 Run `gofmt`, `go vet ./...`, `go test ./...` and `go build ./...`; all pass

## 7. Integration check

- [x] 7.1 Smoke test with four seeded users on one trip: visibility opt-in/out, reciprocity 403, women-only gate, block hides both ways, three reports pause a user and dismissal restores them, suspension revokes sessions; logs contain no phone numbers or tokens

## Workflow follow-up

- Archive after review so the five new capabilities move into `openspec/specs/`.
