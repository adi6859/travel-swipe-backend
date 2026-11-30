// Package nearby lets travellers share an approximate (H3 cell) location and
// find discoverable travellers around them without revealing exact positions.
package nearby

import (
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/adi6859/travel-swipe-backend/internal/modules/matching"
	"github.com/adi6859/travel-swipe-backend/pkg/patch"
)

const (
	// locationFreshFor is how long a reported location counts for discovery.
	locationFreshFor = 24 * time.Hour
	// locationRetention is how long a location is kept before the sweeper deletes it.
	locationRetention = 7 * 24 * time.Hour
	// sameCellSkip accepts an update without writing when the cell is unchanged
	// and the stored location is younger than this.
	sameCellSkip = 10 * time.Minute

	locationUpdatesPerPeriod = 1
	locationUpdatePeriod     = time.Minute

	sweepBatch = 500
	// DefaultSweepEvery is how often stale locations are deleted.
	DefaultSweepEvery = time.Hour
	sweeperLockKey    = "sweeper:locations"
)

const (
	VisibilityNearbyOnly = "nearby_only"
	VisibilityWithin5km  = "within_5km"
	VisibilityWithin10km = "within_10km"
	VisibilityHidden     = "hidden"
)

// reachKm is how far away a searcher may be to find a user with each visibility.
var reachKm = map[string]int{
	VisibilityNearbyOnly: 2,
	VisibilityWithin5km:  5,
	VisibilityWithin10km: 10,
	VisibilityHidden:     20,
}

var errProfileIncomplete = errors.New("nearby: profile incomplete")

type Settings struct {
	Discoverable       bool   `db:"discoverable"`
	DistanceVisibility string `db:"distance_visibility"`
	ShowInterests      bool   `db:"show_interests"`
	ShowCommonTrips    bool   `db:"show_common_trips"`
}

// DefaultSettings applies to users who never changed their nearby settings.
func DefaultSettings() Settings {
	return Settings{DistanceVisibility: VisibilityNearbyOnly, ShowInterests: true, ShowCommonTrips: true}
}

// SettingsUpdate is a partial update; absent fields stay unchanged and null is rejected.
type SettingsUpdate struct {
	Discoverable       patch.Field[bool]
	DistanceVisibility patch.Field[string]
	ShowInterests      patch.Field[bool]
	ShowCommonTrips    patch.Field[bool]
}

const (
	defaultRadiusKm  = 5
	maxCandidates    = 2000
	defaultListLimit = 20
	maxListLimit     = 50
	maxPins          = 100

	searchesPerPeriod = 60
	searchPeriod      = time.Hour

	FilterAll       = "all"
	FilterSameTrips = "same_trips"

	ReasonLocationRequired  = "location_required"
	ReasonLocationChanged   = "location_changed"
	ReasonProfileIncomplete = "profile_incomplete"
)

var radiusChips = map[int]bool{2: true, 5: true, 10: true, 20: true}

// Query is a nearby list request. Zero values mean the defaults.
type Query struct {
	RadiusKm int
	Filter   string
	Interest string
	TripID   *uuid.UUID
	Limit    int
	Cursor   string
}

type candidateFilter struct {
	Interest  string
	TripID    *uuid.UUID
	SameTrips bool
}

type candidate struct {
	UserID          uuid.UUID `db:"user_id"`
	Cell            int64     `db:"h3_cell"`
	Visibility      string    `db:"distance_visibility"`
	ShowInterests   bool      `db:"show_interests"`
	ShowCommonTrips bool      `db:"show_common_trips"`
}

// CommonTrip is a trip both the caller and UserID visibly plan.
type CommonTrip struct {
	UserID      uuid.UUID `db:"user_id"`
	TripID      uuid.UUID `db:"trip_id"`
	Title       string    `db:"title"`
	Destination string    `db:"destination"`
}

// Item is one nearby traveller. Traveller.Interests is empty when they hide
// their interests; DistanceKm is nil when they hide their distance.
type Item struct {
	Traveller     matching.Traveller
	DistanceKm    *int
	Compatibility matching.Compatibility
	CommonTrips   []CommonTrip

	cell            int64
	visibility      string
	showCommonTrips bool
}

type Page struct {
	Items      []Item
	Total      int
	NextCursor string
}

type Pin struct {
	UserID     uuid.UUID
	AvatarURL  *string
	AvatarMeta []byte
	Latitude   float64
	Longitude  float64
}

type MapView struct {
	Pins  []Pin
	Total int
}

// listPos is the last item of a page; Cell is the caller's cell when the
// cursor was issued.
type listPos struct {
	Cell int64     `json:"c"`
	D    int       `json:"d"`
	M    int       `json:"m"`
	ID   uuid.UUID `json:"id"`
}
