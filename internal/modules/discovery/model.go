// Package discovery owns the personal trip feed, swipe actions, saved trips
// and Travel DNA. Trip visibility and card shape stay in the catalog module.
package discovery

import (
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/adi6859/travel-swipe-backend/internal/modules/catalog"
)

var (
	ErrTripNotFound  = errors.New("discovery: trip not found")
	ErrTripExpired   = errors.New("discovery: trip is no longer bookable")
	ErrSavedCapFull  = errors.New("discovery: saved trips cap reached")
	ErrUnknownAction = errors.New("discovery: unknown swipe action")
)

type Action string

const (
	ActionSkip       Action = "skip"
	ActionMaybe      Action = "maybe"
	ActionInterested Action = "interested"
)

func (a Action) valid() bool {
	return a == ActionSkip || a == ActionMaybe || a == ActionInterested
}

// saves reports whether the action keeps the trip in saved trips.
func (a Action) saves() bool {
	return a == ActionMaybe || a == ActionInterested
}

type Mode string

const (
	ModePersonalized Mode = "personalized"
	ModePopular      Mode = "popular"
)

const (
	maxSavedTrips      = 500
	skipCooldown       = 30 * 24 * time.Hour
	popularityWindow   = 30 * 24 * time.Hour
	maxFeedCandidates  = 3000
	feedCursorMaxAge   = 24 * time.Hour
	dnaWindow          = 180 * 24 * time.Hour
	dnaMaxSwipes       = 200
	dnaMinSwipes       = 5
	defaultFeedLimit   = 10
	maxFeedLimit       = 30
	defaultSavedLimit  = 20
	maxSavedLimit      = 50
	SwipesPerHour      = 300
	swipeLimiterPeriod = time.Hour
)

type SwipeResult struct {
	Action     Action
	Saved      bool
	Interested bool
}

// Match explains why a feed card was picked. MatchPercent is nil in popular
// mode.
type Match struct {
	MatchPercent    *int
	SharedInterests []string
	Reasons         []string
}

type FeedItem struct {
	Card  catalog.TripCard
	Match Match
}

type FeedPage struct {
	Mode       Mode
	Items      []FeedItem
	NextCursor string
}

type SavedItem struct {
	Card       catalog.TripCard
	SavedAt    time.Time
	Interested bool
}

type SavedPage struct {
	Items      []SavedItem
	NextCursor string
}

type savedRow struct {
	TripID     uuid.UUID `db:"trip_id"`
	SavedAt    time.Time `db:"saved_at"`
	Interested bool      `db:"interested"`
}

// positiveSwipe is a maybe/interested trip used for Travel DNA behaviour.
type positiveSwipe struct {
	InterestsJSON  []byte   `db:"interests"`
	MinPricePerDay *int64   `db:"min_price_per_day"`
	Interests      []string `db:"-"`
}

type DNAScore struct {
	Key   string
	Score int
}

type DNA struct {
	Dimensions    []DNAScore
	BasedOnSwipes int
}
