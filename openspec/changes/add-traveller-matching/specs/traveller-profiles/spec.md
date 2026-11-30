# Spec Delta

## Purpose

Defines the public view of a traveller that other signed-in users may see, and guarantees that
contact details and exact birth dates are never exposed.

## ADDED Requirements

### Requirement: View a traveller profile

`GET /api/v1/users/{id}` (authenticated) SHALL return `200` with `id`, `display_name`,
`avatar`, `bio`, `age` (whole years in IST), `gender` (null when unset or
`prefer_not_to_say`), `home_city`, the travel profile's styles, interests, languages,
budget band, pace, smoking, drinking and diet, and `travel_dna` (the same dimension scores the
traveller sees for themselves).

#### Scenario: View another traveller

- **WHEN** a user views an active traveller with a complete profile
- **THEN** the response is `200` with `age` and without `phone` or `date_of_birth`

### Requirement: Never expose private account data

Public traveller data in any response SHALL NOT include phone number, date of birth, account
status, session data, saved trips or hidden plans.

#### Scenario: Card inside a matching list

- **WHEN** a traveller card appears in co-travellers or Travel Match
- **THEN** it carries only public profile fields

### Requirement: Hide unavailable travellers

The profile endpoint SHALL return `404 not_found` when the target does not exist, is deleted
or suspended, or when either user has blocked the other.

#### Scenario: Viewer is blocked

- **WHEN** the target has blocked the viewer
- **THEN** the response is `404 not_found`, indistinguishable from a missing user

### Requirement: Report viewer context

The profile response SHALL include `viewer` with `is_self`, `blocked_by_me` (always false when
visible), `shared_plans` (trips on which both users have active visible plans) and
`compatibility` with the viewer (null when `is_self`).

#### Scenario: Shared trip

- **WHEN** both users are visible on the same trip
- **THEN** `viewer.shared_plans` lists that trip
