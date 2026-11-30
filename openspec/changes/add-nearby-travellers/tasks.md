# Tasks

## 1. Schema and config

- [x] 1.1 Add the `nearby_travellers` migration (next free number) per design and extend the migration test; verify up/down/up
- [x] 1.1a Add `github.com/uber/h3-go/v4` (v4.6+, pure Go); confirm `go build` and `go test` work with `CGO_ENABLED=0`; test that the ring disk covers each radius
- [x] 1.2 Add `NEARBY_PIN_SECRET` (required in production, never printed) to `internal/config` with tests and `.env.example`
- [x] 1.3 Run `gofmt`, `go vet ./...`, `go test ./...` and `go build ./...`; all pass

## 2. Location and settings

- [x] 2.1 Implement `PUT/DELETE /api/v1/users/me/location` (H3 conversion, same-cell write skip, rate limit) with tests proving raw coordinates are not stored or logged
- [x] 2.2 Implement `GET/PATCH /api/v1/users/me/nearby-settings` (defaults, merge, profile-complete check) with handler tests
- [x] 2.3 Add a location sweeper (own advisory lock, started and stopped with the social sweeper) that deletes locations older than 7 days; test the boundary
- [x] 2.4 Document endpoints in `api/openapi.yaml`
- [x] 2.5 Run `gofmt`, `go vet ./...`, `go test ./...` and `go build ./...`; all pass

## 3. Discovery

- [x] 3.1 Implement the candidate query (H3 ring lookup, great-circle distance on cell centres, reach, staleness, safety filters, filters) with Postgres tests for every `nearby-discovery` and reach scenario
- [x] 3.2 Implement ordering, cursor (cell-bound) and `GET /api/v1/nearby` with handler tests for 200/400/403/409/429
- [x] 3.3 Implement fuzzed pins and `GET /api/v1/nearby/map`; tests for daily stability, 500 m bound and hidden users excluded
- [x] 3.4 Document endpoints in `api/openapi.yaml`
- [x] 3.5 Run `gofmt`, `go vet ./...`, `go test ./...` and `go build ./...`; all pass

## 4. Integration check

- [x] 4.1 Smoke test: three users at known points; radius chips, reach limits, hidden distance, same-trip filter, block exclusion and map fuzzing behave as specified; logs contain no coordinates, phone numbers or tokens

## Workflow follow-up

- Archive after review so `nearby-settings` and `nearby-discovery` move into `openspec/specs/`.
