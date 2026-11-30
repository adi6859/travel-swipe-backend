# Proposal: Notifications (Phase 8a)

## Why

Waves, connections and crew decisions happen while users are away. Without an inbox and push,
people miss waves and join requests and crews never form. Notifications must be reliable (never
lost when the action committed), private, respectful of blocks and quiet hours, and safe to
run on several API instances.

## What Changes

- A transactional outbox: social and crew actions record events in the same transaction.
- An in-app notification inbox with read state and unread count, generated from those events.
- Push delivery through a provider interface (FCM and Expo; console sender in development),
  with device registration bound to the signed-in session.
- Notification preferences: push on/off, per-category toggles, quiet hours in IST, message
  previews.
- Out of scope: email/SMS notifications, marketing campaigns, digest emails, notifications for
  chat messages in the inbox (chat has its own unread counts; message push is specified by the
  messaging change), price alerts.

Adapted from Krozd: the outbox table with NOTIFY wake-up and `FOR UPDATE SKIP LOCKED` relay,
"outbox append failure fails the surrounding unit of work", one handler per event type with
per-recipient fan-out, the device table with atomic token reassignment and provider-driven
token deactivation, the push rule chain (self-send, dedup, push enabled, quiet hours, category,
has devices) and session-bound device teardown. New relative to Krozd: a persisted inbox.

## Capabilities

### New Capabilities

- `notification-inbox`: which events notify whom, listing, unread count, marking read,
  retention, privacy and block rules.
- `push-delivery`: device registration, preferences, delivery rules and provider behaviour.

### Modified Capabilities

None.

## Impact

- New migration: `outbox_events`, `notifications`, `push_devices`, `notification_preferences`.
- New `notify` module (outbox relay worker, inbox, push providers); `social`, `crews` and
  `safety` append outbox events inside their existing transactions.
- New config: `PUSH_PROVIDER` (`console|fcm|expo`), `FCM_PROJECT_ID`,
  `FCM_CREDENTIALS_JSON` (secret), `EXPO_ACCESS_TOKEN` (secret).
- New endpoints documented in `api/openapi.yaml`.
