// Package social implements waves and the connections they create.
package social

import (
	stdErrors "errors"
	"time"

	"github.com/google/uuid"

	"github.com/adi6859/travel-swipe-backend/internal/modules/matching"
)

const (
	waveTTL           = 14 * 24 * time.Hour
	rewaveCooldown    = 30 * 24 * time.Hour
	sentListWindow    = 30 * 24 * time.Hour
	quotaWindow       = 24 * time.Hour
	wavesPerDay       = 20
	wavesPerRecipient = 3
	recipientWindow   = 30 * 24 * time.Hour
	maxPendingSent    = 50
	maxConnections    = 5000
	maxNoteLen        = 140
	maxQueryLen       = 100
	defaultListLimit  = 20
	maxListLimit      = 50
	sweepBatch        = 500
	StatusPending     = "pending"
	StatusMatched     = "matched"
	StatusDeclined    = "declined"
	StatusCancelled   = "cancelled"
	StatusExpired     = "expired"
	ListReceived      = "received"
	ListSent          = "sent"
	DefaultSweepEvery = 10 * time.Minute
	sweeperLockKey    = "sweeper:waves"
)

var (
	ErrWaveNotFound   = stdErrors.New("social: wave not found")
	errUserNotFound   = stdErrors.New("social: user not available")
	errBadTrip        = stdErrors.New("social: trip not available")
	errConnected      = stdErrors.New("social: already connected")
	errNotPending     = stdErrors.New("social: wave not pending")
	errConnectionsCap = stdErrors.New("social: connection limit reached")
	errLimited        = stdErrors.New("social: wave limit reached")
)

// Wave is a stored wave. Status is the stored status; senders see it through
// SenderStatus.
type Wave struct {
	ID          uuid.UUID  `db:"id"`
	SenderID    uuid.UUID  `db:"sender_id"`
	RecipientID uuid.UUID  `db:"recipient_id"`
	TripID      *uuid.UUID `db:"trip_id"`
	Note        *string    `db:"note"`
	Status      string     `db:"status"`
	CreatedAt   time.Time  `db:"created_at"`
	ExpiresAt   time.Time  `db:"expires_at"`
	RespondedAt *time.Time `db:"responded_at"`
}

// live reports whether the sender still sees the wave as pending: a pending
// or declined wave before its expiry.
func (w Wave) live(now time.Time) bool {
	return (w.Status == StatusPending || w.Status == StatusDeclined) && now.Before(w.ExpiresAt)
}

// SenderStatus is the status shown to the sender. A decline is never
// revealed: it reads as pending until expiry, then expired.
func (w Wave) SenderStatus(now time.Time) string {
	switch w.Status {
	case StatusPending, StatusDeclined:
		if now.Before(w.ExpiresAt) {
			return StatusPending
		}
		return StatusExpired
	}
	return w.Status
}

// Connection is the caller's side of a connection.
type Connection struct {
	UserID      uuid.UUID  `db:"other_id"`
	TripID      *uuid.UUID `db:"trip_id"`
	ConnectedAt time.Time  `db:"connected_at"`
}

// SendResult is the outcome of sending a wave.
type SendResult struct {
	Status        string // pending or matched
	Created       bool
	Wave          Wave
	Connection    *Connection
	Compatibility *matching.Compatibility
}

// waveRow is a listed wave with the other party's public profile.
type waveRow struct {
	Wave
	matching.Traveller
}

// ListedWave is a wave in a received or sent list. Status is the status as
// seen by the caller.
type ListedWave struct {
	Wave   Wave
	Status string
	Other  matching.Traveller
}

type WavePage struct {
	Items      []ListedWave
	NextCursor string
}

type connectionRow struct {
	Connection
	matching.Traveller
}

type ListedConnection struct {
	Connection
	Other matching.Traveller
}

type ConnectionPage struct {
	Items      []ListedConnection
	NextCursor string
}

type wavePos struct {
	At int64     `json:"at"`
	ID uuid.UUID `json:"id"`
}

type connectionPos struct {
	At int64     `json:"at"`
	ID uuid.UUID `json:"id"`
}

// ordered returns the pair as (low, high) for connection storage.
func ordered(a, b uuid.UUID) (uuid.UUID, uuid.UUID) {
	if a.String() < b.String() {
		return a, b
	}
	return b, a
}
