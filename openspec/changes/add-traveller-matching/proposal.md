# Proposal: Traveller matching and safety baseline (Phase 5)

## Why

"Find your people" starts when users can say which trip and departure they plan to take and
see compatible travellers planning the same thing. Exposing users to each other is only safe
if blocking, reporting and admin suspension exist first, so this change ships matching
together with that safety baseline.

## What Changes

- Trip plans: a user declares interest in a trip for a specific departure or a flexible month,
  marks it `interested` or `booked`, and opts in per plan to be visible to co-travellers.
- Co-travellers on a trip and "Travel Match" across all of a user's plans, ranked by
  rule-based compatibility from the travel profile, with women-only and age filters.
- Public traveller profiles (no phone, no date of birth - age only).
- Blocking with immediate, symmetric hiding and an idempotent API.
- User reports, an admin review queue, and admin suspend/unsuspend that revokes sessions.
- Out of scope: waves and connections (Phase 6), crews (Phase 7), notifications about matches
  (Phase 8), location/nearby matching, ID verification, photo moderation, AI matching.

Adapted from Krozd: the block orchestration rules (single block check, side effects re-applied
on re-block, unblock is non-restorative, shared groups untouched), viewer-context fields on
profile reads, and mutual-count style compatibility signals. Krozd stores reports as a flag on
blocks and returns 401 for denials; this change uses a separate reports table and 403/404.

## Capabilities

### New Capabilities

- `trip-plans`: declaring, changing, listing and ending plans for trips, and plan visibility.
- `traveller-matching`: co-travellers per trip, Travel Match across plans, compatibility
  explanation, filters and exclusions.
- `traveller-profiles`: what other users can see about a traveller and when it is hidden.
- `user-blocking`: blocking, unblocking, listing blocks and the hiding guarantees.
- `user-reporting`: reporting users, automatic visibility pause, admin review and suspension.

### Modified Capabilities

None.

## Impact

- New migration: `trip_plans`, `user_blocks`, `user_reports`.
- New modules `plans`, `matching`, `safety` (blocks, reports); `users` gains public profile
  read; admin routes gain report review and suspension.
- A shared block-exclusion SQL helper that every later user-to-user feature reuses.
- New endpoints documented in `api/openapi.yaml`; no new external dependencies.
