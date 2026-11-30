# Proposal: Nearby travellers (Phase 6b)

## Why

The UI's "Travelers Nearby" screens let people find like-minded travellers around them (2, 5,
10 or 20 km), see them on a map, and find people nearby who are going on the same trip. Exact
location is the most sensitive data the app could hold, so this must be opt-in, coarse by
design, hard to triangulate, and fully under the user's control ("Your exact location is never
shared").

## What Changes

- Approximate location: the app reports its location; the server keeps only a ~1 km H3 cell,
  never the raw coordinates, and forgets it after 24 hours of no updates.
- Nearby settings: opt-in discoverability (off by default), how far away others can find you
  (nearby only / 5 km / 10 km / don't show my distance) and what others can see (interests,
  common trips).
- Nearby list with radius, "same trips" and interest filters, whole-kilometre distances, match
  percent and common trips; an optional trip filter powers "People Nearby on Trip".
- Map view with deliberately fuzzed pins.
- UI mapping: "Approximate distance" in "What others can see" corresponds to any distance
  visibility other than "don't show my distance"; basic profile info is always shown to
  people who can find you (that is what being discoverable means).
- Out of scope: background location tracking, live location sharing, "online" status, trips
  near you, location history, venue check-ins, notifications about nearby people.

Krozd's proximity pipeline (H3 cells, ring lookup around the caller's cell, same-cell write
skipping) is the reference for location handling, adapted to kilometre radii and without
storing coordinates. Krozd's "crossed paths" encounters are not part of this change. Safety
and matching reuse this project's block, suspension, report-pause and compatibility rules from
Phase 5.

## Capabilities

### New Capabilities

- `nearby-settings`: reporting and clearing approximate location, and nearby privacy settings.
- `nearby-discovery`: nearby list, map pins, filters, ordering and anti-triangulation rules.

### Modified Capabilities

None.

## Impact

- New migration: `user_locations`, `nearby_settings`.
- New `nearby` module using `safety` filters, `matching` compatibility and `plans` for common
  trips; the sweeper deletes stale locations.
- New endpoints documented in `api/openapi.yaml`. New dependency `github.com/uber/h3-go/v4`
  (pure Go since v4.6; Krozd uses an older cgo release); no PostGIS, and distances are computed between cell centres.
