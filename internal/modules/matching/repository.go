package matching

import (
	"context"
	"database/sql"
	stdErrors "errors"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	"github.com/adi6859/travel-swipe-backend/internal/modules/plans"
	"github.com/adi6859/travel-swipe-backend/internal/modules/safety"
	"github.com/adi6859/travel-swipe-backend/internal/platform/database"
)

var ErrNotFound = stdErrors.New("matching: not found")

// travellerColumns reads the public profile and travel profile of user u
// (joined as users u, user_profiles up, travel_profiles tp).
const travellerColumns = `
	u.id AS user_id, up.display_name, up.bio, up.avatar_url, up.avatar_meta, up.date_of_birth, up.gender, up.home_city,
	COALESCE(array_to_json(tp.travel_styles), '[]'::json) AS travel_styles,
	COALESCE(array_to_json(tp.languages), '[]'::json) AS languages,
	COALESCE((SELECT json_agg(tpi.interest_slug ORDER BY tpi.interest_slug)
	          FROM travel_profile_interests tpi WHERE tpi.user_id = u.id), '[]'::json) AS interests,
	tp.budget_band, tp.pace, tp.smoking, tp.drinking, tp.diet`

const travellerJoins = `
	JOIN user_profiles up ON up.user_id = u.id
	LEFT JOIN travel_profiles tp ON tp.user_id = u.id`

// visiblePlansSQL selects visible plans with effective dates and trip
// titles as alias rows of (p.*, start_date, end_date, title, destination).
const visiblePlansSQL = `
	SELECT p.user_id, p.trip_id, t.title, t.destination, p.departure_id, p.month, p.stage, p.updated_at, ` + plans.EffectiveDatesSQL + `
	FROM trip_plans p JOIN trips t ON t.id = p.trip_id
	WHERE p.visible`

type Repository struct {
	db *sqlx.DB
}

func NewRepository(db *sqlx.DB) *Repository {
	return &Repository{db: db}
}

// eligible is the shared predicate for other travellers u in matching lists,
// with the viewer bound to $1 and the current time to $2.
func eligible() string {
	return `u.status = 'active' AND u.deleted_at IS NULL AND u.id <> $1
		AND ` + safety.NotBlockedSQL("$1", "u.id") + `
		AND NOT ` + safety.MatchingPausedSQL("u.id", "$2")
}

// filterSQL appends age and gender filters on up for args starting at next.
func filterSQL(f Filters, today string, args []any) (string, []any) {
	sql := ""
	if f.MinAge > 0 {
		args = append(args, today, f.MinAge)
		sql += ` AND up.date_of_birth <= ($` + strconv.Itoa(len(args)-1) + `::date - make_interval(years => $` + strconv.Itoa(len(args)) + `))`
	}
	if f.MaxAge > 0 {
		args = append(args, today, f.MaxAge+1)
		sql += ` AND up.date_of_birth > ($` + strconv.Itoa(len(args)-1) + `::date - make_interval(years => $` + strconv.Itoa(len(args)) + `))`
	}
	if f.WomenOnly {
		sql += ` AND up.gender = 'female'`
	}
	return sql, args
}

// CallerGender returns the caller's profile gender, if set.
func (r *Repository) CallerGender(ctx context.Context, userID uuid.UUID) (*string, error) {
	var g *string
	err := database.Conn(ctx, r.db).GetContext(ctx, &g, `SELECT gender FROM user_profiles WHERE user_id = $1`, userID)
	if stdErrors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return g, err
}

// CallerPlan returns the caller's active visible plan on the trip.
func (r *Repository) CallerPlan(ctx context.Context, userID, tripID uuid.UUID, today string) (callerPlan, error) {
	var p callerPlan
	err := database.Conn(ctx, r.db).GetContext(ctx, &p, `
		SELECT departure_id, start_date, end_date FROM (`+visiblePlansSQL+` AND p.user_id = $1 AND p.trip_id = $2) x
		WHERE x.end_date >= $3::date`, userID, tripID, today)
	if stdErrors.Is(err, sql.ErrNoRows) {
		return callerPlan{}, ErrNotFound
	}
	return p, err
}

// CoTravellers returns eligible travellers with an active visible plan on the
// trip, with their date tier relative to the caller's plan.
func (r *Repository) CoTravellers(ctx context.Context, viewer, tripID uuid.UUID, mine callerPlan, f Filters, now time.Time, today string) ([]candidateRow, error) {
	args := []any{viewer, now, tripID, today, mine.DepartureID, mine.StartDate, mine.EndDate}
	filters, args := filterSQL(f, today, args)
	rows := []candidateRow{}
	err := database.Conn(ctx, r.db).SelectContext(ctx, &rows, `
		SELECT `+travellerColumns+`,
		       o.trip_id, o.title, o.destination, o.departure_id, o.month, o.start_date, o.end_date, o.stage, o.updated_at,
		       CASE
		           WHEN $5::uuid IS NOT NULL AND o.departure_id = $5::uuid THEN 0
		           WHEN o.month IS NOT NULL AND $6::date BETWEEN o.start_date AND o.end_date THEN 1
		           WHEN o.month IS NULL AND o.start_date <= $7::date AND o.end_date >= $6::date THEN 1
		           ELSE 2
		       END AS tier
		FROM (`+visiblePlansSQL+` AND p.trip_id = $3) o
		JOIN users u ON u.id = o.user_id`+travellerJoins+`
		WHERE o.end_date >= $4::date AND `+eligible()+filters+`
		LIMIT `+strconv.Itoa(maxCandidates), args...)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		if err := rows[i].decode(); err != nil {
			return nil, err
		}
	}
	return rows, nil
}

// HasVisiblePlans reports whether the user has an active visible plan.
func (r *Repository) HasVisiblePlans(ctx context.Context, userID uuid.UUID, today string) (bool, error) {
	var ok bool
	err := database.Conn(ctx, r.db).GetContext(ctx, &ok, `
		SELECT EXISTS (SELECT 1 FROM (`+visiblePlansSQL+` AND p.user_id = $1) x WHERE x.end_date >= $2::date)`, userID, today)
	return ok, err
}

// MatchRows returns one row per (other traveller, shared trip) where their
// active visible plan overlaps one of the viewer's: same departure, or same
// trip with overlapping dates.
func (r *Repository) MatchRows(ctx context.Context, viewer uuid.UUID, f Filters, now time.Time, today string) ([]matchRow, error) {
	args := []any{viewer, now, today}
	filters, args := filterSQL(f, today, args)
	rows := []matchRow{}
	err := database.Conn(ctx, r.db).SelectContext(ctx, &rows, `
		WITH mine AS (
		    SELECT * FROM (`+visiblePlansSQL+` AND p.user_id = $1) x WHERE x.end_date >= $3::date
		)
		SELECT `+travellerColumns+`,
		       o.trip_id, o.title, o.destination, o.departure_id, o.month, o.start_date, o.end_date, o.stage, o.updated_at
		FROM (`+visiblePlansSQL+` AND p.trip_id IN (SELECT trip_id FROM mine)) o
		JOIN mine m ON m.trip_id = o.trip_id
		JOIN users u ON u.id = o.user_id`+travellerJoins+`
		WHERE o.end_date >= $3::date
		  AND ((m.departure_id IS NOT NULL AND o.departure_id = m.departure_id)
		       OR (o.start_date <= m.end_date AND o.end_date >= m.start_date))
		  AND `+eligible()+filters+`
		LIMIT `+strconv.Itoa(maxCandidates*5), args...)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		if err := rows[i].decode(); err != nil {
			return nil, err
		}
	}
	return rows, nil
}

// Traveller loads an active, undeleted user's public profile. For another
// viewer it returns ErrNotFound when either has blocked the other.
func (r *Repository) Traveller(ctx context.Context, viewer, target uuid.UUID) (Traveller, error) {
	var t Traveller
	err := database.Conn(ctx, r.db).GetContext(ctx, &t, `
		SELECT `+travellerColumns+`
		FROM users u`+travellerJoins+`
		WHERE u.id = $2 AND u.status = 'active' AND u.deleted_at IS NULL
		  AND ($1 = $2 OR `+safety.NotBlockedSQL("$1", "u.id")+`)`, viewer, target)
	if stdErrors.Is(err, sql.ErrNoRows) {
		return Traveller{}, ErrNotFound
	}
	if err != nil {
		return Traveller{}, err
	}
	return t, t.decode()
}

// Travellers loads the profiles of the given users in no particular order,
// skipping unknown IDs. Callers apply their own eligibility rules.
func (r *Repository) Travellers(ctx context.Context, ids []uuid.UUID) ([]Traveller, error) {
	rows := []Traveller{}
	if len(ids) == 0 {
		return rows, nil
	}
	keys := make([]string, len(ids))
	for i, id := range ids {
		keys[i] = id.String()
	}
	err := database.Conn(ctx, r.db).SelectContext(ctx, &rows, `
		SELECT `+travellerColumns+`
		FROM users u`+travellerJoins+`
		WHERE u.id = ANY($1::uuid[])`, keys)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		if err := rows[i].decode(); err != nil {
			return nil, err
		}
	}
	return rows, nil
}

// Compatibility scores viewer against target. It returns ErrNotFound when
// either is unavailable to the other.
func (r *Repository) Compatibility(ctx context.Context, viewer, target uuid.UUID) (Compatibility, error) {
	me, err := r.Traveller(ctx, viewer, viewer)
	if err != nil {
		return Compatibility{}, err
	}
	them, err := r.Traveller(ctx, viewer, target)
	if err != nil {
		return Compatibility{}, err
	}
	return Compatible(me.compat(), them.compat()), nil
}

// SharedPlans lists the target's active visible plans on trips where the
// viewer also has an active visible plan.
func (r *Repository) SharedPlans(ctx context.Context, viewer, target uuid.UUID, today string) ([]PlanInfo, error) {
	rows := []PlanInfo{}
	err := database.Conn(ctx, r.db).SelectContext(ctx, &rows, `
		SELECT o.trip_id, o.title, o.destination, o.departure_id, o.month, o.start_date, o.end_date, o.stage, o.updated_at
		FROM (`+visiblePlansSQL+` AND p.user_id = $2) o
		WHERE o.end_date >= $3::date
		  AND EXISTS (SELECT 1 FROM (`+visiblePlansSQL+` AND p.user_id = $1) m WHERE m.trip_id = o.trip_id AND m.end_date >= $3::date)
		ORDER BY o.start_date, o.trip_id`, viewer, target, today)
	return rows, err
}
