package nearby

import (
	"context"
	"errors"
	"math"
	"sort"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/adi6859/travel-swipe-backend/internal/modules/matching"
	"github.com/adi6859/travel-swipe-backend/internal/modules/plans"
	"github.com/adi6859/travel-swipe-backend/internal/platform/pagecursor"
	apperrors "github.com/adi6859/travel-swipe-backend/pkg/errors"
)

func checkRadius(r int) (int, error) {
	if r == 0 {
		return defaultRadiusKm, nil
	}
	if !radiusChips[r] {
		return 0, invalidField("radius_km", "must be one of 2, 5, 10, 20")
	}
	return r, nil
}

// callerCell enforces reciprocity: the caller must be discoverable and have
// a fresh, valid location.
func (s *Service) callerCell(ctx context.Context, caller uuid.UUID, now time.Time) (int64, error) {
	st, err := s.repo.settings(ctx, caller)
	if err != nil {
		return 0, apperrors.Internal("load nearby settings", err)
	}
	if !st.Discoverable {
		return 0, apperrors.Forbidden("turn on nearby discovery to see travellers around you")
	}
	cell, at, ok, err := s.repo.location(ctx, caller)
	if err != nil {
		return 0, apperrors.Internal("load location", err)
	}
	if !ok || !at.After(now.Add(-locationFreshFor)) || !validCell(cell) {
		return 0, conflictReason("share your location to see travellers nearby", ReasonLocationRequired)
	}
	return cell, nil
}

// distanceKey orders displayed distances ascending with hidden ones last.
func distanceKey(d *int) int {
	if d == nil {
		return math.MaxInt
	}
	return *d
}

func itemLess(a, b Item) bool {
	da, db := distanceKey(a.DistanceKm), distanceKey(b.DistanceKm)
	switch {
	case da != db:
		return da < db
	case a.Compatibility.MatchPercent != b.Compatibility.MatchPercent:
		return a.Compatibility.MatchPercent > b.Compatibility.MatchPercent
	}
	return a.Traveller.UserID.String() < b.Traveller.UserID.String()
}

// around returns every traveller the caller at cell may see within radiusKm,
// ordered for display.
func (s *Service) around(ctx context.Context, caller uuid.UUID, cell int64, radiusKm int, f candidateFilter, now time.Time) ([]Item, error) {
	disk, err := diskCells(cell, radiusKm)
	if err != nil {
		return nil, apperrors.Internal("expand location cell", err)
	}
	rows, err := s.repo.candidates(ctx, caller, disk, now, now.Add(-locationFreshFor), plans.Today(now), f)
	if err != nil {
		return nil, apperrors.Internal("load nearby candidates", err)
	}

	type inReach struct {
		candidate
		km float64
	}
	kept := make([]inReach, 0, len(rows))
	ids := []uuid.UUID{caller}
	for _, c := range rows {
		d, err := distanceKm(cell, c.Cell)
		if err != nil {
			continue
		}
		if d <= float64(min(radiusKm, reachKm[c.Visibility])) {
			kept = append(kept, inReach{c, d})
			ids = append(ids, c.UserID)
		}
	}
	profiles, err := s.travellers.Travellers(ctx, ids)
	if err != nil {
		return nil, apperrors.Internal("load nearby travellers", err)
	}
	byID := make(map[uuid.UUID]matching.Traveller, len(profiles))
	for _, t := range profiles {
		byID[t.UserID] = t
	}
	me, ok := byID[caller]
	if !ok {
		return nil, apperrors.Internal("load caller profile", errors.New("nearby: caller profile missing"))
	}

	items := make([]Item, 0, len(kept))
	for _, c := range kept {
		t, ok := byID[c.UserID]
		if !ok {
			continue
		}
		if !c.ShowInterests {
			t.Interests = []string{}
		}
		it := Item{
			Traveller: t, Compatibility: matching.Compatible(me.Compat(), t.Compat()), CommonTrips: []CommonTrip{},
			cell: c.Cell, visibility: c.Visibility, showCommonTrips: c.ShowCommonTrips,
		}
		if c.Visibility != VisibilityHidden {
			km := displayKm(c.km)
			it.DistanceKm = &km
		}
		items = append(items, it)
	}
	sort.Slice(items, func(i, j int) bool { return itemLess(items[i], items[j]) })
	return items, nil
}

// List returns nearby travellers within the radius and their own reach.
func (s *Service) List(ctx context.Context, caller uuid.UUID, q Query) (Page, error) {
	radius, err := checkRadius(q.RadiusKm)
	if err != nil {
		return Page{}, err
	}
	filter := q.Filter
	if filter == "" {
		filter = FilterAll
	}
	if filter != FilterAll && filter != FilterSameTrips {
		return Page{}, invalidField("filter", "must be all or same_trips")
	}
	limit := q.Limit
	switch {
	case limit == 0:
		limit = defaultListLimit
	case limit < 1 || limit > maxListLimit:
		return Page{}, invalidField("limit", "must be between 1 and "+strconv.Itoa(maxListLimit))
	}
	if q.Interest != "" {
		known, err := s.repo.interestExists(ctx, q.Interest)
		if err != nil {
			return Page{}, apperrors.Internal("check interest", err)
		}
		if !known {
			return Page{}, invalidField("interest", "is not a known interest")
		}
	}
	trip := ""
	if q.TripID != nil {
		trip = q.TripID.String()
	}
	scope := pagecursor.Scope("nearby", caller.String(), strconv.Itoa(radius), filter, q.Interest, trip)
	var pos listPos
	hasPos, err := pagecursor.Decode(q.Cursor, scope, &pos)
	if err != nil {
		return Page{}, invalidField("cursor", "is invalid")
	}

	now := s.clock.Now()
	cell, err := s.callerCell(ctx, caller, now)
	if err != nil {
		return Page{}, err
	}
	if hasPos && pos.Cell != cell {
		return Page{}, conflictReason("your location changed; reload nearby travellers", ReasonLocationChanged)
	}
	all, err := s.around(ctx, caller, cell, radius, candidateFilter{Interest: q.Interest, TripID: q.TripID, SameTrips: filter == FilterSameTrips}, now)
	if err != nil {
		return Page{}, err
	}

	start := 0
	if hasPos {
		ref := Item{Compatibility: matching.Compatibility{MatchPercent: pos.M}, Traveller: matching.Traveller{UserID: pos.ID}}
		if pos.D >= 0 {
			ref.DistanceKm = &pos.D
		}
		for start < len(all) && !itemLess(ref, all[start]) {
			start++
		}
	}
	end := min(start+limit, len(all))
	page := Page{Items: all[start:end], Total: len(all)}
	if end < len(all) && end > start {
		last := all[end-1]
		d := -1
		if last.DistanceKm != nil {
			d = *last.DistanceKm
		}
		page.NextCursor = pagecursor.Encode(scope, listPos{Cell: cell, D: d, M: last.Compatibility.MatchPercent, ID: last.Traveller.UserID})
	}

	var sharing []uuid.UUID
	for _, it := range page.Items {
		if it.showCommonTrips {
			sharing = append(sharing, it.Traveller.UserID)
		}
	}
	trips, err := s.repo.commonTrips(ctx, caller, sharing, plans.Today(now))
	if err != nil {
		return Page{}, apperrors.Internal("load common trips", err)
	}
	byUser := map[uuid.UUID][]CommonTrip{}
	for _, t := range trips {
		byUser[t.UserID] = append(byUser[t.UserID], t)
	}
	for i := range page.Items {
		if ts, ok := byUser[page.Items[i].Traveller.UserID]; ok {
			page.Items[i].CommonTrips = ts
		}
	}
	return page, nil
}

// Map returns fuzzed pins for nearby travellers who show their distance.
func (s *Service) Map(ctx context.Context, caller uuid.UUID, radiusKm int) (MapView, error) {
	radius, err := checkRadius(radiusKm)
	if err != nil {
		return MapView{}, err
	}
	now := s.clock.Now()
	cell, err := s.callerCell(ctx, caller, now)
	if err != nil {
		return MapView{}, err
	}
	all, err := s.around(ctx, caller, cell, radius, candidateFilter{}, now)
	if err != nil {
		return MapView{}, err
	}
	out := MapView{Pins: []Pin{}}
	for _, it := range all {
		if it.visibility == VisibilityHidden {
			continue
		}
		out.Total++
		if len(out.Pins) == maxPins {
			continue
		}
		lat, lng, err := s.pins.Pin(it.Traveller.UserID, it.cell, now)
		if err != nil {
			return MapView{}, apperrors.Internal("place map pin", err)
		}
		out.Pins = append(out.Pins, Pin{
			UserID: it.Traveller.UserID, AvatarURL: it.Traveller.AvatarURL, AvatarMeta: it.Traveller.AvatarMeta,
			Latitude: lat, Longitude: lng,
		})
	}
	return out, nil
}
