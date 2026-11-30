package discovery

import (
	"context"
	"database/sql"
	"encoding/json"
	stdErrors "errors"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	"github.com/adi6859/travel-swipe-backend/internal/modules/catalog"
	"github.com/adi6859/travel-swipe-backend/internal/platform/database"
)

// Repository is the PostgreSQL store for swipes and saved trips. Methods join
// the caller's transaction when one is present in ctx; the mutating ones must
// run inside one.
type Repository struct {
	db *sqlx.DB
}

func NewRepository(db *sqlx.DB) *Repository {
	return &Repository{db: db}
}

// tripStatus returns the status of a trip that is viewable (published or
// expired, rights current), or ErrTripNotFound.
func (r *Repository) tripStatus(ctx context.Context, tripID uuid.UUID, now time.Time) (string, error) {
	var status string
	err := database.Conn(ctx, r.db).GetContext(ctx, &status,
		`SELECT status FROM trips t WHERE id = $1 AND status IN ('published', 'expired') AND `+catalog.RightsGate("$2"),
		tripID, now)
	if stdErrors.Is(err, sql.ErrNoRows) {
		return "", ErrTripNotFound
	}
	return status, err
}

// lockSaved serialises a user's saving operations so the cap check holds.
func (r *Repository) lockSaved(ctx context.Context, userID uuid.UUID) error {
	_, err := database.Conn(ctx, r.db).ExecContext(ctx,
		`SELECT pg_advisory_xact_lock(hashtext('saved:' || $1::text))`, userID)
	return err
}

// ensureSaved saves the trip unless it already is, enforcing the cap. The
// original saved_at is kept on repeats.
func (r *Repository) ensureSaved(ctx context.Context, userID, tripID uuid.UUID, at time.Time) error {
	conn := database.Conn(ctx, r.db)
	var already bool
	if err := conn.GetContext(ctx, &already,
		`SELECT EXISTS (SELECT 1 FROM saved_trips WHERE user_id = $1 AND trip_id = $2)`, userID, tripID); err != nil {
		return err
	}
	if already {
		return nil
	}
	var count int
	if err := conn.GetContext(ctx, &count, `SELECT count(*) FROM saved_trips WHERE user_id = $1`, userID); err != nil {
		return err
	}
	if count >= maxSavedTrips {
		return ErrSavedCapFull
	}
	_, err := conn.ExecContext(ctx,
		`INSERT INTO saved_trips (user_id, trip_id, saved_at) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, userID, tripID, at)
	return err
}

// Swipe records action as the user's current swipe on the trip and applies
// its saved-trips side effect.
func (r *Repository) Swipe(ctx context.Context, userID, tripID uuid.UUID, action Action, now time.Time) error {
	status, err := r.tripStatus(ctx, tripID, now)
	if err != nil {
		return err
	}
	conn := database.Conn(ctx, r.db)
	if action.saves() {
		if status != "published" {
			return ErrTripExpired
		}
		if err := r.lockSaved(ctx, userID); err != nil {
			return err
		}
		if err := r.ensureSaved(ctx, userID, tripID, now); err != nil {
			return err
		}
	} else if _, err := conn.ExecContext(ctx,
		`DELETE FROM saved_trips WHERE user_id = $1 AND trip_id = $2`, userID, tripID); err != nil {
		return err
	}
	// A repeated maybe/interested keeps its time; a skip always restarts the
	// 30-day cooldown.
	_, err = conn.ExecContext(ctx, `
		INSERT INTO trip_swipes (user_id, trip_id, action, swiped_at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (user_id, trip_id) DO UPDATE SET
		    action = EXCLUDED.action,
		    swiped_at = CASE WHEN EXCLUDED.action = 'skip' OR trip_swipes.action <> EXCLUDED.action
		                     THEN EXCLUDED.swiped_at ELSE trip_swipes.swiped_at END`,
		userID, tripID, string(action), now)
	return err
}

// Save adds a published trip to saved trips without recording a swipe.
func (r *Repository) Save(ctx context.Context, userID, tripID uuid.UUID, now time.Time) error {
	status, err := r.tripStatus(ctx, tripID, now)
	if err != nil {
		return err
	}
	if status != "published" {
		return ErrTripExpired
	}
	if err := r.lockSaved(ctx, userID); err != nil {
		return err
	}
	return r.ensureSaved(ctx, userID, tripID, now)
}

// Unsave removes the trip from saved trips and clears a maybe/interested
// swipe so the trip may return to the feed.
func (r *Repository) Unsave(ctx context.Context, userID, tripID uuid.UUID) error {
	conn := database.Conn(ctx, r.db)
	if _, err := conn.ExecContext(ctx, `DELETE FROM saved_trips WHERE user_id = $1 AND trip_id = $2`, userID, tripID); err != nil {
		return err
	}
	_, err := conn.ExecContext(ctx,
		`DELETE FROM trip_swipes WHERE user_id = $1 AND trip_id = $2 AND action IN ('maybe', 'interested')`, userID, tripID)
	return err
}

// ListSaved returns up to limit saved trips after pos that are still viewable
// (published or expired with current rights), newest saved first.
func (r *Repository) ListSaved(ctx context.Context, userID uuid.UUID, now time.Time, pos *savedPosition, limit int) ([]savedRow, error) {
	keyset, args := "TRUE", []any{userID, now, limit}
	if pos != nil {
		keyset = `(st.saved_at, st.trip_id) < ($4, $5)`
		args = append(args, pos.SavedAt, pos.ID)
	}
	out := []savedRow{}
	err := database.Conn(ctx, r.db).SelectContext(ctx, &out, `
		SELECT st.trip_id, st.saved_at,
		       EXISTS (SELECT 1 FROM trip_swipes sw WHERE sw.user_id = st.user_id AND sw.trip_id = st.trip_id
		               AND sw.action = 'interested') AS interested
		FROM saved_trips st
		JOIN trips t ON t.id = st.trip_id
		WHERE st.user_id = $1 AND t.status IN ('published', 'expired') AND `+catalog.RightsGate("$2")+` AND `+keyset+`
		ORDER BY st.saved_at DESC, st.trip_id DESC
		LIMIT $3`, args...)
	return out, err
}

// PositiveSwipes returns the user's most recent maybe/interested trips since
// since, for Travel DNA.
func (r *Repository) PositiveSwipes(ctx context.Context, userID uuid.UUID, since time.Time, limit int) ([]positiveSwipe, error) {
	out := []positiveSwipe{}
	err := database.Conn(ctx, r.db).SelectContext(ctx, &out, `
		SELECT COALESCE((SELECT json_agg(ti.interest_slug) FROM trip_interests ti WHERE ti.trip_id = s.trip_id), '[]'::json) AS interests,
		       (SELECT min(d.price_paise) FROM trip_departures d WHERE d.trip_id = s.trip_id AND d.removed_at IS NULL)
		           / t.duration_days AS min_price_per_day
		FROM trip_swipes s
		JOIN trips t ON t.id = s.trip_id
		WHERE s.user_id = $1 AND s.action IN ('maybe', 'interested') AND s.swiped_at >= $2
		ORDER BY s.swiped_at DESC
		LIMIT $3`, userID, since, limit)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Interests = []string{}
		if err := json.Unmarshal(out[i].InterestsJSON, &out[i].Interests); err != nil {
			return nil, err
		}
	}
	return out, nil
}
