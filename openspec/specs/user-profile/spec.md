# user-profile Specification

## Purpose

The signed-in user's account summary and basic public profile (name, bio, avatar metadata,
date of birth, gender, home city), kept separate from authentication credentials.

## Requirements

### Requirement: Get the current user

`GET /api/v1/users/me` (authenticated) SHALL return the account (`id`, `phone`, `status`,
`created_at`, `last_login_at`), the profile and `profile_complete`, which is true once
`display_name` and `date_of_birth` are set.

#### Scenario: New user

- **WHEN** a user who has never edited their profile calls the endpoint
- **THEN** the response is `200` with empty `display_name` and `bio`, null optional fields and `profile_complete: false`

### Requirement: Partially update the profile

`PATCH /api/v1/users/me` (authenticated) SHALL apply merge-patch semantics: an omitted key is
unchanged, `null` clears, a value sets. Unknown keys (including `phone`, `status`, `id`) SHALL be
rejected and all invalid fields reported together in `error.details`.

#### Scenario: Set name and date of birth

- **WHEN** a user patches `display_name` and a valid `date_of_birth`
- **THEN** the response is `200` and `profile_complete` becomes true

#### Scenario: Under-age date of birth

- **WHEN** the date of birth makes the user younger than 18 or older than 120
- **THEN** the response is `400 invalid_argument` with `details.date_of_birth`

#### Scenario: Attempt to change the phone

- **WHEN** the patch contains `phone`
- **THEN** the response is `400 invalid_argument` and nothing is saved

### Requirement: Profile field limits

The profile SHALL enforce: `display_name` 1-60 characters, `bio` 1-500, `home_city` 1-100,
`gender` one of `male`, `female`, `non_binary`, `prefer_not_to_say`, `country_code` ISO 3166-1
alpha-2 stored upper-cased, and avatar metadata with an `https` URL, size at most 10 MiB and an
allowed image MIME type.

#### Scenario: Avatar over the size limit

- **WHEN** the avatar `size_bytes` exceeds 10485760
- **THEN** the response is `400 invalid_argument` with `details.avatar`
