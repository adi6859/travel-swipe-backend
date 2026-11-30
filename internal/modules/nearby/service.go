package nearby

import (
	"context"

	"github.com/google/uuid"

	"github.com/adi6859/travel-swipe-backend/internal/modules/matching"
	"github.com/adi6859/travel-swipe-backend/internal/platform/database"
	"github.com/adi6859/travel-swipe-backend/pkg/clock"
	apperrors "github.com/adi6859/travel-swipe-backend/pkg/errors"
	"github.com/adi6859/travel-swipe-backend/pkg/require"
)

// TravellerReader loads traveller profiles; the matching repository implements it.
type TravellerReader interface {
	Travellers(ctx context.Context, ids []uuid.UUID) ([]matching.Traveller, error)
}

type Service struct {
	repo       *Repository
	travellers TravellerReader
	pins       *Pinner
	tx         database.TxRunner
	clock      clock.Clock
}

func NewService(repo *Repository, travellers TravellerReader, pins *Pinner, tx database.TxRunner, clk clock.Clock) *Service {
	require.AllNotNil("nearby service", map[string]any{"repo": repo, "travellers": travellers, "pins": pins, "tx": tx, "clock": clk})
	return &Service{repo: repo, travellers: travellers, pins: pins, tx: tx, clock: clk}
}

func invalidField(field, msg string) error {
	return apperrors.InvalidFields("request validation failed", map[string]string{field: msg})
}

func conflictReason(msg, reason string) error {
	return apperrors.New(apperrors.CodeConflict, msg, apperrors.WithSafeMessage(),
		apperrors.WithDetails(map[string]string{"reason": reason}))
}

// UpdateLocation stores only the H3 cell containing the point. Validation
// errors name the field and never echo the coordinates.
func (s *Service) UpdateLocation(ctx context.Context, userID uuid.UUID, lat, lng *float64) error {
	fields := map[string]string{}
	switch {
	case lat == nil:
		fields["latitude"] = "is required"
	case *lat < -90 || *lat > 90:
		fields["latitude"] = "must be between -90 and 90"
	}
	switch {
	case lng == nil:
		fields["longitude"] = "is required"
	case *lng < -180 || *lng > 180:
		fields["longitude"] = "must be between -180 and 180"
	}
	if len(fields) > 0 {
		return apperrors.InvalidFields("request validation failed", fields)
	}
	cell, err := toCell(*lat, *lng)
	if err != nil {
		return apperrors.Internal("could not resolve location cell", err)
	}
	now := s.clock.Now()
	if _, err := s.repo.saveLocation(ctx, userID, cell, now, now.Add(-sameCellSkip)); err != nil {
		return apperrors.Internal("could not save location", err)
	}
	return nil
}

func (s *Service) ClearLocation(ctx context.Context, userID uuid.UUID) error {
	if err := s.repo.deleteLocation(ctx, userID); err != nil {
		return apperrors.Internal("could not clear location", err)
	}
	return nil
}

func (s *Service) Settings(ctx context.Context, userID uuid.UUID) (Settings, error) {
	st, err := s.repo.settings(ctx, userID)
	if err != nil {
		return Settings{}, apperrors.Internal("could not load nearby settings", err)
	}
	return st, nil
}

// UpdateSettings merges upd into the caller's settings. Becoming discoverable
// requires a complete profile.
func (s *Service) UpdateSettings(ctx context.Context, userID uuid.UUID, upd SettingsUpdate) (Settings, error) {
	fields := map[string]string{}
	notNull := func(name string, set, null bool) {
		if set && null {
			fields[name] = "must not be null"
		}
	}
	notNull("discoverable", upd.Discoverable.Set, upd.Discoverable.Null)
	notNull("distance_visibility", upd.DistanceVisibility.Set, upd.DistanceVisibility.Null)
	notNull("show_interests", upd.ShowInterests.Set, upd.ShowInterests.Null)
	notNull("show_common_trips", upd.ShowCommonTrips.Set, upd.ShowCommonTrips.Null)
	if v := upd.DistanceVisibility; v.Set && !v.Null {
		if _, ok := reachKm[v.Value]; !ok {
			fields["distance_visibility"] = "must be one of nearby_only, within_5km, within_10km, hidden"
		}
	}
	if len(fields) > 0 {
		return Settings{}, apperrors.InvalidFields("request validation failed", fields)
	}

	var out Settings
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		if err := s.repo.lockSettings(ctx, userID); err != nil {
			return err
		}
		st, err := s.repo.settings(ctx, userID)
		if err != nil {
			return err
		}
		if upd.Discoverable.Set {
			if upd.Discoverable.Value && !st.Discoverable {
				complete, err := s.repo.profileComplete(ctx, userID)
				if err != nil {
					return err
				}
				if !complete {
					return errProfileIncomplete
				}
			}
			st.Discoverable = upd.Discoverable.Value
		}
		if upd.DistanceVisibility.Set {
			st.DistanceVisibility = upd.DistanceVisibility.Value
		}
		if upd.ShowInterests.Set {
			st.ShowInterests = upd.ShowInterests.Value
		}
		if upd.ShowCommonTrips.Set {
			st.ShowCommonTrips = upd.ShowCommonTrips.Value
		}
		out = st
		return s.repo.saveSettings(ctx, userID, st, s.clock.Now())
	})
	switch {
	case err == errProfileIncomplete:
		return Settings{}, conflictReason("complete your profile to become discoverable", ReasonProfileIncomplete)
	case err != nil:
		return Settings{}, apperrors.Internal("could not save nearby settings", err)
	}
	return out, nil
}

// Sweep deletes locations older than the retention period. Only one instance
// sweeps at a time; the others skip.
func (s *Service) Sweep(ctx context.Context) (int, error) {
	total := 0
	for {
		n := 0
		err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
			ok, err := s.repo.tryLockSweeper(ctx)
			if err != nil || !ok {
				return err
			}
			n, err = s.repo.deleteStaleBatch(ctx, s.clock.Now().Add(-locationRetention), sweepBatch)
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
