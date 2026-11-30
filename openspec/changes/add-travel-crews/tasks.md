# Tasks

## 1. Schema

- [ ] 1.1 Add `migrations/00007_travel_crews.sql` per design and extend the migration test; verify up/down/up and that the one-owner and one-active-membership indexes reject violations
- [ ] 1.2 Run `gofmt`, `go vet ./...`, `go test ./...` and `go build ./...`; all pass

## 2. Crews

- [ ] 2.1 Implement eligibility (Go and SQL forms) with a shared fixture test proving both agree for women-only, age, block, sticky removal, completeness and membership cap
- [ ] 2.2 Implement crew create/get/patch/disband/list-mine and trip discovery (ordering, filters, cursor, non-member projection) with repository and service tests for every `crews` scenario
- [ ] 2.3 Add crew handlers with handler tests for 200/201/204/400/403/404/409; document in `api/openapi.yaml`
- [ ] 2.4 Run `gofmt`, `go vet ./...`, `go test ./...` and `go build ./...`; all pass

## 3. Membership

- [ ] 3.1 Implement join requests (create, idempotent repeat, limits, review list, approve with re-check under crew lock, decline, cancel) with Postgres tests incl. concurrent approvals for the last spot
- [ ] 3.2 Implement invites (connections only, owner re-invite of removed users, accept/decline with re-check) with tests
- [ ] 3.3 Implement roles, transfer, leave with succession, remove (sticky), auto-disband on last leave, with tests for every `crew-membership` scenario
- [ ] 3.4 Add membership handlers with handler tests; document in `api/openapi.yaml`
- [ ] 3.5 Run `gofmt`, `go vet ./...`, `go test ./...` and `go build ./...`; all pass

## 4. Lifecycle and reports

- [ ] 4.1 Extend the sweeper to archive finished crews and expire requests/invites; test archive timing in IST and that archived crews reject changes with 409
- [ ] 4.2 Accept `target_type: crew` in reports (owner attribution) with tests; update `api/openapi.yaml`
- [ ] 4.3 Run `gofmt`, `go vet ./...`, `go test ./...` and `go build ./...`; all pass

## 5. Integration check

- [ ] 5.1 Smoke test: create crew, discovery hides ineligible/blocked crews, request/approve until full, invite a connection, owner leaves (succession), remove member (sticky), disband, archive via sweeper; logs contain no messages, phone numbers or tokens

## Workflow follow-up

- Archive after review so `crews` and `crew-membership` move into `openspec/specs/`.
