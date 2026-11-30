// Package crews implements travel crews: small groups of travellers formed
// around one trip and date, with eligibility rules and a lifecycle that
// follows the trip.
package crews

import (
	stdErrors "errors"
	"time"

	"github.com/google/uuid"

	"github.com/adi6859/travel-swipe-backend/internal/modules/matching"
)

const (
	minCapacity          = 2
	maxCapacity          = 20
	minAgeBound          = 18
	maxAgeBound          = 100
	minNameLen           = 3
	maxNameLen           = 60
	maxDescriptionLen    = 1000
	maxOwnedCrews        = 5
	maxActiveMemberships = 10
	defaultListLimit     = 20
	maxListLimit         = 50
	dateLayout           = "2006-01-02"
	monthLayout          = "2006-01"

	// Stored statuses; StatusFull is derived from an open crew at capacity.
	StatusOpen      = "open"
	StatusFull      = "full"
	StatusClosed    = "closed"
	StatusArchived  = "archived"
	StatusDisbanded = "disbanded"

	PolicyRequest    = "request"
	PolicyInviteOnly = "invite_only"

	RoleOwner  = "owner"
	RoleAdmin  = "admin"
	RoleMember = "member"

	WhenActive = "active"
	WhenPast   = "past"

	requestTTL           = 14 * 24 * time.Hour
	inviteTTL            = 14 * 24 * time.Hour
	maxRequestsPerUser   = 10
	maxRequestsPerCrew   = 50
	maxInvitesPerCrew    = 50
	maxRequestMessageLen = 280

	// DefaultSweepEvery is how often finished crews are archived.
	DefaultSweepEvery = 10 * time.Minute
	sweepBatch        = 500
	sweeperLockKey    = "sweeper:crews"
	archiveAfterDays  = 7

	// Join request and invite statuses.
	StatusPending   = "pending"
	StatusApproved  = "approved"
	StatusAccepted  = "accepted"
	StatusDeclined  = "declined"
	StatusCancelled = "cancelled"
	StatusExpired   = "expired"

	exitLeft    = "left"
	exitRemoved = "removed"

	// Reasons returned in error details. A block is never named: blocked
	// callers see the crew as missing.
	ReasonProfileIncomplete = "profile_incomplete"
	ReasonWomenOnly         = "women_only"
	ReasonAgeRange          = "age_range"
	ReasonRemoved           = "removed"
	ReasonCrewLimit         = "crew_limit"
	ReasonOwnedLimit        = "owned_crew_limit"
	ReasonNotEligible       = "not_eligible"
	reasonBlocked           = "blocked"
)

var (
	ErrCrewNotFound    = stdErrors.New("crews: crew not found")
	errBadTrip         = stdErrors.New("crews: trip not available")
	errBadDeparture    = stdErrors.New("crews: departure not available")
	errRequestNotFound = stdErrors.New("crews: join request not found")
	errInviteNotFound  = stdErrors.New("crews: invite not found")
)

// Request is a join request. Pending requests past ExpiresAt count as
// expired everywhere, before the sweeper persists it.
type Request struct {
	ID        uuid.UUID  `db:"id"`
	CrewID    uuid.UUID  `db:"crew_id"`
	UserID    uuid.UUID  `db:"user_id"`
	Message   *string    `db:"message"`
	Status    string     `db:"status"`
	CreatedAt time.Time  `db:"created_at"`
	ExpiresAt time.Time  `db:"expires_at"`
	DecidedAt *time.Time `db:"decided_at"`
}

func (r Request) live(now time.Time) bool {
	return r.Status == StatusPending && now.Before(r.ExpiresAt)
}

// Invite is an invitation to a crew; like requests, overdue pending invites
// count as expired.
type Invite struct {
	ID         uuid.UUID  `db:"id"`
	CrewID     uuid.UUID  `db:"crew_id"`
	InviteeID  uuid.UUID  `db:"invitee_id"`
	InviterID  uuid.UUID  `db:"inviter_id"`
	Status     string     `db:"status"`
	CreatedAt  time.Time  `db:"created_at"`
	ExpiresAt  time.Time  `db:"expires_at"`
	AnsweredAt *time.Time `db:"answered_at"`
}

func (i Invite) live(now time.Time) bool {
	return i.Status == StatusPending && now.Before(i.ExpiresAt)
}

// shownStatus reports overdue pending rows as expired.
func shownStatus(status string, expiresAt, now time.Time) string {
	if status == StatusPending && !now.Before(expiresAt) {
		return StatusExpired
	}
	return status
}

type requestRow struct {
	Request
	matching.Traveller
}

// ListedRequest is a pending request with the requester's card.
type ListedRequest struct {
	Request   Request
	Requester matching.Traveller
}

// ListedInvite is a pending invite with its crew (non-member view) and the
// inviter's card, nil when unavailable to the invitee.
type ListedInvite struct {
	Invite  Invite
	Crew    View
	Inviter *matching.Traveller
}

type InvitePage struct {
	Items      []ListedInvite
	NextCursor string
}

type invitePos struct {
	At int64     `json:"at"`
	ID uuid.UUID `json:"id"`
}

// Crew is a stored crew with read-time dates (a live departure's current
// dates win), its trip's title and the size of its roster. The roster is the
// active members, or for a disbanded crew the members at disbanding.
type Crew struct {
	ID              uuid.UUID  `db:"id"`
	TripID          uuid.UUID  `db:"trip_id"`
	TripTitle       string     `db:"trip_title"`
	TripDestination string     `db:"trip_destination"`
	DepartureID     *uuid.UUID `db:"departure_id"`
	Month           *time.Time `db:"month"`
	StartDate       time.Time  `db:"start_date"`
	EndDate         time.Time  `db:"end_date"`
	Name            string     `db:"name"`
	Description     string     `db:"description"`
	Capacity        int        `db:"capacity"`
	JoinPolicy      string     `db:"join_policy"`
	WomenOnly       bool       `db:"women_only"`
	MinAge          *int       `db:"min_age"`
	MaxAge          *int       `db:"max_age"`
	StoredStatus    string     `db:"status"`
	CreatedAt       time.Time  `db:"created_at"`
	UpdatedAt       time.Time  `db:"updated_at"`
	MemberCount     int        `db:"member_count"`
}

// Status is the status shown to clients, deriving full from open.
func (c Crew) Status() string {
	if c.StoredStatus == StatusOpen && c.MemberCount >= c.Capacity {
		return StatusFull
	}
	return c.StoredStatus
}

func (c Crew) SpotsLeft() int {
	return max(c.Capacity-c.MemberCount, 0)
}

// settled reports whether the crew is read-only.
func (c Crew) settled() bool {
	return c.StoredStatus == StatusArchived || c.StoredStatus == StatusDisbanded
}

func (c Crew) rules() rules {
	return rules{WomenOnly: c.WomenOnly, MinAge: c.MinAge, MaxAge: c.MaxAge}
}

// Input is a crew creation request. Exactly one of DepartureID or Month is
// expected; Month is YYYY-MM.
type Input struct {
	TripID      uuid.UUID
	DepartureID *uuid.UUID
	Month       *string
	Name        string
	Description string
	Capacity    int
	JoinPolicy  string
	WomenOnly   bool
	MinAge      *int
	MaxAge      *int
}

// Update is a partial crew edit. Immutable lists the immutable fields the
// client sent, which are rejected.
type Update struct {
	Name        *string
	Description *string
	Capacity    *int
	JoinPolicy  *string
	Status      *string
	Immutable   []string
}

// Member is one person on a crew's roster.
type Member struct {
	Traveller matching.Traveller
	Role      string
	JoinedAt  time.Time
}

// View is a crew as seen by one caller. Members is nil for non-members;
// Owner is nil when the owner is unavailable to the caller.
type View struct {
	Crew    Crew
	MyRole  string
	Owner   *matching.Traveller
	Members []Member
}

type Page struct {
	Items      []View
	NextCursor string
}

type memberRow struct {
	matching.Traveller
	Role     string    `db:"role"`
	JoinedAt time.Time `db:"joined_at"`
}

type ownerRow struct {
	CrewID uuid.UUID `db:"crew_id"`
	matching.Traveller
}

type roleRow struct {
	Crew
	MyRole string `db:"my_role"`
}

type discoverRow struct {
	Crew
	MyRole   string `db:"my_role"`
	Tier     int    `db:"tier"`
	FullRank int    `db:"full_rank"`
}

// discoverPos orders discovery: same departure as the caller's plan, then
// crews with spots, then newest.
type discoverPos struct {
	Tier int       `json:"t"`
	Full int       `json:"f"`
	At   int64     `json:"at"`
	ID   uuid.UUID `json:"id"`
}

type minePos struct {
	Date string    `json:"d"`
	ID   uuid.UUID `json:"id"`
}
