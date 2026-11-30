# Tasks

## 1. Schema and config

- [ ] 1.1 Add `migrations/00008_notifications.sql` per design (tables, trigger, indexes) and extend the migration test; verify up/down/up
- [ ] 1.2 Add `PUSH_PROVIDER`, `FCM_PROJECT_ID`, `FCM_CREDENTIALS_JSON`, `EXPO_ACCESS_TOKEN` to `internal/config` with validation tests (production rejects `console`; secrets never printed) and `.env.example`
- [ ] 1.3 Run `gofmt`, `go vet ./...`, `go test ./...` and `go build ./...`; all pass

## 2. Outbox and inbox

- [ ] 2.1 Implement `notify.Append` and the relay worker (LISTEN + poll, SKIP LOCKED batches, handler registry, backoff) with Postgres tests for rollback-on-append-failure, concurrent relays and exactly-once per recipient after a simulated crash
- [ ] 2.2 Append events in `social`, `crews` and `safety` transactions for every type in the inbox spec; tests assert each action produces the expected recipients and that declines produce none
- [ ] 2.3 Add list, unread-count and mark-read endpoints (block/suspension filtering, selectors validation) with handler tests; document in `api/openapi.yaml`
- [ ] 2.4 Run `gofmt`, `go vet ./...`, `go test ./...` and `go build ./...`; all pass

## 3. Push

- [ ] 3.1 Implement device registration/unregistration with token reassignment and session binding; tests cover shared phone, unknown token delete and logout teardown
- [ ] 3.2 Implement preferences GET/PATCH (merge, null clears quiet hours, validation) with handler tests; document in `api/openapi.yaml`
- [ ] 3.3 Implement push worker, rules (enabled, category, quiet hours wrap, active session), console/FCM/Expo providers with fake HTTP servers in tests for success, invalid token removal, retry/backoff and payload minimality
- [ ] 3.4 Run `gofmt`, `go vet ./...`, `go test ./...` and `go build ./...`; all pass

## 4. Retention

- [ ] 4.1 Extend the sweeper with 90-day notification, 7-day outbox and push-delivery cleanup; tests verify boundaries
- [ ] 4.2 Run `gofmt`, `go vet ./...`, `go test ./...` and `go build ./...`; all pass

## 5. Integration check

- [ ] 5.1 Smoke test with the console provider and two API instances: wave, mutual connection and crew approval produce inbox rows once each; quiet hours suppress push; logout stops push; logs contain no tokens, notes or phone numbers

## Workflow follow-up

- Archive after review so `notification-inbox` and `push-delivery` move into `openspec/specs/`.
