package nearby

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	"github.com/adi6859/travel-swipe-backend/internal/modules/plans"
	"github.com/adi6859/travel-swipe-backend/internal/modules/safety"
	"github.com/adi6859/travel-swipe-backend/internal/platform/database"
)

type Repository struct {
	db *sqlx.DB
}

func NewRepository(db *sqlx.DB) *Repository {
	return &Repository{db: db}
}

// saveLocation stores cell for the user unless the stored cell is the same
// and was written after skipBefore. It reports whether a row was written.
func (r *Repository) saveLocation(ctx context.Context, userID uuid.UUID, cell int64, now, skipBefore time.Time) (bool, error) {
	res, err := database.Conn(ctx, r.db).ExecContext(ctx, `
		INSERT INTO user_locations (user_id, h3_cell, updated_at) VALUES ($1, $2, $3)
		ON CONFLICT (user_id) DO UPDATE SET h3_cell = EXCLUDED.h3_cell, updated_at = EXCLUDED.updated_at
		WHERE user_locations.h3_cell <> EXCLUDED.h3_cell OR user_locations.updated_at <= $4`,
		userID, cell, now, skipBefore)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (r *Repository) deleteLocation(ctx context.Context, userID uuid.UUID) error {
	_, err := database.Conn(ctx, r.db).ExecContext(ctx, `DELETE FROM user_locations WHERE user_id = $1`, userID)
	return err
}

func (r *Repository) settings(ctx context.Context, userID uuid.UUID) (Settings, error) {
	s := DefaultSettings()
	err := database.Conn(ctx, r.db).GetContext(ctx, &s, `
		SELECT discoverable, distance_visibility, show_interests, show_common_trips
		FROM nearby_settings WHERE user_id = $1`, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultSettings(), nil
	}
	return s, err
}

// lockSettings serialises settings updates for one user within a transaction.
func (r *Repository) lockSettings(ctx context.Context, userID uuid.UUID) error {
	_, err := database.Conn(ctx, r.db).ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('nearby:' || $1::text))`, userID)
	return err
}

func (r *Repository) saveSettings(ctx context.Context, userID uuid.UUID, s Settings, now time.Time) error {
	_, err := database.Conn(ctx, r.db).ExecContext(ctx, `
		INSERT INTO nearby_settings (user_id, discoverable, distance_visibility, show_interests, show_common_trips, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (user_id) DO UPDATE SET
			discoverable = EXCLUDED.discoverable, distance_visibility = EXCLUDED.distance_visibility,
			show_interests = EXCLUDED.show_interests, show_common_trips = EXCLUDED.show_common_trips,
			updated_at = EXCLUDED.updated_at`,
		userID, s.Discoverable, s.DistanceVisibility, s.ShowInterests, s.ShowCommonTrips, now)
	return err
}

func (r *Repository) profileComplete(ctx context.Context, userID uuid.UUID) (bool, error) {
	var ok bool
	err := database.Conn(ctx, r.db).GetContext(ctx, &ok, `
		SELECT EXISTS (SELECT 1 FROM user_profiles WHERE user_id = $1 AND display_name <> '' AND date_of_birth IS NOT NULL)`, userID)
	return ok, err
}

// location returns the user's stored cell and when it was reported.
func (r *Repository) location(ctx context.Context, userID uuid.UUID) (int64, time.Time, bool, error) {
	var row struct {
		Cell      int64     `db:"h3_cell"`
		UpdatedAt time.Time `db:"updated_at"`
	}
	err := database.Conn(ctx, r.db).GetContext(ctx, &row, `SELECT h3_cell, updated_at FROM user_locations WHERE user_id = $1`, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, time.Time{}, false, nil
	}
	return row.Cell, row.UpdatedAt, err == nil, err
}

func (r *Repository) interestExists(ctx context.Context, slug string) (bool, error) {
	var ok bool
	err := database.Conn(ctx, r.db).GetContext(ctx, &ok, `SELECT EXISTS (SELECT 1 FROM interests WHERE slug = $1)`, slug)
	return ok, err
}

// visiblePlansOf selects (trip_id, start_date, end_date) of the visible plans
// of the user bound to userExpr.
func visiblePlansOf(userExpr string) string {
	return `SELECT p.trip_id, ` + plans.EffectiveDatesSQL + ` FROM trip_plans p WHERE p.visible AND p.user_id = ` + userExpr
}

// candidates returns discoverable, eligible users other than viewer whose
// fresh location is in cells. Distance and reach are applied by the caller.
func (r *Repository) candidates(ctx context.Context, viewer uuid.UUID, cells []int64, now, freshSince time.Time, today string, f candidateFilter) ([]candidate, error) {
	args := []any{viewer, now, cells, freshSince}
	arg := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}
	where := ""
	if f.Interest != "" {
		where += ` AND s.show_interests AND EXISTS (
			SELECT 1 FROM travel_profile_interests tpi WHERE tpi.user_id = u.id AND tpi.interest_slug = ` + arg(f.Interest) + `)`
	}
	if f.SameTrips || f.TripID != nil {
		day := arg(today)
		trip := `x.trip_id IN (SELECT y.trip_id FROM (` + visiblePlansOf("$1") + `) y WHERE y.end_date >= ` + day + `::date)`
		if f.TripID != nil {
			trip = `x.trip_id = ` + arg(*f.TripID)
		}
		where += ` AND s.show_common_trips AND EXISTS (
			SELECT 1 FROM (` + visiblePlansOf("u.id") + `) x WHERE x.end_date >= ` + day + `::date AND ` + trip + `)`
	}
	rows := []candidate{}
	err := database.Conn(ctx, r.db).SelectContext(ctx, &rows, `
		SELECT l.user_id, l.h3_cell, s.distance_visibility, s.show_interests, s.show_common_trips
		FROM user_locations l
		JOIN nearby_settings s ON s.user_id = l.user_id
		JOIN users u ON u.id = l.user_id
		JOIN user_profiles up ON up.user_id = u.id
		WHERE l.h3_cell = ANY($3) AND l.updated_at > $4 AND s.discoverable
		  AND u.status = 'active' AND u.deleted_at IS NULL AND u.id <> $1
		  AND up.display_name <> '' AND up.date_of_birth IS NOT NULL
		  AND `+safety.NotBlockedSQL("$1", "u.id")+`
		  AND NOT `+safety.MatchingPausedSQL("u.id", "$2")+where+`
		ORDER BY l.updated_at DESC
		LIMIT `+strconv.Itoa(maxCandidates), args...)
	return rows, err
}

// commonTrips lists, for each of others, the trips both they and viewer
// visibly plan and that have not ended.
func (r *Repository) commonTrips(ctx context.Context, viewer uuid.UUID, others []uuid.UUID, today string) ([]CommonTrip, error) {
	rows := []CommonTrip{}
	if len(others) == 0 {
		return rows, nil
	}
	keys := make([]string, len(others))
	for i, id := range others {
		keys[i] = id.String()
	}
	err := database.Conn(ctx, r.db).SelectContext(ctx, &rows, `
		SELECT x.user_id, x.trip_id, t.title, t.destination
		FROM (SELECT p.user_id, p.trip_id, `+plans.EffectiveDatesSQL+` FROM trip_plans p
		      WHERE p.visible AND p.user_id = ANY($2::uuid[])) x
		JOIN trips t ON t.id = x.trip_id
		WHERE x.end_date >= $3::date
		  AND x.trip_id IN (SELECT y.trip_id FROM (`+visiblePlansOf("$1")+`) y WHERE y.end_date >= $3::date)
		ORDER BY x.user_id, x.start_date, x.trip_id`, viewer, keys, today)
	return rows, err
}

func (r *Repository) tryLockSweeper(ctx context.Context) (bool, error) {
	var ok bool
	err := database.Conn(ctx, r.db).GetContext(ctx, &ok, `SELECT pg_try_advisory_xact_lock(hashtext($1))`, sweeperLockKey)
	return ok, err
}

// deleteStaleBatch deletes up to limit locations last updated before cutoff.
func (r *Repository) deleteStaleBatch(ctx context.Context, cutoff time.Time, limit int) (int, error) {
	res, err := database.Conn(ctx, r.db).ExecContext(ctx, `
		DELETE FROM user_locations
		WHERE user_id IN (SELECT user_id FROM user_locations WHERE updated_at < $1
		                  ORDER BY updated_at LIMIT $2 FOR UPDATE SKIP LOCKED)`, cutoff, limit)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}
