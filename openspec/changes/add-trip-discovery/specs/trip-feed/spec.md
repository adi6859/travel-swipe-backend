# Spec Delta

## Purpose

A personal swipe deck of bookable trips ranked against the caller's travel profile, with a
match percentage, plain-language reasons, an interested-travellers count, and Skip / Maybe /
I'm Interested actions that remove trips from the deck.

## ADDED Requirements

### Requirement: Serve the personal feed

`GET /api/v1/feed` (authenticated) SHALL return `200` with `trips` (feed cards), `next_cursor`
and `mode` (`personalized` or `popular`). Page size `limit` SHALL be 1-30 (default 10); other
values SHALL return `400 invalid_argument` with `details.limit`.

#### Scenario: First page

- **WHEN** a user with a complete travel profile requests the feed without a cursor
- **THEN** the response is `200` with up to 10 cards, `mode: personalized` and a `next_cursor` when more trips remain

#### Scenario: Invalid page size

- **WHEN** `limit=0` or `limit=31` is sent
- **THEN** the response is `400 invalid_argument` with `details.limit`

### Requirement: Feed eligibility

The feed SHALL contain only trips that are published, whose source rights are current, and
that have at least one upcoming departure that is not sold out. It SHALL exclude trips the
caller saved (including trips marked `maybe` or `interested`) and trips the caller skipped
within the last 30 days.

#### Scenario: Saved trip never reappears

- **WHEN** the caller has saved a trip
- **THEN** that trip is absent from every feed page while it stays saved

#### Scenario: Skipped trip returns after the cooldown

- **WHEN** the caller skipped a trip 31 days ago and the trip is still eligible
- **THEN** the trip can appear in the feed again

#### Scenario: Sold-out trip

- **WHEN** every upcoming departure of a trip is sold out
- **THEN** the trip is not in the feed

### Requirement: Rank by profile fit

In `personalized` mode the feed SHALL rank trips by a deterministic score from: shared
interests, price fit with the caller's budget band, fit with the caller's travel styles, how
soon the next open departure is, recent popularity, and listing freshness. Ties SHALL break by
trip ID.

#### Scenario: More shared interests rank higher

- **WHEN** two trips are equal on every signal except that one shares three of the caller's interests and the other shares one
- **THEN** the trip sharing three interests is ranked first

#### Scenario: Within budget ranks higher

- **WHEN** two trips are equal except that only one has a departure priced within the caller's budget band
- **THEN** the trip within budget is ranked first

#### Scenario: Stable order

- **WHEN** the same user requests the first page twice with no data changes in between
- **THEN** both responses list the same trips in the same order

### Requirement: Ranking fairness constraints

Ranking SHALL NOT use the caller's or any other user's gender, age or date of birth. A trip
tagged with the same interest more than once, or matching an interest through several paths,
SHALL be credited for that interest once.

#### Scenario: Profile gender changes

- **WHEN** a user changes only their gender and requests the first page again
- **THEN** the trips and their order are unchanged

### Requirement: Fall back when the profile cannot personalise

When the caller has no interests and no budget band saved, the feed SHALL return
`mode: popular`, ranked by recent popularity and next departure date, and SHALL NOT label any
card with profile-fit reasons.

#### Scenario: New user with empty travel profile

- **WHEN** a user who never saved a travel profile requests the feed
- **THEN** the response has `mode: popular` and no card has a `shared_interests` or `within_budget` reason

### Requirement: Explain each card

Each feed card SHALL contain the trip card fields used by Explore, `interested_count`, and
`match` holding `match_percent` (integer 0-100 measuring profile fit from interests, budget and
travel style only; null in `popular` mode), `shared_interests` and `reasons`: an ordered list
from `shared_interests`, `within_budget`, `travel_style`, `departs_soon`, `popular`, `new`.

#### Scenario: Card shares interests

- **WHEN** a card is included because it shares `trekking` and `mountains` with the caller
- **THEN** its reasons include `shared_interests` and the card lists those two slugs in `match.shared_interests`

#### Scenario: Perfect profile fit

- **WHEN** a trip shares three of the caller's interests, is within budget and fits a travel style
- **THEN** its `match.match_percent` is 100 regardless of departure date or popularity

#### Scenario: Unset profile parts are ignored

- **WHEN** the caller has interests but no budget band or travel styles, and a trip shares all of the caller's interests (up to three)
- **THEN** its `match.match_percent` is 100

#### Scenario: Popular mode

- **WHEN** the feed is in `popular` mode
- **THEN** every card has `match.match_percent: null`

### Requirement: Count interested travellers

`interested_count` on feed cards and trip detail SHALL equal the number of distinct active
(not suspended or deleted) users whose current swipe on the trip is `interested`. No endpoint in
this capability SHALL reveal which users are interested.

#### Scenario: Interested then unsaved

- **WHEN** a user marks a trip `interested` and later unsaves it
- **THEN** the trip's `interested_count` goes up by one and then back down by one

### Requirement: Paginate the feed consistently

`next_cursor` SHALL be opaque, bound to the caller, and continue the same ranking snapshot so a
trip appears at most once across pages. A cursor from another user or a malformed cursor SHALL
return `400 invalid_argument` with `details.cursor`; a cursor issued before the caller's travel
profile changed SHALL return `409 conflict`.

#### Scenario: Swipe between pages

- **WHEN** the caller swipes trips from page one and then requests page two with its cursor
- **THEN** page two contains no trip from page one and none of the swiped trips

#### Scenario: Profile edited mid-session

- **WHEN** the caller updates their travel profile and then sends an older cursor
- **THEN** the response is `409 conflict` and the client restarts from the first page

### Requirement: Swipe on a trip

`POST /api/v1/trips/{id}/swipe` (authenticated) with `action` `skip`, `maybe` or `interested`
SHALL return `200` with `action`, `saved` and `interested`. `maybe` SHALL save the trip;
`interested` SHALL save it and mark the caller interested; `skip` SHALL hide it for 30 days and
remove it from saved trips. A new action SHALL replace the previous one; repeats are no-ops.

#### Scenario: Maybe saves the trip

- **WHEN** the caller swipes `maybe` on a published trip
- **THEN** the response is `200` with `saved: true`, `interested: false` and the trip appears first in saved trips

#### Scenario: Interested

- **WHEN** the caller swipes `interested` on a published trip
- **THEN** the response is `200` with `saved: true`, `interested: true` and the trip's `interested_count` increases by one

#### Scenario: Maybe after interested

- **WHEN** the caller swipes `maybe` on a trip they marked `interested`
- **THEN** the trip stays saved with its original saved time and the caller is no longer counted as interested

#### Scenario: Skip a saved trip

- **WHEN** the caller skips a trip they had saved
- **THEN** the response is `200` with `saved: false`, `interested: false` and the trip is no longer in saved trips

#### Scenario: Trip not viewable

- **WHEN** the trip ID is unknown, a draft or hidden
- **THEN** the response is `404 not_found`

#### Scenario: Unknown action

- **WHEN** the action is not `skip`, `maybe` or `interested`, or the body has unknown keys
- **THEN** the response is `400 invalid_argument`

### Requirement: Limit swipe rate

Swipes SHALL be limited to 300 per user per hour; further swipes SHALL return
`429 too_many_requests` with `Retry-After`.

#### Scenario: Automated swiping

- **WHEN** a user sends a 301st swipe within one hour
- **THEN** the response is `429 too_many_requests` and the swipe is not recorded
