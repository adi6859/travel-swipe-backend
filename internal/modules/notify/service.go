package notify

import (
	"context"
	"strconv"

	"github.com/google/uuid"

	"github.com/adi6859/travel-swipe-backend/internal/modules/matching"
	"github.com/adi6859/travel-swipe-backend/internal/platform/pagecursor"
	"github.com/adi6859/travel-swipe-backend/pkg/clock"
	apperrors "github.com/adi6859/travel-swipe-backend/pkg/errors"
	"github.com/adi6859/travel-swipe-backend/pkg/require"
)

// Service serves the caller's inbox.
type Service struct {
	repo  *Repository
	clock clock.Clock
}

func NewService(repo *Repository, clk clock.Clock) *Service {
	require.AllNotNil("notify service", map[string]any{"repo": repo, "clock": clk})
	return &Service{repo: repo, clock: clk}
}

func invalidField(field, msg string) error {
	return apperrors.InvalidFields("request validation failed", map[string]string{field: msg})
}

// Listed is a notification with its actor's card, nil without an actor.
type Listed struct {
	Notification
	Actor *matching.Traveller
}

type Page struct {
	Items      []Listed
	NextCursor string
}

// List returns the caller's visible notifications, newest first.
func (s *Service) List(ctx context.Context, caller uuid.UUID, limit int, cursor string) (Page, error) {
	switch {
	case limit == 0:
		limit = defaultListLimit
	case limit < 1 || limit > maxListLimit:
		return Page{}, invalidField("limit", "must be between 1 and "+strconv.Itoa(maxListLimit))
	}
	scope := pagecursor.Scope("notifications", caller.String())
	var pos listPos
	ok, err := pagecursor.Decode(cursor, scope, &pos)
	if err != nil {
		return Page{}, invalidField("cursor", "is invalid")
	}
	var after *listPos
	if ok {
		after = &pos
	}
	rows, err := s.repo.list(ctx, caller, after, limit+1)
	if err != nil {
		return Page{}, apperrors.Internal("list notifications", err)
	}
	var page Page
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[limit-1]
		page.NextCursor = pagecursor.Encode(scope, listPos{At: last.CreatedAt.UnixMicro(), ID: last.ID})
	}
	var actorIDs []uuid.UUID
	for _, n := range rows {
		if n.ActorID != nil {
			actorIDs = append(actorIDs, *n.ActorID)
		}
	}
	cards, err := s.repo.cards(ctx, actorIDs)
	if err != nil {
		return Page{}, apperrors.Internal("load notification actors", err)
	}
	byID := make(map[uuid.UUID]*matching.Traveller, len(cards))
	for i := range cards {
		byID[cards[i].UserID] = &cards[i]
	}
	page.Items = make([]Listed, len(rows))
	for i, n := range rows {
		page.Items[i] = Listed{Notification: n}
		if n.ActorID != nil {
			page.Items[i].Actor = byID[*n.ActorID]
		}
	}
	return page, nil
}

// Unread counts the caller's unread notifications that List would show.
func (s *Service) Unread(ctx context.Context, caller uuid.UUID) (int, error) {
	n, err := s.repo.unread(ctx, caller)
	if err != nil {
		return 0, apperrors.Internal("count unread notifications", err)
	}
	return n, nil
}

// MarkRead marks the given notifications, or all of them, read. IDs that are
// not the caller's are ignored.
func (s *Service) MarkRead(ctx context.Context, caller uuid.UUID, ids []uuid.UUID, all bool) error {
	switch {
	case all == (len(ids) > 0):
		return invalidField("ids", "send either ids or all: true")
	case len(ids) > maxReadIDs:
		return invalidField("ids", "must contain at most "+strconv.Itoa(maxReadIDs)+" IDs")
	}
	var err error
	if all {
		err = s.repo.markAllRead(ctx, caller, s.clock.Now())
	} else {
		err = s.repo.markRead(ctx, caller, ids, s.clock.Now())
	}
	if err != nil {
		return apperrors.Internal("mark notifications read", err)
	}
	return nil
}
