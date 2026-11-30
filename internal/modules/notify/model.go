// Package notify owns the transactional outbox, the in-app notification
// inbox and push delivery. Producers record events with Append inside their
// own transactions; the relay turns each event into one notification per
// recipient.
package notify

import (
	stdErrors "errors"
	"time"

	"github.com/google/uuid"
)

// Event types. Each maps to a category used by preferences.
const (
	TypeWaveReceived             = "wave_received"
	TypeConnectionCreated        = "connection_created"
	TypeCrewJoinRequested        = "crew_join_requested"
	TypeCrewRequestApproved      = "crew_request_approved"
	TypeCrewInviteReceived       = "crew_invite_received"
	TypeCrewMemberJoined         = "crew_member_joined"
	TypeCrewRoleChanged          = "crew_role_changed"
	TypeCrewOwnershipTransferred = "crew_ownership_transferred"
	TypeCrewRemoved              = "crew_removed"
	TypeCrewDisbanded            = "crew_disbanded"

	CategorySocial   = "social"
	CategoryCrews    = "crews"
	CategoryMessages = "messages"

	// Subject types name what a notification is about.
	SubjectWave = "wave"
	SubjectUser = "user"
	SubjectCrew = "crew"

	// DefaultRelayPollEvery bounds how long an event waits when a NOTIFY
	// wake-up is lost.
	DefaultRelayPollEvery = 5 * time.Second

	relayBatch        = 100
	relayMaxBackoff   = 15 * time.Second
	maxEventAttempts  = 12
	maxEventRetryWait = 15 * time.Minute
	outboxChannel     = "outbox_events"

	defaultListLimit = 20
	maxListLimit     = 50
	maxReadIDs       = 100
)

var categories = map[string]string{
	TypeWaveReceived:             CategorySocial,
	TypeConnectionCreated:        CategorySocial,
	TypeCrewJoinRequested:        CategoryCrews,
	TypeCrewRequestApproved:      CategoryCrews,
	TypeCrewInviteReceived:       CategoryCrews,
	TypeCrewMemberJoined:         CategoryCrews,
	TypeCrewRoleChanged:          CategoryCrews,
	TypeCrewOwnershipTransferred: CategoryCrews,
	TypeCrewRemoved:              CategoryCrews,
	TypeCrewDisbanded:            CategoryCrews,
}

var (
	errNoTx        = stdErrors.New("notify: Append must run inside a transaction")
	errUnknownType = stdErrors.New("notify: unknown event type")
)

// Subject is what a notification is about.
type Subject struct {
	Type string    `json:"type"`
	ID   uuid.UUID `json:"id"`
}

// Event is one notification-producing action. Producers resolve Recipients
// inside their transaction; the actor never notifies themselves. Data holds
// public display values only (crew name, role), never notes or messages.
type Event struct {
	Type       string
	ActorID    uuid.UUID
	Recipients []uuid.UUID
	Subject    Subject
	Data       map[string]string
	At         time.Time
}

// payload is the stored outbox payload.
type payload struct {
	Recipients []uuid.UUID       `json:"recipients"`
	Subject    Subject           `json:"subject"`
	Data       map[string]string `json:"data,omitempty"`
}

type outboxRow struct {
	ID        int64      `db:"id"`
	EventID   uuid.UUID  `db:"event_id"`
	Type      string     `db:"type"`
	ActorID   *uuid.UUID `db:"actor_id"`
	Payload   []byte     `db:"payload"`
	CreatedAt time.Time  `db:"created_at"`
	Attempts  int        `db:"attempts"`
}

// Notification is one inbox entry.
type Notification struct {
	ID          uuid.UUID  `db:"id"`
	RecipientID uuid.UUID  `db:"recipient_id"`
	ActorID     *uuid.UUID `db:"actor_id"`
	Type        string     `db:"type"`
	Category    string     `db:"category"`
	SubjectType string     `db:"subject_type"`
	SubjectID   uuid.UUID  `db:"subject_id"`
	Data        []byte     `db:"data"`
	CreatedAt   time.Time  `db:"created_at"`
	ReadAt      *time.Time `db:"read_at"`
}

type listPos struct {
	At int64     `json:"at"`
	ID uuid.UUID `json:"id"`
}
