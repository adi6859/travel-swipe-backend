package plans

import (
	"context"
	"database/sql"
	stdErrors "errors"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	"github.com/adi6859/travel-swipe-backend/internal/modules/catalog"
	"github.com/adi6859/travel-swipe-backend/internal/platform/database"
)

// EffectiveDatesSQL selects a plan's effective start_date and end_date from
// the plan row alias p, preferring the live departure's current dates so
// provider corrections flow through. Used by matching as well.
const EffectiveDatesSQL = `
	COALESCE((SELECT d.start_date FROM trip_departures d WHERE d.id = p.departure_id AND d.removed_at IS NULL), p.start_date) AS start_date,
	COALESCE((SELECT d.end_date FROM trip_departures d WHERE d.id = p.departure_id AND d.removed_at IS NULL), p.end_date) AS end_date`

// Repository is the PostgreSQL store for plans. Methods join the caller's
// transaction when one is present in ctx.
type Repository struct {
	db *sqlx.DB
}

func NewRepository(db *sqlx.DB) *Repository {
	return &Repository{db: db}
}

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

// upcomingDeparture returns the dates of a live departure of the trip that
// starts today or later. Sold-out departures qualify.
func (r *Repository) upcomingDeparture(ctx context.Context, tripID, depID uuid.UUID, today string) (time.Time, time.Time, error) {
	var d struct {
		Start time.Time `db:"start_date"`
		End   time.Time `db:"end_date"`
	}
	err := database.Conn(ctx, r.db).GetContext(ctx, &d, `
		SELECT start_date, end_date FROM trip_departures
		WHERE id = $1 AND trip_id = $2 AND removed_at IS NULL AND start_date >= $3::date`, depID, tripID, today)
	if stdErrors.Is(err, sql.ErrNoRows) {
		return time.Time{}, time.Time{}, ErrBadDeparture
	}
	return d.Start, d.End, err
}

func (r *Repository) profileComplete(ctx context.Context, userID uuid.UUID) (bool, error) {
	var ok bool
	err := database.Conn(ctx, r.db).GetContext(ctx, &ok, `
		SELECT EXISTS (SELECT 1 FROM user_profiles WHERE user_id = $1 AND display_name <> '' AND date_of_birth IS NOT NULL)`, userID)
	return ok, err
}

// Upsert writes the caller's plan for the trip, enforcing the active-plan cap
// for new plans. Callers run it in a transaction.
func (r *Repository) Upsert(ctx context.Context, userID, tripID uuid.UUID, in Input, start, end time.Time, today string, now time.Time) (Plan, error) {
	conn := database.Conn(ctx, r.db)
	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('plans:' || $1::text))`, userID); err != nil {
		return Plan{}, err
	}
	var exists bool
	if err := conn.GetContext(ctx, &exists,
		`SELECT EXISTS (SELECT 1 FROM trip_plans WHERE user_id = $1 AND trip_id = $2)`, userID, tripID); err != nil {
		return Plan{}, err
	}
	if !exists {
		var active int
		if err := conn.GetContext(ctx, &active, `
			SELECT count(*) FROM (SELECT `+EffectiveDatesSQL+` FROM trip_plans p WHERE p.user_id = $1) x
			WHERE x.end_date >= $2::date`, userID, today); err != nil {
			return Plan{}, err
		}
		if active >= maxActivePlans {
			return Plan{}, ErrPlanCapFull
		}
	}
	var p Plan
	err := conn.GetContext(ctx, &p, `
		INSERT INTO trip_plans (id, user_id, trip_id, departure_id, month, start_date, end_date, stage, visible, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $10)
		ON CONFLICT (user_id, trip_id) DO UPDATE SET
		    departure_id = EXCLUDED.departure_id, month = EXCLUDED.month,
		    start_date = EXCLUDED.start_date, end_date = EXCLUDED.end_date,
		    stage = EXCLUDED.stage, visible = EXCLUDED.visible, updated_at = EXCLUDED.updated_at
		RETURNING trip_id, departure_id, month, start_date, end_date, stage, visible, created_at, updated_at`,
		uuid.Must(uuid.NewV7()), userID, tripID, in.DepartureID, in.Month, start, end, in.Stage, in.Visible, now)
	return p, err
}

func (r *Repository) Delete(ctx context.Context, userID, tripID uuid.UUID) error {
	_, err := database.Conn(ctx, r.db).ExecContext(ctx,
		`DELETE FROM trip_plans WHERE user_id = $1 AND trip_id = $2`, userID, tripID)
	return err
}

// List returns the user's upcoming (soonest start first) or past (latest end
// first) plans after pos, ties by trip ID.
func (r *Repository) List(ctx context.Context, userID uuid.UUID, when, today string, pos *listPos, limit int) ([]Plan, error) {
	filter, order, keyset := `x.end_date >= $2::date`, `x.start_date ASC, x.trip_id ASC`, `TRUE`
	if when == WhenPast {
		filter, order = `x.end_date < $2::date`, `x.end_date DESC, x.trip_id ASC`
	}
	args := []any{userID, today, limit}
	if pos != nil {
		args = append(args, pos.Date, pos.ID)
		keyset = `(x.start_date, x.trip_id) > ($4::date, $5)`
		if when == WhenPast {
			keyset = `(x.end_date < $4::date OR (x.end_date = $4::date AND x.trip_id > $5))`
		}
	}
	rows := []Plan{}
	err := database.Conn(ctx, r.db).SelectContext(ctx, &rows, `
		SELECT * FROM (
		    SELECT p.trip_id, p.departure_id, p.month, p.stage, p.visible, p.created_at, p.updated_at, `+EffectiveDatesSQL+`
		    FROM trip_plans p WHERE p.user_id = $1
		) x
		WHERE `+filter+` AND `+keyset+`
		ORDER BY `+order+`
		LIMIT $3`, args...)
	return rows, err
}
