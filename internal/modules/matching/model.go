package matching

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
)

const (
	maxCandidates     = 2000
	defaultListLimit  = 20
	maxListLimit      = 50
	minFilterAge      = 18
	maxFilterAge      = 100
	ReasonNoVisible   = "no_visible_plans"
	TierSameDeparture = 0
	TierOverlapping   = 1
	TierOther         = 2
)

// Traveller is a user's public profile plus the travel-profile subset used
// for compatibility. It never carries phone, exact birth date in responses,
// account status or sessions.
type Traveller struct {
	UserID      uuid.UUID  `db:"user_id"`
	DisplayName string     `db:"display_name"`
	Bio         string     `db:"bio"`
	AvatarURL   *string    `db:"avatar_url"`
	AvatarMeta  []byte     `db:"avatar_meta"`
	DateOfBirth *time.Time `db:"date_of_birth"`
	Gender      *string    `db:"gender"`
	HomeCity    *string    `db:"home_city"`
	StylesJSON  []byte     `db:"travel_styles"`
	LangsJSON   []byte     `db:"languages"`
	InterJSON   []byte     `db:"interests"`
	BudgetBand  *string    `db:"budget_band"`
	Pace        *string    `db:"pace"`
	Smoking     *string    `db:"smoking"`
	Drinking    *string    `db:"drinking"`
	Diet        *string    `db:"diet"`

	Styles    []string `db:"-"`
	Languages []string `db:"-"`
	Interests []string `db:"-"`
}

func (t *Traveller) decode() error {
	for _, f := range []struct {
		raw []byte
		dst *[]string
	}{{t.StylesJSON, &t.Styles}, {t.LangsJSON, &t.Languages}, {t.InterJSON, &t.Interests}} {
		*f.dst = []string{}
		if len(f.raw) == 0 {
			continue
		}
		if err := json.Unmarshal(f.raw, f.dst); err != nil {
			return fmt.Errorf("decode traveller arrays: %w", err)
		}
	}
	return nil
}

// Compat is the subset of the traveller used by Compatible.
func (t Traveller) Compat() CompatProfile {
	return t.compat()
}

func (t Traveller) compat() CompatProfile {
	return CompatProfile{
		Interests: t.Interests, Languages: t.Languages, Styles: t.Styles,
		BudgetBand: t.BudgetBand, Pace: t.Pace, Smoking: t.Smoking, Drinking: t.Drinking,
	}
}

// PlanInfo is another traveller's plan as shown to co-travellers.
type PlanInfo struct {
	TripID      uuid.UUID  `db:"trip_id"`
	Title       string     `db:"title"`
	Destination string     `db:"destination"`
	DepartureID *uuid.UUID `db:"departure_id"`
	Month       *time.Time `db:"month"`
	StartDate   time.Time  `db:"start_date"`
	EndDate     time.Time  `db:"end_date"`
	Stage       string     `db:"stage"`
	UpdatedAt   time.Time  `db:"updated_at"`
}

type candidateRow struct {
	Traveller
	PlanInfo
	Tier int `db:"tier"`
}

// Filters narrow matching lists. Zero ages mean "no bound".
type Filters struct {
	MinAge    int
	MaxAge    int
	WomenOnly bool
}

func (f Filters) key() string {
	return fmt.Sprintf("%d|%d|%t", f.MinAge, f.MaxAge, f.WomenOnly)
}

type CoTraveller struct {
	Traveller     Traveller
	Plan          PlanInfo
	Tier          int
	Compatibility Compatibility
}

type CoTravellerPage struct {
	Items      []CoTraveller
	Total      int
	NextCursor string
}

type coPos struct {
	Tier    int       `json:"t"`
	Score   float64   `json:"s"`
	Updated int64     `json:"u"`
	ID      uuid.UUID `json:"id"`
}

type Match struct {
	Traveller     Traveller
	SharedPlans   []PlanInfo
	Compatibility Compatibility
}

type MatchPage struct {
	Items      []Match
	Reason     string
	NextCursor string
}

type matchPos struct {
	N     int       `json:"n"`
	Score float64   `json:"s"`
	ID    uuid.UUID `json:"id"`
}

type matchRow struct {
	Traveller
	PlanInfo
}

// Viewer is the caller's relationship to a viewed profile.
type Viewer struct {
	IsSelf        bool
	SharedPlans   []PlanInfo
	Compatibility *Compatibility
	Relation
}

// Connection states shown on traveller profiles.
const (
	ConnectionNone         = "none"
	ConnectionWaveSent     = "wave_sent"
	ConnectionWaveReceived = "wave_received"
	ConnectionConnected    = "connected"
)

// Relation is the social state between a viewer and another traveller.
type Relation struct {
	ConnectionStatus  string
	MutualConnections int
}

type Profile struct {
	Traveller Traveller
	Viewer    Viewer
}

type callerPlan struct {
	DepartureID *uuid.UUID `db:"departure_id"`
	StartDate   time.Time  `db:"start_date"`
	EndDate     time.Time  `db:"end_date"`
}
