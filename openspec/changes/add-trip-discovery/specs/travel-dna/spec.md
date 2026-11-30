# Spec Delta

## Purpose

A simple, explainable "My Travel DNA" summary: how strongly a traveller leans to adventure,
nature, culture, food, social, photography and budget travel, computed from their declared
travel profile and the trips they swipe on.

## ADDED Requirements

### Requirement: Get my Travel DNA

`GET /api/v1/users/me/travel-dna` (authenticated) SHALL return `200` with `dimensions`: one entry per
dimension (`adventure`, `nature`, `culture`, `food`, `social`, `photography`, `budget`) with
`key` and `score` (integer 0-100), ordered by score descending then key, plus `based_on_swipes`
(number of swipes used).

#### Scenario: Profile only

- **WHEN** a user with interests `trekking` and `mountains` and no swipes requests their DNA
- **THEN** `adventure` and `nature` score above `food`, and `based_on_swipes` is 0

#### Scenario: Empty profile

- **WHEN** a user with no travel profile and no swipes requests their DNA
- **THEN** every dimension has `score: 0`

### Requirement: Compute DNA from profile and behaviour

Each score SHALL blend declared signals (interests, travel styles, group size, budget band)
with the share of the user's `maybe`/`interested` trips from the last 180 days that match the
dimension. Behaviour SHALL count only once the user has at least 5 such swipes.

#### Scenario: Behaviour shifts DNA

- **WHEN** a user who declared only `beaches` marks 10 trekking trips `interested`
- **THEN** their `adventure` score is higher than before those swipes

#### Scenario: Too few swipes

- **WHEN** a user has 4 `interested` swipes
- **THEN** `based_on_swipes` is 0 and scores equal the profile-only scores

### Requirement: DNA is deterministic and fair

The same inputs SHALL produce the same scores. DNA SHALL NOT use gender, age, date of birth,
home city or phone number, and skipped trips SHALL NOT lower any score.

#### Scenario: Skips do not count

- **WHEN** a user skips 20 beach trips
- **THEN** their `nature` score is unchanged
