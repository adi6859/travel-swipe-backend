# travel-profile Specification

## Purpose

How a user likes to travel - styles, interests, languages, budget, group size, pace and habits -
used as input for trip ranking and traveller matching.

## Requirements

### Requirement: Publish the allowed values

`GET /api/v1/travel-profile/options` (authenticated) SHALL list every allowed value with a
label for travel styles, interests (grouped), languages, budget bands, group sizes, pace,
smoking, drinking and diet. Values SHALL be stable; labels may change.

#### Scenario: Client builds pickers

- **WHEN** the client requests the options
- **THEN** the response is `200` and every value accepted by the replace endpoint appears in it

### Requirement: Read the travel profile

`GET /api/v1/users/me/travel-profile` (authenticated) SHALL return the profile, with empty
lists, null fields and `updated_at: null` until the first save.

#### Scenario: Never saved

- **WHEN** a user who never saved a travel profile reads it
- **THEN** the response is `200` with empty lists, null fields, `complete: false` and `updated_at: null`

### Requirement: Replace the travel profile

`PUT /api/v1/users/me/travel-profile` (authenticated) SHALL fully replace the profile: omitted
or null lists become empty, omitted or null fields are cleared, values are trimmed,
lower-cased and de-duplicated, and unknown keys are rejected.

#### Scenario: Valid replacement

- **WHEN** a user saves 2 styles, 4 interests, 2 languages and a budget band
- **THEN** the response is `200` with the saved values and `complete: true`

#### Scenario: Too many or unknown values

- **WHEN** the request has more than 3 styles, more than 10 interests, more than 8 languages or an unknown value
- **THEN** the response is `400 invalid_argument` with every invalid field in `details`

### Requirement: Define profile completeness

A travel profile SHALL be `complete` when it has at least one travel style, three interests,
one language and a budget band.

#### Scenario: Missing budget band

- **WHEN** a profile has styles, interests and languages but no budget band
- **THEN** `complete` is false
