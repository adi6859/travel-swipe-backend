# Spec Delta

## Purpose

Lets users flag unsafe or abusive travellers, pauses risky users' visibility automatically,
and gives admins a queue to review reports and suspend accounts.

## ADDED Requirements

### Requirement: Report a user

`POST /api/v1/reports` (authenticated) with `{target_type: "user", target_id, reason, details?}`
SHALL create an open report and return `201` with `id` and `status`. `reason` SHALL be one of
`spam`, `harassment`, `inappropriate_content`, `fake_profile`, `scam`, `safety_concern`,
`underage`, `other`; `details` at most 1000 characters.

#### Scenario: Report a traveller

- **WHEN** the caller reports another user for `harassment`
- **THEN** the response is `201` with `status: open`

#### Scenario: Report self or unknown user

- **WHEN** the target is the caller or does not exist
- **THEN** the response is `400 invalid_argument` for self and `404 not_found` for an unknown user

### Requirement: Deduplicate and limit reports

A second report by the same reporter against the same target while one is open SHALL return
`200` with the existing report. A user SHALL file at most 20 reports per 24 hours; more SHALL
return `429 too_many_requests`.

#### Scenario: Duplicate report

- **WHEN** the caller reports the same user again while the first report is open
- **THEN** the response is `200` with the first report's `id`

### Requirement: Keep reports confidential

The reported user SHALL never learn that they were reported or by whom. Reporting SHALL NOT
block automatically; clients may call the block endpoint separately.

#### Scenario: Reported user views reporter

- **WHEN** a reported user views the reporter's profile and no block exists
- **THEN** the profile is returned normally

### Requirement: Pause visibility of heavily reported users

When a user has open reports from at least 3 distinct reporters within 7 days, the system SHALL
pause their matching visibility until an admin resolves those reports.

#### Scenario: Third reporter

- **WHEN** a third distinct user reports the same traveller within 7 days
- **THEN** that traveller disappears from co-traveller and Travel Match results

### Requirement: Admin report queue

`GET /admin/v1/reports` (admin token) SHALL list reports filtered by `status` (`open` default,
`actioned`, `dismissed`), oldest first for `open` and newest first otherwise, at most 200 per
page, with reporter, target, reason, details and the target's open-report count.

#### Scenario: Review queue

- **WHEN** an admin lists open reports
- **THEN** the oldest open report is first

### Requirement: Resolve reports

`POST /admin/v1/reports/{id}/resolve` (admin token) with `{action: dismiss|suspend_user, note}`
SHALL set the report `dismissed` or `actioned` (and suspend for `suspend_user`), return `200`,
and lift a visibility pause once no qualifying open reports remain.

#### Scenario: Dismiss

- **WHEN** an admin dismisses the last qualifying open report of a paused user
- **THEN** the report is `dismissed` and the user is visible in matching again

#### Scenario: Already resolved

- **WHEN** an admin resolves a report that is not open
- **THEN** the response is `409 conflict`

### Requirement: Suspend and unsuspend users

`POST /admin/v1/users/{id}/suspend` with `{reason}` SHALL set the user `suspended`, revoke all
their sessions, and hide them everywhere; `POST /admin/v1/users/{id}/unsuspend` SHALL reactivate
them. Both SHALL be idempotent and return `200`.

#### Scenario: Suspended user's next request

- **WHEN** a suspended user calls any authenticated endpoint with an old access token
- **THEN** the response is `401 SESSION_REVOKED` and new sign-ins get `403 ACCOUNT_SUSPENDED`
