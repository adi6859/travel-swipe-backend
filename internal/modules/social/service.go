package social

import (
	"context"
	stdErrors "errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/adi6859/travel-swipe-backend/internal/modules/catalog"
	"github.com/adi6859/travel-swipe-backend/internal/modules/matching"
	"github.com/adi6859/travel-swipe-backend/internal/modules/notify"
	"github.com/adi6859/travel-swipe-backend/internal/platform/database"
	"github.com/adi6859/travel-swipe-backend/internal/platform/pagecursor"
	"github.com/adi6859/travel-swipe-backend/pkg/clock"
	apperrors "github.com/adi6859/travel-swipe-backend/pkg/errors"
	"github.com/adi6859/travel-swipe-backend/pkg/require"
)

// TripCards loads visible trip cards by ID.
type TripCards interface {
	CardsByIDs(ctx context.Context, ids []uuid.UUID, now time.Time) ([]catalog.TripCard, error)
}

// CompatReader scores two travellers for the match screen.
type CompatReader interface {
	Compatibility(ctx context.Context, viewer, target uuid.UUID) (matching.Compatibility, error)
}

type Service struct {
	repo   *Repository
	trips  TripCards
	compat CompatReader
	tx     database.TxRunner
	clock  clock.Clock
}

func NewService(repo *Repository, trips TripCards, compat CompatReader, tx database.TxRunner, clk clock.Clock) *Service {
	require.AllNotNil("social service", map[string]any{"repo": repo, "trips": trips, "compat": compat, "tx": tx, "clock": clk})
	return &Service{repo: repo, trips: trips, compat: compat, tx: tx, clock: clk}
}

var _ matching.RelationReader = (*Service)(nil)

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

// connectionCapsOK reports whether both users can take one more connection.
func (s *Service) connectionCapsOK(ctx context.Context, a, b uuid.UUID) error {
	for _, id := range []uuid.UUID{a, b} {
		n, err := s.repo.countConnections(ctx, id)
		if err != nil {
			return err
		}
		if n >= maxConnections {
			return errConnectionsCap
		}
	}
	return nil
}

// Send waves target. When target has a live wave to the caller, it completes
// the match instead. A repeat while the caller's own wave is live returns it.
func (s *Service) Send(ctx context.Context, caller, target uuid.UUID, tripID *uuid.UUID, note *string) (SendResult, error) {
	if target == caller {
		return SendResult{}, invalidField("user_id", "cannot wave yourself")
	}
	if note != nil && *note == "" {
		note = nil
	}
	if note != nil && utf8.RuneCountInString(*note) > maxNoteLen {
		return SendResult{}, invalidField("note", "must be at most 140 characters")
	}
	var res SendResult
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		now := s.clock.Now()
		if err := s.repo.lockPair(ctx, caller, target); err != nil {
			return err
		}
		ok, err := s.repo.available(ctx, caller, target)
		if err != nil {
			return err
		}
		if !ok {
			return errUserNotFound
		}
		if tripID != nil {
			if ok, err = s.repo.tripPublished(ctx, *tripID, now); err != nil {
				return err
			}
			if !ok {
				return errBadTrip
			}
		}
		if ok, err = s.repo.connected(ctx, caller, target); err != nil {
			return err
		}
		if ok {
			return errConnected
		}
		if err := s.repo.expireStale(ctx, caller, target, now); err != nil {
			return err
		}

		own, found, err := s.repo.liveWave(ctx, caller, target, now)
		if err != nil {
			return err
		}
		if found {
			res = SendResult{Status: StatusPending, Wave: own}
			return nil
		}
		reverse, found, err := s.repo.liveWave(ctx, target, caller, now)
		if err != nil {
			return err
		}
		if found {
			return s.match(ctx, &res, reverse, tripID, now)
		}

		if err := s.checkLimits(ctx, caller, target, now); err != nil {
			return err
		}
		w := Wave{
			ID: uuid.Must(uuid.NewV7()), SenderID: caller, RecipientID: target, TripID: tripID, Note: note,
			Status: StatusPending, CreatedAt: now, ExpiresAt: now.Add(waveTTL),
		}
		if err := s.repo.insertWave(ctx, w); err != nil {
			return err
		}
		res = SendResult{Status: StatusPending, Created: true, Wave: w}
		return s.repo.notify(ctx, notify.Event{
			Type: notify.TypeWaveReceived, ActorID: caller, Recipients: []uuid.UUID{target},
			Subject: notify.Subject{Type: notify.SubjectWave, ID: w.ID}, At: now,
		})
	})
	if err != nil {
		return SendResult{}, mapErr(err, "send wave")
	}
	if res.Status == StatusMatched {
		c, err := s.compat.Compatibility(ctx, caller, target)
		if err != nil && !stdErrors.Is(err, matching.ErrNotFound) {
			return SendResult{}, apperrors.Internal("score match", err)
		}
		if err == nil {
			res.Compatibility = &c
		}
	}
	return res, nil
}

// match turns the target's live wave into a connection with the caller.
func (s *Service) match(ctx context.Context, res *SendResult, reverse Wave, tripID *uuid.UUID, now time.Time) error {
	if err := s.connectionCapsOK(ctx, reverse.SenderID, reverse.RecipientID); err != nil {
		return err
	}
	if err := s.repo.setStatus(ctx, reverse.ID, StatusMatched, &now); err != nil {
		return err
	}
	trip := reverse.TripID
	if trip == nil {
		trip = tripID
	}
	if err := s.repo.insertConnection(ctx, reverse.SenderID, reverse.RecipientID, trip, now); err != nil {
		return err
	}
	reverse.Status, reverse.RespondedAt = StatusMatched, &now
	*res = SendResult{Status: StatusMatched, Wave: reverse, Connection: &Connection{UserID: reverse.SenderID, TripID: trip, ConnectedAt: now}}
	return s.notifyConnected(ctx, reverse.RecipientID, reverse.SenderID, now)
}

// notifyConnected tells the other user that actor completed their connection;
// the actor saw it in the response.
func (s *Service) notifyConnected(ctx context.Context, actor, other uuid.UUID, now time.Time) error {
	return s.repo.notify(ctx, notify.Event{
		Type: notify.TypeConnectionCreated, ActorID: actor, Recipients: []uuid.UUID{other, actor},
		Subject: notify.Subject{Type: notify.SubjectUser, ID: actor}, At: now,
	})
}

// checkLimits enforces the re-wave cooldown and the sending quotas.
func (s *Service) checkLimits(ctx context.Context, caller, target uuid.UUID, now time.Time) error {
	cooling, err := s.repo.inCooldown(ctx, caller, target, now.Add(-rewaveCooldown))
	if err != nil || cooling {
		return limitErr(err, cooling)
	}
	day, err := s.repo.countSentSince(ctx, caller, now.Add(-quotaWindow))
	if err != nil || day >= wavesPerDay {
		return limitErr(err, day >= wavesPerDay)
	}
	toTarget, err := s.repo.countSentToSince(ctx, caller, target, now.Add(-recipientWindow))
	if err != nil || toTarget >= wavesPerRecipient {
		return limitErr(err, toTarget >= wavesPerRecipient)
	}
	pending, err := s.repo.countPendingSent(ctx, caller, now)
	if err != nil || pending >= maxPendingSent {
		return limitErr(err, pending >= maxPendingSent)
	}
	return nil
}

func limitErr(err error, limited bool) error {
	if err != nil {
		return err
	}
	if limited {
		return errLimited
	}
	return nil
}

func mapErr(err error, op string) error {
	switch {
	case stdErrors.Is(err, errUserNotFound):
		return apperrors.NotFound("user not found")
	case stdErrors.Is(err, ErrWaveNotFound):
		return apperrors.NotFound("wave not found")
	case stdErrors.Is(err, errBadTrip):
		return invalidField("trip_id", "is not a published trip")
	case stdErrors.Is(err, errConnected):
		return apperrors.Conflict("you are already connected")
	case stdErrors.Is(err, errNotPending):
		return apperrors.Conflict("wave is no longer pending")
	case stdErrors.Is(err, errConnectionsCap):
		return apperrors.Conflict("connection limit reached")
	case stdErrors.Is(err, errLimited):
		return apperrors.TooManyRequests("wave limit reached; try again later")
	}
	return apperrors.Internal(op, err)
}

// lockedWave loads a wave the caller received (asRecipient) or sent, under
// the pair lock. Anyone else gets ErrWaveNotFound.
func (s *Service) lockedWave(ctx context.Context, caller, waveID uuid.UUID, asRecipient bool) (Wave, error) {
	w, err := s.repo.waveByID(ctx, waveID, false)
	if err != nil {
		return Wave{}, err
	}
	owner := w.SenderID
	if asRecipient {
		owner = w.RecipientID
	}
	if owner != caller {
		return Wave{}, ErrWaveNotFound
	}
	if err := s.repo.lockPair(ctx, w.SenderID, w.RecipientID); err != nil {
		return Wave{}, err
	}
	return s.repo.waveByID(ctx, waveID, true)
}

// Accept accepts a pending wave to the caller and connects the pair.
func (s *Service) Accept(ctx context.Context, caller, waveID uuid.UUID) (Connection, error) {
	var out Connection
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		now := s.clock.Now()
		w, err := s.lockedWave(ctx, caller, waveID, true)
		if err != nil {
			return err
		}
		ok, err := s.repo.available(ctx, caller, w.SenderID)
		if err != nil {
			return err
		}
		if !ok {
			return ErrWaveNotFound
		}
		if w.Status != StatusPending || !now.Before(w.ExpiresAt) {
			return errNotPending
		}
		if err := s.connectionCapsOK(ctx, w.SenderID, w.RecipientID); err != nil {
			return err
		}
		if err := s.repo.setStatus(ctx, w.ID, StatusMatched, &now); err != nil {
			return err
		}
		if err := s.repo.insertConnection(ctx, w.SenderID, w.RecipientID, w.TripID, now); err != nil {
			return err
		}
		out = Connection{UserID: w.SenderID, TripID: w.TripID, ConnectedAt: now}
		return s.notifyConnected(ctx, caller, w.SenderID, now)
	})
	if err != nil {
		return Connection{}, mapErr(err, "accept wave")
	}
	return out, nil
}

// Decline privately declines a pending wave to the caller.
func (s *Service) Decline(ctx context.Context, caller, waveID uuid.UUID) error {
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		now := s.clock.Now()
		w, err := s.lockedWave(ctx, caller, waveID, true)
		if err != nil {
			return err
		}
		switch {
		case w.Status == StatusDeclined:
			return nil
		case w.Status == StatusPending && now.Before(w.ExpiresAt):
			return s.repo.setStatus(ctx, w.ID, StatusDeclined, &now)
		}
		return errNotPending
	})
	if err != nil {
		return mapErr(err, "decline wave")
	}
	return nil
}

// Cancel withdraws a wave the caller sent and still sees as pending.
func (s *Service) Cancel(ctx context.Context, caller, waveID uuid.UUID) error {
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		now := s.clock.Now()
		w, err := s.lockedWave(ctx, caller, waveID, false)
		if err != nil {
			return err
		}
		if !w.live(now) {
			return nil
		}
		return s.repo.setStatus(ctx, w.ID, StatusCancelled, nil)
	})
	if err != nil {
		return mapErr(err, "cancel wave")
	}
	return nil
}

// Waves lists the caller's received or sent waves.
func (s *Service) Waves(ctx context.Context, caller uuid.UUID, kind string, limit int, cursor string) (WavePage, error) {
	limit, err := pageLimit(limit)
	if err != nil {
		return WavePage{}, err
	}
	scope := pagecursor.Scope("waves", kind, caller.String())
	var pos wavePos
	ok, err := pagecursor.Decode(cursor, scope, &pos)
	if err != nil {
		return WavePage{}, invalidField("cursor", "is invalid")
	}
	var after *wavePos
	if ok {
		after = &pos
	}
	now := s.clock.Now()
	rows, err := s.repo.listWaves(ctx, caller, kind, now, now.Add(-sentListWindow), after, limit+1)
	if err != nil {
		return WavePage{}, apperrors.Internal("list waves", err)
	}
	var page WavePage
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[limit-1]
		page.NextCursor = pagecursor.Encode(scope, wavePos{At: last.Wave.CreatedAt.UnixMicro(), ID: last.Wave.ID})
	}
	page.Items = make([]ListedWave, len(rows))
	for i, r := range rows {
		status := StatusPending
		if kind == ListSent {
			status = r.Wave.SenderStatus(now)
		}
		page.Items[i] = ListedWave{Wave: r.Wave, Status: status, Other: r.Traveller}
	}
	return page, nil
}

// TripCards returns visible cards for the trips referenced by waves.
func (s *Service) TripCards(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]catalog.TripCard, error) {
	out := map[uuid.UUID]catalog.TripCard{}
	if len(ids) == 0 {
		return out, nil
	}
	cards, err := s.trips.CardsByIDs(ctx, ids, s.clock.Now())
	if err != nil {
		return nil, apperrors.Internal("load trip cards", err)
	}
	for _, c := range cards {
		out[c.ID] = c
	}
	return out, nil
}

// Connections lists the caller's connections, optionally filtered by a
// display-name substring.
func (s *Service) Connections(ctx context.Context, caller uuid.UUID, q string, limit int, cursor string) (ConnectionPage, error) {
	limit, err := pageLimit(limit)
	if err != nil {
		return ConnectionPage{}, err
	}
	q = strings.ToLower(strings.TrimSpace(q))
	if utf8.RuneCountInString(q) > maxQueryLen {
		return ConnectionPage{}, invalidField("q", "must be at most 100 characters")
	}
	scope := pagecursor.Scope("connections", caller.String(), q)
	var pos connectionPos
	ok, err := pagecursor.Decode(cursor, scope, &pos)
	if err != nil {
		return ConnectionPage{}, invalidField("cursor", "is invalid")
	}
	var after *connectionPos
	if ok {
		after = &pos
	}
	rows, err := s.repo.listConnections(ctx, caller, q, after, limit+1)
	if err != nil {
		return ConnectionPage{}, apperrors.Internal("list connections", err)
	}
	var page ConnectionPage
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[limit-1]
		page.NextCursor = pagecursor.Encode(scope, connectionPos{At: last.ConnectedAt.UnixMicro(), ID: last.Connection.UserID})
	}
	page.Items = make([]ListedConnection, len(rows))
	for i, r := range rows {
		page.Items[i] = ListedConnection{Connection: r.Connection, Other: r.Traveller}
	}
	return page, nil
}

// RemoveConnection ends the connection between caller and other, if any.
func (s *Service) RemoveConnection(ctx context.Context, caller, other uuid.UUID) error {
	if caller == other {
		return nil
	}
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		if err := s.repo.lockPair(ctx, caller, other); err != nil {
			return err
		}
		return s.repo.deleteConnection(ctx, caller, other)
	})
	if err != nil {
		return apperrors.Internal("remove connection", err)
	}
	return nil
}

// Relation implements matching.RelationReader.
func (s *Service) Relation(ctx context.Context, viewer, target uuid.UUID) (matching.Relation, error) {
	status, err := s.repo.connectionStatus(ctx, viewer, target, s.clock.Now())
	if err != nil {
		return matching.Relation{}, err
	}
	n, err := s.repo.mutualConnections(ctx, viewer, target)
	if err != nil {
		return matching.Relation{}, err
	}
	return matching.Relation{ConnectionStatus: status, MutualConnections: n}, nil
}

// OnBlock implements safety.BlockHook: it cancels waves between the pair in
// both directions and ends their connection. It runs in the block
// transaction.
func (s *Service) OnBlock(ctx context.Context, blocker, blocked uuid.UUID, at time.Time) error {
	if err := s.repo.lockPair(ctx, blocker, blocked); err != nil {
		return err
	}
	if err := s.repo.cancelPair(ctx, blocker, blocked, at); err != nil {
		return err
	}
	return s.repo.deleteConnection(ctx, blocker, blocked)
}

// Sweep persists expiry of overdue pending waves in batches. It returns 0
// without work when another instance holds the sweeper lock.
func (s *Service) Sweep(ctx context.Context) (int, error) {
	total := 0
	for {
		n := 0
		err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
			ok, err := s.repo.tryLockSweeper(ctx)
			if err != nil || !ok {
				return err
			}
			n, err = s.repo.expireBatch(ctx, s.clock.Now(), sweepBatch)
			return err
		})
		if err != nil {
			return total, err
		}
		total += n
		if n < sweepBatch {
			return total, nil
		}
	}
}
