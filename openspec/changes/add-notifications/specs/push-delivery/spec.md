# Spec Delta

## Purpose

Delivers notifications to users' phones through push providers, only to devices of active
sessions and only when the user's preferences allow it.

## ADDED Requirements

### Requirement: Register a device

`PUT /api/v1/users/me/devices` (authenticated) with `{token (1-4096), platform: android|ios,
provider: fcm|expo}` SHALL bind the token to the caller's current session and return `204`. A
token already registered to any other session or user SHALL be moved to the caller.

#### Scenario: Shared phone

- **WHEN** user B registers a token previously registered by user A
- **THEN** pushes for A no longer reach that token and pushes for B do

### Requirement: Unregister a device

`DELETE /api/v1/users/me/devices/{token}` (authenticated) SHALL remove the token if it belongs to the
caller and return `204` in every case.

#### Scenario: Unknown token

- **WHEN** the caller deletes a token that is not theirs
- **THEN** the response is `204` and nothing changes

### Requirement: Devices follow their session

When a session is revoked (logout, logout-all, refresh reuse, suspension), its devices SHALL
stop receiving pushes immediately.

#### Scenario: Logout

- **WHEN** a user logs out on a phone
- **THEN** that phone receives no further pushes for the user

### Requirement: Notification preferences

`GET /api/v1/users/me/notification-preferences` SHALL return and `PATCH` SHALL merge
`push_enabled` (default true), `categories` (`social`, `crews`, `messages`; default true),
`quiet_hours` (`{start, end}` as `HH:MM` IST, or null to clear) and `message_previews` (default
true). Unknown keys SHALL be rejected with `400 invalid_argument`.

#### Scenario: Clear quiet hours

- **WHEN** the caller patches `quiet_hours: null`
- **THEN** quiet hours are removed

#### Scenario: Invalid time

- **WHEN** `quiet_hours.start` is `25:00`
- **THEN** the response is `400 invalid_argument` with `details.quiet_hours`

### Requirement: Push delivery rules

A push SHALL be sent for a notification only if push is enabled, its category is enabled, the
recipient is outside quiet hours (windows may wrap midnight), and the recipient has a device
of an active session. Each notification SHALL be pushed to each device at most once.

#### Scenario: Quiet hours

- **WHEN** a wave arrives at 23:30 IST for a user with quiet hours 22:00-07:00
- **THEN** the inbox notification is created and no push is sent

#### Scenario: Category off

- **WHEN** the user disabled `crews`
- **THEN** crew notifications create inbox entries but no push

### Requirement: Provider failures

A token the provider reports as invalid or unregistered SHALL be removed. Transient provider
errors SHALL be retried with backoff for up to 10 minutes and SHALL never fail or delay the
action that produced the notification.

#### Scenario: Uninstalled app

- **WHEN** the provider reports the token unregistered
- **THEN** the device is removed and no further pushes are attempted to it

### Requirement: Push content is minimal

Push payloads SHALL contain the notification type, subject IDs and a short title built from
public data (actor display name, crew name). They SHALL NOT contain phone numbers, notes, join
request messages, report details or tokens.

#### Scenario: Wave with a note

- **WHEN** a wave with a note triggers a push
- **THEN** the push shows the sender's display name and not the note
