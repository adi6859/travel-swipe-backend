# Tasks

## 1. Schema

- [x] 1.1 Add `migrations/00004_trip_discovery.sql` (tables, constraints, indexes, down) per design and extend the migration test; verify up/down/up passes against the test database
- [x] 1.2 Run `gofmt`, `go vet ./...`, `go test ./...` and `go build ./...`; all pass

## 2. Saved trips and swipes

- [x] 2.1 Export `catalog.Repository.CardsByIDs` and `catalog.CardResponse` without changing Explore output; verify existing catalog tests pass unchanged
- [x] 2.2 Implement discovery repository (save, unsave, list with keyset, cap under advisory lock, swipe upsert, skip/maybe/interested side effects) with repository tests against Postgres covering cap, idempotency, action replacement and status-change visibility
- [x] 2.3 Implement service and handlers for `PUT/DELETE/GET /api/v1/users/me/saved-trips` and `POST /api/v1/trips/{id}/swipe` incl. per-user swipe limiter; handler tests cover 204/200/400/404/409/429 and unknown keys
- [x] 2.4 Document the four endpoints in `api/openapi.yaml`
- [x] 2.5 Run `gofmt`, `go vet ./...`, `go test ./...` and `go build ./...`; all pass

## 3. Ranking policy and Travel DNA

- [x] 3.1 Implement `discovery/ranking.go` (signals, weights, budget ceilings, style rules, match percent, reasons, popular mode) as pure functions; table-driven tests prove each spec ranking scenario, duplicate-interest crediting once, perfect fit = 100 and that gender/age cannot influence order
- [x] 3.2 Implement `discovery/dna.go` and `GET /api/v1/users/me/travel-dna`; tests cover profile-only, empty profile, behaviour shift, fewer than 5 swipes and skips not counting; document in `api/openapi.yaml`
- [x] 3.3 Run `gofmt`, `go vet ./...`, `go test ./...` and `go build ./...`; all pass

## 4. Feed endpoint

- [x] 4.1 Add `catalog.Repository.FeedCandidates` (eligibility, exclusions, popularity, candidate cap) with repository tests for sold-out, saved, recently skipped and 31-day-old skip cases
- [x] 4.2 Implement feed cursor (user, profile version, snapshot, keyset; 400/409 rules) with unit tests for tampering, other-user, stale profile and 24-hour expiry
- [x] 4.3 Implement `GET /api/v1/feed` service + handler with `interested_count`; handler tests cover personalised vs popular mode, limit validation, pagination without repeats after swipes, and 409 after a profile edit
- [x] 4.4 Document `GET /api/v1/feed` and `FeedCard` in `api/openapi.yaml`
- [x] 4.5 Run `gofmt`, `go vet ./...`, `go test ./...` and `go build ./...`; all pass

## 5. Trip detail flags

- [x] 5.1 Add `saved`, `interested` and `interested_count` to trip detail; handler test shows per-caller flags and counts excluding suspended users; update `TripDetail` in `api/openapi.yaml`
- [x] 5.2 Run `gofmt`, `go vet ./...`, `go test ./...` and `go build ./...`; all pass

## 6. Integration check

- [x] 6.1 Smoke test against the local stack with seeded trips: two users with different profiles get different first pages, skip/maybe/interested/unsave flows behave as specified, Travel DNA changes after swipes, and logs contain no tokens or phone numbers

## Workflow follow-up

- Archive the change after review so `trip-feed`, `saved-trips`, `travel-dna` and the `trip-catalog` update move into `openspec/specs/`.
