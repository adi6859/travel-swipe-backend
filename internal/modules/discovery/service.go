package discovery

import (
	"context"
	stdErrors "errors"
	"time"

	"github.com/google/uuid"

	"github.com/adi6859/travel-swipe-backend/internal/modules/catalog"
	"github.com/adi6859/travel-swipe-backend/internal/modules/travelprofile"
	"github.com/adi6859/travel-swipe-backend/internal/platform/database"
	"github.com/adi6859/travel-swipe-backend/pkg/clock"
	apperrors "github.com/adi6859/travel-swipe-backend/pkg/errors"
	"github.com/adi6859/travel-swipe-backend/pkg/require"
)

// ProfileReader loads a user's travel profile (an empty profile when unsaved).
type ProfileReader interface {
	Get(ctx context.Context, userID uuid.UUID) (travelprofile.Profile, error)
}

// Catalog is the catalogue access discovery needs.
type Catalog interface {
	FeedCandidates(ctx context.Context, userID uuid.UUID, now, skippedSince, popularSince time.Time, limit int) ([]catalog.FeedCandidate, error)
	CardsByIDs(ctx context.Context, ids []uuid.UUID, now time.Time) ([]catalog.TripCard, error)
}

type Service struct {
	repo     *Repository
	catalog  Catalog
	profiles ProfileReader
	tx       database.TxRunner
	clock    clock.Clock
}

func NewService(repo *Repository, cat Catalog, profiles ProfileReader, tx database.TxRunner, clk clock.Clock) *Service {
	require.AllNotNil("discovery service", map[string]any{
		"repo": repo, "catalog": cat, "profiles": profiles, "tx": tx, "clock": clk,
	})
	return &Service{repo: repo, catalog: cat, profiles: profiles, tx: tx, clock: clk}
}

func invalidField(field, msg string) error {
	return apperrors.InvalidFields("request validation failed", map[string]string{field: msg})
}

func profileVersion(p travelprofile.Profile) int64 {
	if p.UpdatedAt == nil {
		return 0
	}
	return p.UpdatedAt.UnixMicro()
}

// Feed returns one page of the caller's ranked swipe deck.
func (s *Service) Feed(ctx context.Context, userID uuid.UUID, limit int, cursor string) (FeedPage, error) {
	switch {
	case limit == 0:
		limit = defaultFeedLimit
	case limit < 1 || limit > maxFeedLimit:
		return FeedPage{}, invalidField("limit", "must be between 1 and 30")
	}
	profile, err := s.profiles.Get(ctx, userID)
	if err != nil {
		return FeedPage{}, apperrors.Internal("load travel profile", err)
	}
	now := s.clock.Now()
	version := profileVersion(profile)

	// The cursor stores whole seconds, so page one scores at that precision too.
	snapshot := now.Truncate(time.Second)
	var after *feedCursor
	if cursor != "" {
		c, err := decodeFeedCursor(cursor, userID, version, now)
		switch {
		case stdErrors.Is(err, errCursorStale):
			return FeedPage{}, apperrors.Conflict("the feed changed; restart from the first page")
		case err != nil:
			return FeedPage{}, invalidField("cursor", "is invalid")
		}
		snapshot, after = time.Unix(c.Snapshot, 0), &c
	}

	candidates, err := s.catalog.FeedCandidates(ctx, userID, now, now.Add(-skipCooldown), now.Add(-popularityWindow), maxFeedCandidates)
	if err != nil {
		return FeedPage{}, apperrors.Internal("load feed candidates", err)
	}
	trips := make([]RankTrip, len(candidates))
	for i, c := range candidates {
		trips[i] = RankTrip{
			ID: c.ID, Interests: c.Interests, Difficulty: c.Difficulty, DurationDays: c.DurationDays,
			MinPricePerDay: c.MinPricePerDay, NextDeparture: c.NextDeparture, PublishedAt: c.PublishedAt, Popularity: c.Popularity,
		}
	}
	mode, ranked := Rank(RankProfile{Interests: profile.Interests, Styles: profile.TravelStyles, BudgetBand: profile.BudgetBand}, trips, snapshot)

	start := 0
	if after != nil {
		for start < len(ranked) && !isAfter(ranked[start], *after) {
			start++
		}
	}
	end := min(start+limit, len(ranked))
	pageRanked := ranked[start:end]

	ids := make([]uuid.UUID, len(pageRanked))
	for i, r := range pageRanked {
		ids[i] = r.Trip.ID
	}
	cards, err := s.catalog.CardsByIDs(ctx, ids, now)
	if err != nil {
		return FeedPage{}, apperrors.Internal("load feed cards", err)
	}
	byID := make(map[uuid.UUID]catalog.TripCard, len(cards))
	for _, c := range cards {
		byID[c.ID] = c
	}

	page := FeedPage{Mode: mode, Items: make([]FeedItem, 0, len(pageRanked))}
	for _, r := range pageRanked {
		if card, ok := byID[r.Trip.ID]; ok {
			page.Items = append(page.Items, FeedItem{Card: card, Match: r.Match})
		}
	}
	if end < len(ranked) && len(pageRanked) > 0 {
		last := pageRanked[len(pageRanked)-1]
		page.NextCursor = encodeFeedCursor(feedCursor{
			Owner: ownerTag(userID), Profile: version, Snapshot: snapshot.Unix(), Score: last.Score, ID: last.Trip.ID,
		})
	}
	return page, nil
}

// isAfter reports whether r comes strictly after the cursor position in
// (score DESC, id ASC) order.
func isAfter(r Ranked, c feedCursor) bool {
	if r.Score != c.Score {
		return r.Score < c.Score
	}
	return r.Trip.ID.String() > c.ID.String()
}

// Swipe records the caller's action on a trip.
func (s *Service) Swipe(ctx context.Context, userID, tripID uuid.UUID, action Action) (SwipeResult, error) {
	if !action.valid() {
		return SwipeResult{}, invalidField("action", "must be one of: skip, maybe, interested")
	}
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		return s.repo.Swipe(ctx, userID, tripID, action, s.clock.Now())
	})
	if err != nil {
		return SwipeResult{}, mapSaveErr(err, "record swipe")
	}
	return SwipeResult{Action: action, Saved: action.saves(), Interested: action == ActionInterested}, nil
}

func (s *Service) Save(ctx context.Context, userID, tripID uuid.UUID) error {
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		return s.repo.Save(ctx, userID, tripID, s.clock.Now())
	})
	if err != nil {
		return mapSaveErr(err, "save trip")
	}
	return nil
}

func (s *Service) Unsave(ctx context.Context, userID, tripID uuid.UUID) error {
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		return s.repo.Unsave(ctx, userID, tripID)
	})
	if err != nil {
		return apperrors.Internal("unsave trip", err)
	}
	return nil
}

func mapSaveErr(err error, op string) error {
	switch {
	case stdErrors.Is(err, ErrTripNotFound):
		return apperrors.NotFound("trip not found")
	case stdErrors.Is(err, ErrTripExpired):
		return apperrors.Conflict("trip is no longer bookable")
	case stdErrors.Is(err, ErrSavedCapFull):
		return apperrors.Conflict("saved trips limit reached; remove a saved trip first")
	}
	return apperrors.Internal(op, err)
}

// SavedTrips returns one page of the caller's saved trips.
func (s *Service) SavedTrips(ctx context.Context, userID uuid.UUID, limit int, cursor string) (SavedPage, error) {
	switch {
	case limit == 0:
		limit = defaultSavedLimit
	case limit < 1 || limit > maxSavedLimit:
		return SavedPage{}, invalidField("limit", "must be between 1 and 50")
	}
	pos, err := decodeSavedCursor(cursor, userID)
	if err != nil {
		return SavedPage{}, invalidField("cursor", "is invalid")
	}
	now := s.clock.Now()
	rows, err := s.repo.ListSaved(ctx, userID, now, pos, limit+1)
	if err != nil {
		return SavedPage{}, apperrors.Internal("list saved trips", err)
	}
	var page SavedPage
	if len(rows) > limit {
		rows = rows[:limit]
		page.NextCursor = encodeSavedCursor(userID, rows[limit-1])
	}
	ids := make([]uuid.UUID, len(rows))
	for i, r := range rows {
		ids[i] = r.TripID
	}
	cards, err := s.catalog.CardsByIDs(ctx, ids, now)
	if err != nil {
		return SavedPage{}, apperrors.Internal("load saved trip cards", err)
	}
	byID := make(map[uuid.UUID]catalog.TripCard, len(cards))
	for _, c := range cards {
		byID[c.ID] = c
	}
	page.Items = make([]SavedItem, 0, len(rows))
	for _, r := range rows {
		if card, ok := byID[r.TripID]; ok {
			page.Items = append(page.Items, SavedItem{Card: card, SavedAt: r.SavedAt, Interested: r.Interested})
		}
	}
	return page, nil
}

// TravelDNA computes the caller's Travel DNA.
func (s *Service) TravelDNA(ctx context.Context, userID uuid.UUID) (DNA, error) {
	profile, err := s.profiles.Get(ctx, userID)
	if err != nil {
		return DNA{}, apperrors.Internal("load travel profile", err)
	}
	rows, err := s.repo.PositiveSwipes(ctx, userID, s.clock.Now().Add(-dnaWindow), dnaMaxSwipes)
	if err != nil {
		return DNA{}, apperrors.Internal("load swipes", err)
	}
	swipes := make([]DNATrip, len(rows))
	for i, r := range rows {
		swipes[i] = DNATrip{Interests: r.Interests, MinPricePerDay: r.MinPricePerDay}
	}
	return ComputeDNA(DNAProfile{
		Interests: profile.Interests, Styles: profile.TravelStyles, GroupSize: profile.GroupSize, BudgetBand: profile.BudgetBand,
	}, swipes), nil
}
