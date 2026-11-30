// Package plans owns trip plans: which departure or month a traveller
// intends to take, how committed they are, and whether co-travellers may see
// it.
package plans

import (
	stdErrors "errors"
	"time"

	"github.com/google/uuid"
)

var (
	ErrTripNotFound      = stdErrors.New("plans: trip not found")
	ErrTripExpired       = stdErrors.New("plans: trip expired")
	ErrBadDeparture      = stdErrors.New("plans: departure is not an upcoming departure of the trip")
	ErrProfileIncomplete = stdErrors.New("plans: profile incomplete")
	ErrPlanCapFull       = stdErrors.New("plans: active plan limit reached")
)

const (
	StageInterested = "interested"
	StageBooked     = "booked"

	WhenUpcoming = "upcoming"
	WhenPast     = "past"

	maxActivePlans    = 20
	defaultPlansLimit = 20
	maxPlansLimit     = 50
	dateLayout        = "2006-01-02"
	monthLayout       = "2006-01"
)

// Input is a validated plan upsert. Exactly one of DepartureID or Month is
// set; Month is the first day of the month.
type Input struct {
	DepartureID *uuid.UUID
	Month       *time.Time
	Stage       string
	Visible     bool
}

// Plan carries effective dates: a live departure's current dates, otherwise
// the dates recorded on the plan.
type Plan struct {
	TripID      uuid.UUID  `db:"trip_id"`
	DepartureID *uuid.UUID `db:"departure_id"`
	Month       *time.Time `db:"month"`
	StartDate   time.Time  `db:"start_date"`
	EndDate     time.Time  `db:"end_date"`
	Stage       string     `db:"stage"`
	Visible     bool       `db:"visible"`
	CreatedAt   time.Time  `db:"created_at"`
	UpdatedAt   time.Time  `db:"updated_at"`
}

type Page struct {
	Items      []Plan
	NextCursor string
}

type listPos struct {
	Date string    `json:"d"`
	ID   uuid.UUID `json:"id"`
}
