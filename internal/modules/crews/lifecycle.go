package crews

import (
	"context"
	stdErrors "errors"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/adi6859/travel-swipe-backend/internal/modules/plans"
)

// Swept counts what one sweep changed.
type Swept struct {
	Archived int
	Expired  int
}

// Sweep archives finished crews and persists request and invite expiry, in
// batches. Only one instance sweeps at a time; the others skip.
func (s *Service) Sweep(ctx context.Context) (Swept, error) {
	var out Swept
	var err error
	if out.Archived, err = s.sweepBatches(ctx, func(ctx context.Context, now time.Time) (int, error) {
		return s.repo.archiveBatch(ctx, plans.Today(now), now, sweepBatch)
	}); err != nil {
		return out, err
	}
	out.Expired, err = s.sweepBatches(ctx, func(ctx context.Context, now time.Time) (int, error) {
		return s.repo.expireBatch(ctx, now, sweepBatch)
	})
	return out, err
}

// sweepBatches runs batch in its own transaction under the sweeper lock
// until a batch comes back short. A batch may cover several tables, so a
// full one costs at most one extra empty round.
func (s *Service) sweepBatches(ctx context.Context, batch func(context.Context, time.Time) (int, error)) (int, error) {
	total := 0
	for {
		n := 0
		err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
			ok, err := s.repo.tryLockSweeper(ctx)
			if err != nil || !ok {
				return err
			}
			n, err = batch(ctx, s.clock.Now())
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

// RunSweeper sweeps now and then every interval until ctx is cancelled.
// Reads never depend on it: overdue requests and invites already read as
// expired, and archiving only stops changes to finished crews.
func (s *Service) RunSweeper(ctx context.Context, every time.Duration, log *slog.Logger) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		n, err := s.Sweep(ctx)
		switch {
		case err != nil && ctx.Err() == nil:
			log.WarnContext(ctx, "crew sweep failed", "error", err)
		case n.Archived > 0 || n.Expired > 0:
			log.InfoContext(ctx, "swept crews", "archived", n.Archived, "expired", n.Expired)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// ReportTarget implements safety.TargetResolver: a crew the reporter can see
// is attributed to the owner on its roster.
func (s *Service) ReportTarget(ctx context.Context, reporter, crewID uuid.UUID) (uuid.UUID, bool, error) {
	if _, err := s.repo.crew(ctx, crewID); err != nil {
		if stdErrors.Is(err, ErrCrewNotFound) {
			return uuid.Nil, false, nil
		}
		return uuid.Nil, false, err
	}
	role, err := s.repo.role(ctx, reporter, crewID)
	if err != nil {
		return uuid.Nil, false, err
	}
	if role == "" {
		now := s.clock.Now()
		ok, err := s.repo.viewable(ctx, reporter, crewID, plans.Today(now), now)
		if err != nil || !ok {
			return uuid.Nil, false, err
		}
	}
	return s.repo.ownerID(ctx, crewID)
}
