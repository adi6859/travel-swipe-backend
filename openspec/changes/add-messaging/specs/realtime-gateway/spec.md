# Spec Delta

## Purpose

Delivers chat and notification events instantly to open apps over a WebSocket, authenticated
safely without putting long-lived tokens in URLs.

## ADDED Requirements

### Requirement: Socket ticket

`POST /api/v1/realtime/ticket` (authenticated) SHALL return `{ticket, expires_at}`: a random
one-time ticket bound to the caller's session, valid for 60 seconds.

#### Scenario: Ticket reuse

- **WHEN** a ticket is used a second time
- **THEN** the upgrade is rejected with `401 unauthenticated`

### Requirement: Connect

`GET /api/v1/realtime?ticket=` SHALL upgrade to a WebSocket when the ticket is valid, unused,
unexpired, its session is active and the Origin is allowed (non-browser clients without Origin
allowed); otherwise it SHALL respond `401` (ticket or session) or `403` (origin) without
upgrading.

#### Scenario: Expired ticket

- **WHEN** a ticket older than 60 seconds is used
- **THEN** the response is `401 unauthenticated`

### Requirement: One socket per session

A session SHALL have at most one open socket; a new socket SHALL close the previous one with
close code 4001.

#### Scenario: Reconnect

- **WHEN** an app reconnects while the old socket is still open
- **THEN** the old socket is closed with code 4001

### Requirement: Session revocation closes sockets

Revoking a session or suspending its user SHALL close its socket within 5 seconds with close
code 4003.

#### Scenario: Logout

- **WHEN** the session is logged out from another device
- **THEN** its socket closes with code 4003

### Requirement: Server events

The server SHALL send JSON events `{type, data}` of types `message.created`,
`message.deleted`, `read.updated` (caller's own sessions only), `conversation.updated`,
`notification.created` and `typing`, only for conversations the recipient can access and
never from users in a block relationship.

#### Scenario: Live message

- **WHEN** a member sends a message while another member is connected
- **THEN** the connected member receives `message.created` with the same `seq` as the REST
  response

#### Scenario: Multiple instances

- **WHEN** sender and recipient are connected to different API instances
- **THEN** the recipient still receives the event

### Requirement: Client frames

The server SHALL accept only `ping` and `typing` (`{type:"typing", conversation_id}`) from
clients. Typing SHALL require an active conversation the sender can access and SHALL be relayed
at most once per 3 seconds per user and conversation. Other frames SHALL close the socket with
close code 4400.

#### Scenario: Unknown frame

- **WHEN** a client sends `{type:"message.created"}`
- **THEN** the socket is closed with code 4400

### Requirement: Keepalive

The server SHALL ping every 30 seconds and close sockets with no pong or client frame for 60
seconds. Clients SHALL use REST `after_seq` to fill gaps after reconnecting.

#### Scenario: Dead connection

- **WHEN** a client stops responding for 60 seconds
- **THEN** the server closes the socket and the user counts as offline for push
