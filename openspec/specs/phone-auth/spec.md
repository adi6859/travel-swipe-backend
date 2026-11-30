# phone-auth Specification

## Purpose

Passwordless sign-in with a phone OTP, short-lived access tokens, rotating refresh tokens and
per-device sessions that can be revoked individually or all at once.

## Requirements

### Requirement: Request a login OTP

`POST /api/v1/auth/otp/request` (public) SHALL create an OTP challenge for an E.164 phone, send
the code by SMS and return `202` with `challenge_id`, `expires_at` and `resend_after`, for new
and existing users alike. The code SHALL be stored only as a keyed hash.

#### Scenario: First request for a phone

- **WHEN** a valid phone requests an OTP
- **THEN** the response is `202` and an SMS with a 6-digit code (default) valid for 5 minutes (default) is sent

#### Scenario: Resend inside the cooldown

- **WHEN** the same phone requests again before `resend_after` (default 30 seconds)
- **THEN** the response is `429 too_many_requests`

#### Scenario: Daily cap reached

- **WHEN** the phone already received the daily maximum (default 10) of OTPs in the last 24 hours
- **THEN** the response is `429 too_many_requests`

#### Scenario: Suspended account

- **WHEN** the phone belongs to a suspended account
- **THEN** the response is `403 ACCOUNT_SUSPENDED` and no SMS is sent

### Requirement: Verify an OTP and sign in

`POST /api/v1/auth/otp/verify` (public) SHALL verify the latest challenge for the phone,
create the account on first login, create a session and return a token pair, the user and
`is_new_user`. A challenge SHALL be usable once.

#### Scenario: Correct code for a new phone

- **WHEN** the correct, unexpired code is submitted for a phone with no account
- **THEN** the response is `200` with `is_new_user: true`, an access token, a refresh token and a session id

#### Scenario: Wrong code

- **WHEN** a wrong code is submitted
- **THEN** the response is `401 OTP_INVALID` and the challenge's attempt count increases

#### Scenario: Attempts exhausted

- **WHEN** the challenge has reached its maximum attempts (default 5)
- **THEN** the response is `429 OTP_ATTEMPTS_EXCEEDED` and a new OTP must be requested

#### Scenario: Expired or consumed code

- **WHEN** the code is past `expires_at`, or the latest challenge was already used
- **THEN** the response is `401 OTP_EXPIRED` for the expired code, `401 OTP_INVALID` for the used one, and no session is created

### Requirement: Rotate refresh tokens

`POST /api/v1/auth/refresh` (public) SHALL accept a refresh token once, mark it used and return
a new token pair for the same session. Refresh tokens SHALL be stored only as keyed hashes and
expire after the refresh TTL (default 30 days).

#### Scenario: Valid refresh

- **WHEN** an unused, unexpired refresh token of an active session is presented
- **THEN** the response is `200` with a new access token and a new refresh token

#### Scenario: Refresh token reuse

- **WHEN** an already-used refresh token is presented
- **THEN** the response is `401 SESSION_REVOKED` and the whole session is revoked

#### Scenario: Unknown or expired token

- **WHEN** the token is unknown or expired
- **THEN** the response is `401 REFRESH_TOKEN_INVALID`

### Requirement: Protect authenticated APIs

Every non-public `/api/v1` route SHALL require a bearer access token (default TTL 15 minutes)
whose session is not revoked and whose user is active.

#### Scenario: Missing or malformed token

- **WHEN** a protected route is called without a valid bearer token
- **THEN** the response is `401 ACCESS_TOKEN_INVALID`

#### Scenario: Expired token

- **WHEN** the access token is past its expiry
- **THEN** the response is `401 ACCESS_TOKEN_EXPIRED`

#### Scenario: Revoked session

- **WHEN** the token's session was revoked
- **THEN** the response is `401 SESSION_REVOKED`

### Requirement: Sign out

`POST /api/v1/auth/logout` SHALL revoke the caller's session and return `204`;
`POST /api/v1/auth/logout-all` SHALL revoke every session of the caller and return the count.

#### Scenario: Logout then refresh

- **WHEN** a user logs out and later presents that session's refresh token
- **THEN** the refresh fails with `401` and the old access token is rejected with `401 SESSION_REVOKED`

#### Scenario: Logout everywhere

- **WHEN** a user calls logout-all with three active sessions
- **THEN** the response is `200` with `revoked_sessions: 3`

### Requirement: Rate limit authentication by IP

Public auth routes SHALL be rate limited per client IP (default 20 requests per minute) and
answer `429 too_many_requests` with `Retry-After` when exceeded.

#### Scenario: Burst from one IP

- **WHEN** one IP sends more auth requests in a minute than the limit
- **THEN** further requests get `429` with a `Retry-After` header until the window passes
