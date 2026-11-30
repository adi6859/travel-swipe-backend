# Proposal: Travel crews (Phase 7)

## Why

"Form your crew" is the product's goal: travellers who found each other need a small group
around a specific trip and departure, with clear ownership, admission control and safety rules
(women-only crews, age ranges, capacity), before they can chat and travel together.

## What Changes

- Crews tied to a published trip and a departure or month: create, view, edit, close, disband,
  auto-archive after the trip ends.
- Discovery of joinable crews on a trip, filtered by the caller's eligibility and blocks.
- Membership: join requests with approve/decline, invitations to connections, leave, remove
  (sticky), roles (owner, admin, member), ownership transfer and succession.
- Safety rules: capacity 2-20, women-only crews, optional age range, profile completeness,
  block-aware discovery and admission, reports on crews.
- Out of scope: crew chat (Phase 8 messaging change creates each crew's conversation),
  notifications (Phase 8), expense splitting, shared itineraries, booking on behalf of a crew,
  paid or public crews without a trip.

Adapted from Krozd circles: owner/admin/member roles, sticky removal, owner succession (oldest
admin, else oldest member), auto-dissolve when the last member leaves, idempotent member add,
and one membership row per stint. New relative to Krozd: capacity limits, eligibility rules,
trip-bound lifecycle and a dedicated join-request model.

## Capabilities

### New Capabilities

- `crews`: crew creation, eligibility rules, discovery, detail, editing and lifecycle states.
- `crew-membership`: join requests, invitations, roles, leaving, removal, transfer and limits.

### Modified Capabilities

None.

## Impact

- New migration: `crews`, `crew_members`, `crew_join_requests`, `crew_invites`; widens
  `user_reports.target_type` to include `crew`.
- New `crews` module; sweeper extended to archive finished crews and expire requests/invites.
- New endpoints documented in `api/openapi.yaml`.
