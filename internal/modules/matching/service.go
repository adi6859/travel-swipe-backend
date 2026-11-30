package matching

import (
	"context"
	stdErrors "errors"
	"sort"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/adi6859/travel-swipe-backend/internal/modules/discovery"
	"github.com/adi6859/travel-swipe-backend/internal/modules/plans"
	"github.com/adi6859/travel-swipe-backend/internal/platform/pagecursor"
	"github.com/adi6859/travel-swipe-backend/pkg/clock"
	apperrors "github.com/adi6859/travel-swipe-backend/pkg/errors"
	"github.com/adi6859/travel-swipe-backend/pkg/require"
)

// DNAReader computes a traveller's Travel DNA.
type DNAReader interface {
	TravelDNA(ctx context.Context, userID uuid.UUID) (discovery.DNA, error)
}

// RelationReader reports the social state between viewer and target; the
// social module implements it.
type RelationReader interface {
	Relation(ctx context.Context, viewer, target uuid.UUID) (Relation, error)
}

type Service struct {
	repo      *Repository
	dna       DNAReader
	relations RelationReader
	clock     clock.Clock
}

func NewService(repo *Repository, dna DNAReader, relations RelationReader, clk clock.Clock) *Service {
	require.AllNotNil("matching service", map[string]any{"repo": repo, "dna": dna, "relations": relations, "clock": clk})
	return &Service{repo: repo, dna: dna, relations: relations, clock: clk}
}

func invalidField(field, msg string) error {
	return apperrors.InvalidFields("request validation failed", map[string]string{field: msg})
}

func pageLimit(limit int) (int, error) {
	switch {
	case limit == 0:
		return defaultListLimit, nil
	case limit < 1 || limit > maxListLimit:
		return 0, invalidField("limit", "must be between 1 and "+strconv.Itoa(maxListLimit))
	}
	return limit, nil
}

// checkFilters validates ages and the women-only gate for the caller.
func (s *Service) checkFilters(ctx context.Context, caller uuid.UUID, f Filters) error {
	for field, age := range map[string]int{"min_age": f.MinAge, "max_age": f.MaxAge} {
		if age != 0 && (age < minFilterAge || age > maxFilterAge) {
			return invalidField(field, "must be between 18 and 100")
		}
	}
	if f.MinAge != 0 && f.MaxAge != 0 && f.MinAge > f.MaxAge {
		return invalidField("min_age", "must not be greater than max_age")
	}
	if f.WomenOnly {
		g, err := s.repo.CallerGender(ctx, caller)
		if err != nil {
			return apperrors.Internal("load caller gender", err)
		}
		if g == nil || *g != "female" {
			return apperrors.Forbidden("women-only results are available to women travellers")
		}
	}
	return nil
}

// CoTravellers lists other visible travellers on a trip the caller is
// visibly planning.
func (s *Service) CoTravellers(ctx context.Context, caller, tripID uuid.UUID, f Filters, limit int, cursor string) (CoTravellerPage, error) {
	limit, err := pageLimit(limit)
	if err != nil {
		return CoTravellerPage{}, err
	}
	if err := s.checkFilters(ctx, caller, f); err != nil {
		return CoTravellerPage{}, err
	}
	scope := pagecursor.Scope("co-travellers", caller.String(), tripID.String(), f.key())
	var pos coPos
	hasPos, err := pagecursor.Decode(cursor, scope, &pos)
	if err != nil {
		return CoTravellerPage{}, invalidField("cursor", "is invalid")
	}

	now := s.clock.Now()
	today := plans.Today(now)
	mine, err := s.repo.CallerPlan(ctx, caller, tripID, today)
	if stdErrors.Is(err, ErrNotFound) {
		return CoTravellerPage{}, apperrors.Forbidden("make your plan on this trip visible to see co-travellers")
	}
	if err != nil {
		return CoTravellerPage{}, apperrors.Internal("load caller plan", err)
	}
	me, err := s.repo.Traveller(ctx, caller, caller)
	if err != nil {
		return CoTravellerPage{}, apperrors.Internal("load caller profile", err)
	}
	rows, err := s.repo.CoTravellers(ctx, caller, tripID, mine, f, now, today)
	if err != nil {
		return CoTravellerPage{}, apperrors.Internal("load co-travellers", err)
	}

	all := make([]CoTraveller, len(rows))
	for i, r := range rows {
		all[i] = CoTraveller{Traveller: r.Traveller, Plan: r.PlanInfo, Tier: r.Tier, Compatibility: Compatible(me.compat(), r.Traveller.compat())}
	}
	sort.Slice(all, func(i, j int) bool { return coLess(all[i], all[j]) })

	start := 0
	if hasPos {
		for start < len(all) && !coAfter(all[start], pos) {
			start++
		}
	}
	end := min(start+limit, len(all))
	page := CoTravellerPage{Items: all[start:end], Total: len(all)}
	if end < len(all) && end > start {
		last := all[end-1]
		page.NextCursor = pagecursor.Encode(scope, coPos{Tier: last.Tier, Score: last.Compatibility.Score, Updated: last.Plan.UpdatedAt.UnixMicro(), ID: last.Traveller.UserID})
	}
	return page, nil
}

// coLess orders by tier, compatibility score (desc), latest plan update,
// then user ID.
func coLess(a, b CoTraveller) bool {
	switch {
	case a.Tier != b.Tier:
		return a.Tier < b.Tier
	case a.Compatibility.Score != b.Compatibility.Score:
		return a.Compatibility.Score > b.Compatibility.Score
	case !a.Plan.UpdatedAt.Equal(b.Plan.UpdatedAt):
		return a.Plan.UpdatedAt.After(b.Plan.UpdatedAt)
	}
	return a.Traveller.UserID.String() < b.Traveller.UserID.String()
}

func coAfter(c CoTraveller, p coPos) bool {
	ref := CoTraveller{Tier: p.Tier, Compatibility: Compatibility{Score: p.Score}, Plan: PlanInfo{UpdatedAt: time.UnixMicro(p.Updated)}, Traveller: Traveller{UserID: p.ID}}
	return coLess(ref, c)
}

// Matches lists each traveller whose visible plans overlap the caller's.
func (s *Service) Matches(ctx context.Context, caller uuid.UUID, f Filters, limit int, cursor string) (MatchPage, error) {
	limit, err := pageLimit(limit)
	if err != nil {
		return MatchPage{}, err
	}
	if err := s.checkFilters(ctx, caller, f); err != nil {
		return MatchPage{}, err
	}
	scope := pagecursor.Scope("matches", caller.String(), f.key())
	var pos matchPos
	hasPos, err := pagecursor.Decode(cursor, scope, &pos)
	if err != nil {
		return MatchPage{}, invalidField("cursor", "is invalid")
	}

	now := s.clock.Now()
	today := plans.Today(now)
	visible, err := s.repo.HasVisiblePlans(ctx, caller, today)
	if err != nil {
		return MatchPage{}, apperrors.Internal("load caller plans", err)
	}
	if !visible {
		return MatchPage{Items: []Match{}, Reason: ReasonNoVisible}, nil
	}
	me, err := s.repo.Traveller(ctx, caller, caller)
	if err != nil {
		return MatchPage{}, apperrors.Internal("load caller profile", err)
	}
	rows, err := s.repo.MatchRows(ctx, caller, f, now, today)
	if err != nil {
		return MatchPage{}, apperrors.Internal("load matches", err)
	}

	byUser := map[uuid.UUID]*Match{}
	var all []*Match
	for _, r := range rows {
		m, ok := byUser[r.UserID]
		if !ok {
			m = &Match{Traveller: r.Traveller, Compatibility: Compatible(me.compat(), r.Traveller.compat())}
			byUser[r.UserID] = m
			all = append(all, m)
		}
		m.SharedPlans = append(m.SharedPlans, r.PlanInfo)
	}
	for _, m := range all {
		sort.Slice(m.SharedPlans, func(i, j int) bool {
			a, b := m.SharedPlans[i], m.SharedPlans[j]
			if !a.StartDate.Equal(b.StartDate) {
				return a.StartDate.Before(b.StartDate)
			}
			return a.TripID.String() < b.TripID.String()
		})
	}
	sort.Slice(all, func(i, j int) bool { return matchLess(*all[i], *all[j]) })

	start := 0
	if hasPos {
		ref := Match{SharedPlans: make([]PlanInfo, pos.N), Compatibility: Compatibility{Score: pos.Score}, Traveller: Traveller{UserID: pos.ID}}
		for start < len(all) && !matchLess(ref, *all[start]) {
			start++
		}
	}
	end := min(start+limit, len(all))
	page := MatchPage{Items: make([]Match, 0, end-start)}
	for _, m := range all[start:end] {
		page.Items = append(page.Items, *m)
	}
	if end < len(all) && end > start {
		last := all[end-1]
		page.NextCursor = pagecursor.Encode(scope, matchPos{N: len(last.SharedPlans), Score: last.Compatibility.Score, ID: last.Traveller.UserID})
	}
	return page, nil
}

func matchLess(a, b Match) bool {
	switch {
	case len(a.SharedPlans) != len(b.SharedPlans):
		return len(a.SharedPlans) > len(b.SharedPlans)
	case a.Compatibility.Score != b.Compatibility.Score:
		return a.Compatibility.Score > b.Compatibility.Score
	}
	return a.Traveller.UserID.String() < b.Traveller.UserID.String()
}

// Profile returns the public profile of target as seen by viewer.
func (s *Service) Profile(ctx context.Context, viewer, target uuid.UUID) (Profile, discovery.DNA, error) {
	t, err := s.repo.Traveller(ctx, viewer, target)
	if stdErrors.Is(err, ErrNotFound) {
		return Profile{}, discovery.DNA{}, apperrors.NotFound("user not found")
	}
	if err != nil {
		return Profile{}, discovery.DNA{}, apperrors.Internal("load traveller", err)
	}
	dna, err := s.dna.TravelDNA(ctx, target)
	if err != nil {
		return Profile{}, discovery.DNA{}, err
	}
	out := Profile{Traveller: t, Viewer: Viewer{IsSelf: viewer == target, SharedPlans: []PlanInfo{}, Relation: Relation{ConnectionStatus: ConnectionNone}}}
	if out.Viewer.IsSelf {
		return out, dna, nil
	}
	if out.Viewer.Relation, err = s.relations.Relation(ctx, viewer, target); err != nil {
		return Profile{}, discovery.DNA{}, apperrors.Internal("load connection state", err)
	}
	me, err := s.repo.Traveller(ctx, viewer, viewer)
	if err != nil {
		return Profile{}, discovery.DNA{}, apperrors.Internal("load viewer profile", err)
	}
	c := Compatible(me.compat(), t.compat())
	out.Viewer.Compatibility = &c
	if out.Viewer.SharedPlans, err = s.repo.SharedPlans(ctx, viewer, target, plans.Today(s.clock.Now())); err != nil {
		return Profile{}, discovery.DNA{}, apperrors.Internal("load shared plans", err)
	}
	return out, dna, nil
}
