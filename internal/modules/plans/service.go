package plans

import (
	"context"
	stdErrors "errors"
	"time"

	"github.com/google/uuid"

	"github.com/adi6859/travel-swipe-backend/internal/modules/catalog"
	"github.com/adi6859/travel-swipe-backend/internal/platform/database"
	"github.com/adi6859/travel-swipe-backend/internal/platform/pagecursor"
	"github.com/adi6859/travel-swipe-backend/pkg/clock"
	apperrors "github.com/adi6859/travel-swipe-backend/pkg/errors"
	"github.com/adi6859/travel-swipe-backend/pkg/require"
)

// Catalog loads trip cards for plan listings.
type Catalog interface {
	CardsByIDs(ctx context.Context, ids []uuid.UUID, now time.Time) ([]catalog.TripCard, error)
}

type Service struct {
	repo    *Repository
	catalog Catalog
	tx      database.TxRunner
	clock   clock.Clock
}

func NewService(repo *Repository, cat Catalog, tx database.TxRunner, clk clock.Clock) *Service {
	require.AllNotNil("plans service", map[string]any{"repo": repo, "catalog": cat, "tx": tx, "clock": clk})
	return &Service{repo: repo, catalog: cat, tx: tx, clock: clk}
}

func invalidField(field, msg string) error {
	return apperrors.InvalidFields("request validation failed", map[string]string{field: msg})
}

// Today returns the current date in IST as YYYY-MM-DD.
func Today(now time.Time) string {
	return now.In(catalog.IST).Format(dateLayout)
}

// ParseMonth parses YYYY-MM into the first day of that month (UTC midnight).
func ParseMonth(raw string) (time.Time, bool) {
	m, err := time.Parse(monthLayout, raw)
	return m, err == nil
}

// Put creates or replaces the caller's plan for the trip.
func (s *Service) Put(ctx context.Context, userID, tripID uuid.UUID, in Input) (Plan, error) {
	if (in.DepartureID == nil) == (in.Month == nil) {
		return Plan{}, invalidField("departure_id", "send exactly one of departure_id or month")
	}
	if in.Stage != StageInterested && in.Stage != StageBooked {
		return Plan{}, invalidField("stage", "must be interested or booked")
	}
	now := s.clock.Now()
	today := Today(now)
	if in.Month != nil && in.Month.Format(monthLayout) < today[:7] {
		return Plan{}, invalidField("month", "must not be before the current month")
	}

	var out Plan
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		status, err := s.repo.tripStatus(ctx, tripID, now)
		if err != nil {
			return err
		}
		if status != "published" {
			return ErrTripExpired
		}
		var start, end time.Time
		if in.DepartureID != nil {
			if start, end, err = s.repo.upcomingDeparture(ctx, tripID, *in.DepartureID, today); err != nil {
				return err
			}
		} else {
			start, end = *in.Month, in.Month.AddDate(0, 1, -1)
		}
		if in.Visible {
			complete, err := s.repo.profileComplete(ctx, userID)
			if err != nil {
				return err
			}
			if !complete {
				return ErrProfileIncomplete
			}
		}
		out, err = s.repo.Upsert(ctx, userID, tripID, in, start, end, today, now)
		return err
	})
	switch {
	case stdErrors.Is(err, ErrTripNotFound):
		return Plan{}, apperrors.NotFound("trip not found")
	case stdErrors.Is(err, ErrTripExpired):
		return Plan{}, apperrors.Conflict("trip is no longer bookable")
	case stdErrors.Is(err, ErrBadDeparture):
		return Plan{}, invalidField("departure_id", "is not an upcoming departure of this trip")
	case stdErrors.Is(err, ErrProfileIncomplete):
		return Plan{}, apperrors.Conflict("add a display name and date of birth before becoming visible")
	case stdErrors.Is(err, ErrPlanCapFull):
		return Plan{}, apperrors.Conflict("active plan limit reached; remove a plan first")
	case err != nil:
		return Plan{}, apperrors.Internal("save plan", err)
	}
	return out, nil
}

func (s *Service) Delete(ctx context.Context, userID, tripID uuid.UUID) error {
	if err := s.repo.Delete(ctx, userID, tripID); err != nil {
		return apperrors.Internal("delete plan", err)
	}
	return nil
}

// ListItem pairs a plan with its trip card.
type ListItem struct {
	Plan Plan
	Card catalog.TripCard
}

type ListPage struct {
	Items      []ListItem
	NextCursor string
}

// List returns one page of the caller's upcoming or past plans.
func (s *Service) List(ctx context.Context, userID uuid.UUID, when string, limit int, cursor string) (ListPage, error) {
	if when == "" {
		when = WhenUpcoming
	}
	if when != WhenUpcoming && when != WhenPast {
		return ListPage{}, invalidField("when", "must be upcoming or past")
	}
	switch {
	case limit == 0:
		limit = defaultPlansLimit
	case limit < 1 || limit > maxPlansLimit:
		return ListPage{}, invalidField("limit", "must be between 1 and 50")
	}
	scope := pagecursor.Scope("plans", userID.String(), when)
	var pos listPos
	ok, err := pagecursor.Decode(cursor, scope, &pos)
	if err != nil {
		return ListPage{}, invalidField("cursor", "is invalid")
	}
	var after *listPos
	if ok {
		after = &pos
	}
	now := s.clock.Now()
	rows, err := s.repo.List(ctx, userID, when, Today(now), after, limit+1)
	if err != nil {
		return ListPage{}, apperrors.Internal("list plans", err)
	}
	var page ListPage
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[limit-1]
		date := last.StartDate
		if when == WhenPast {
			date = last.EndDate
		}
		page.NextCursor = pagecursor.Encode(scope, listPos{Date: date.Format(dateLayout), ID: last.TripID})
	}
	ids := make([]uuid.UUID, len(rows))
	for i, r := range rows {
		ids[i] = r.TripID
	}
	cards, err := s.catalog.CardsByIDs(ctx, ids, now)
	if err != nil {
		return ListPage{}, apperrors.Internal("load plan trips", err)
	}
	byID := make(map[uuid.UUID]catalog.TripCard, len(cards))
	for _, c := range cards {
		byID[c.ID] = c
	}
	page.Items = make([]ListItem, 0, len(rows))
	for _, r := range rows {
		if card, ok := byID[r.TripID]; ok {
			page.Items = append(page.Items, ListItem{Plan: r, Card: card})
		}
	}
	return page, nil
}
