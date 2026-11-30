# Proposal: Trip discovery (Phase 4)

## Why

The app's core screen is a swipe deck of trips, but the backend only offers a filterable
Explore list that ignores who is asking. Users need a personal feed ranked against their
travel profile, a way to keep the trips they like, and a feed that stops showing trips they
already rejected. Saved trips are also the first signal later phases build on (matching, crews).

## What Changes

- Add a personalised trip feed (`GET /api/v1/feed`) ranked by rule-based, explainable scoring
  against the caller's travel profile, with a non-personalised fallback for incomplete profiles.
- Add the three swipe actions from the UI: Skip (hide for 30 days), Maybe (save) and
  I'm Interested (save and count the caller among interested travellers).
- Show a profile-fit `match_percent` ("96% match") and an `interested_count` ("24 travelers
  interested") on feed cards and trip detail.
- Add saved trips: save, unsave and list the caller's saved trips.
- Add "My Travel DNA": per-dimension scores from the travel profile and swipe behaviour.
- Show whether the caller saved or is interested in a trip on trip detail.
- Out of scope: departure plans and showing who is interested (Phase 5), any AI/ML ranking,
  feed filters (category/month/price - Explore already covers those), collaborative filtering,
  push or email about saved trips, price-drop alerts, sharing saved lists.

Adapted from Krozd: the discovery rules that duplicate interests never multiply a score, that
an empty personalised result is never disguised as personalised, that ranking excludes gender
and age, and that a response reports its effective mode; and Krozd's owner-scoped saved list
with caller-bound keyset cursors. Krozd's event/venue/session ranking is not carried over.

## Capabilities

### New Capabilities

- `trip-feed`: the personalised swipe deck, its ranking signals and explanations, swipe
  actions, interested counts and how swiped trips leave and re-enter the deck.
- `saved-trips`: a user's saved trips - save, unsave, list, limits and how saved trips that
  are no longer published are shown.
- `travel-dna`: the caller's Travel DNA dimension scores and how they are computed.

### Modified Capabilities

- `trip-catalog`: trip detail additionally reports `saved`, `interested` and
  `interested_count`.

## Impact

- New migration with two tables (swipes, saved trips); no change to existing tables.
- New `internal/modules/discovery` module; `catalog` exposes card loading for reuse and adds
  `saved` to trip detail.
- New endpoints in `api/openapi.yaml`; additive fields on `TripDetail`.
- No new external dependencies or configuration beyond optional ranking/limit env defaults.
