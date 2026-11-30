package crews

import (
	"context"
	"database/sql"
	stdErrors "errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	"github.com/adi6859/travel-swipe-backend/internal/modules/catalog"
	"github.com/adi6859/travel-swipe-backend/internal/modules/safety"
	"github.com/adi6859/travel-swipe-backend/internal/platform/database"
)

// rosterSQL holds for membership rows (alias a) on crew c's roster: active
// members, or for a disbanded crew the members at disbanding.
func rosterSQL(a string) string {
	return `(CASE WHEN c.status = 'disbanded' THEN ` + a + `.exit_reason = 'disbanded' ELSE ` + a + `.left_at IS NULL END)`
}

// crewColumns reads crew c joined with trips t. Dates prefer a live
// departure's current dates.
var crewColumns = `c.id, c.trip_id, t.title AS trip_title, t.destination AS trip_destination, c.departure_id, c.month,
	COALESCE((SELECT d.start_date FROM trip_departures d WHERE d.id = c.departure_id AND d.removed_at IS NULL), c.start_date) AS start_date,
	COALESCE((SELECT d.end_date FROM trip_departures d WHERE d.id = c.departure_id AND d.removed_at IS NULL), c.end_date) AS end_date,
	c.name, c.description, c.capacity, c.join_policy, c.women_only, c.min_age, c.max_age, c.status, c.created_at, c.updated_at,
	(SELECT count(*) FROM crew_members rc WHERE rc.crew_id = c.id AND ` + rosterSQL("rc") + `) AS member_count`

const crewFrom = ` FROM crews c JOIN trips t ON t.id = c.trip_id`

// cardColumns reads the public card of user u joined with user_profiles up.
const cardColumns = `u.id AS user_id, up.display_name, up.avatar_url, up.avatar_meta, up.date_of_birth, up.gender, up.home_city`

const activeUserSQL = `u.status = 'active' AND u.deleted_at IS NULL`

// Repository is the PostgreSQL store for crews. Methods join the caller's
// transaction when one is present in ctx.
type Repository struct {
	db *sqlx.DB
}

func NewRepository(db *sqlx.DB) *Repository {
	return &Repository{db: db}
}

// lockUser serialises the user's crew-count checks (owned and active crews).
func (r *Repository) lockUser(ctx context.Context, userID uuid.UUID) error {
	_, err := database.Conn(ctx, r.db).ExecContext(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended('crews:user:' || $1::text, 0))`, userID)
	return err
}

// lockCrew takes the crew row lock that serialises membership decisions.
func (r *Repository) lockCrew(ctx context.Context, crewID uuid.UUID) error {
	var id uuid.UUID
	err := database.Conn(ctx, r.db).GetContext(ctx, &id, `SELECT id FROM crews WHERE id = $1 FOR UPDATE`, crewID)
	if stdErrors.Is(err, sql.ErrNoRows) {
		return ErrCrewNotFound
	}
	return err
}

func (r *Repository) tripPublished(ctx context.Context, tripID uuid.UUID, now time.Time) (bool, error) {
	var ok bool
	err := database.Conn(ctx, r.db).GetContext(ctx, &ok, `
		SELECT EXISTS (SELECT 1 FROM trips t WHERE t.id = $1 AND t.status = 'published' AND `+catalog.RightsGate("$2")+`)`,
		tripID, now)
	return ok, err
}

// tripListed reports whether the trip page exists for travellers: published
// or expired, within its rights window.
func (r *Repository) tripListed(ctx context.Context, tripID uuid.UUID, now time.Time) (bool, error) {
	var ok bool
	err := database.Conn(ctx, r.db).GetContext(ctx, &ok, `
		SELECT EXISTS (SELECT 1 FROM trips t WHERE t.id = $1 AND t.status IN ('published', 'expired') AND `+catalog.RightsGate("$2")+`)`,
		tripID, now)
	return ok, err
}

// upcomingDeparture returns the dates of a live departure of the trip that
// starts today or later.
func (r *Repository) upcomingDeparture(ctx context.Context, tripID, depID uuid.UUID, today string) (time.Time, time.Time, error) {
	var d struct {
		Start time.Time `db:"start_date"`
		End   time.Time `db:"end_date"`
	}
	err := database.Conn(ctx, r.db).GetContext(ctx, &d, `
		SELECT start_date, end_date FROM trip_departures
		WHERE id = $1 AND trip_id = $2 AND removed_at IS NULL AND start_date >= $3::date`, depID, tripID, today)
	if stdErrors.Is(err, sql.ErrNoRows) {
		return time.Time{}, time.Time{}, errBadDeparture
	}
	return d.Start, d.End, err
}

// applicant loads the eligibility facts for userID and crewID. A crew that
// does not exist yet (creation) has no members or removals.
func (r *Repository) applicant(ctx context.Context, userID, crewID uuid.UUID) (applicant, error) {
	var a applicant
	err := database.Conn(ctx, r.db).GetContext(ctx, &a, `
		SELECT COALESCE(up.display_name <> '' AND up.date_of_birth IS NOT NULL, false) AS complete,
		       up.gender, up.date_of_birth,
		       `+activeCrewsSQL("$1")+` AS active_crews,
		       `+removedSQL("$1")+` AS removed,
		       `+blockedSQL("$1")+` AS blocked
		FROM (SELECT $2::uuid AS id) c
		LEFT JOIN user_profiles up ON up.user_id = $1`, userID, crewID)
	return a, err
}

// eligibleBySQL evaluates eligibleSQL for one user and crew.
func (r *Repository) eligibleBySQL(ctx context.Context, userID, crewID uuid.UUID, today string) (bool, error) {
	var ok bool
	err := database.Conn(ctx, r.db).GetContext(ctx, &ok,
		`SELECT EXISTS (SELECT 1 FROM crews c WHERE c.id = $2 AND `+eligibleSQL("$1", "$3")+`)`, userID, crewID, today)
	return ok, err
}

// countOwned counts running crews the user currently owns.
func (r *Repository) countOwned(ctx context.Context, userID uuid.UUID) (int, error) {
	var n int
	err := database.Conn(ctx, r.db).GetContext(ctx, &n, `
		SELECT count(*) FROM crew_members m JOIN crews c ON c.id = m.crew_id
		WHERE m.user_id = $1 AND m.role = 'owner' AND m.left_at IS NULL AND c.status IN ('open', 'closed')`, userID)
	return n, err
}

type newCrew struct {
	ID          uuid.UUID
	Owner       uuid.UUID
	In          Input
	Month       *time.Time
	Start, End  time.Time
	Description string
	Now         time.Time
}

func (r *Repository) insertCrew(ctx context.Context, n newCrew) error {
	conn := database.Conn(ctx, r.db)
	if _, err := conn.ExecContext(ctx, `
		INSERT INTO crews (id, trip_id, departure_id, month, start_date, end_date, name, description, capacity,
		                   join_policy, women_only, min_age, max_age, status, created_by, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, 'open', $14, $15, $15)`,
		n.ID, n.In.TripID, n.In.DepartureID, n.Month, n.Start, n.End, n.In.Name, n.Description, n.In.Capacity,
		n.In.JoinPolicy, n.In.WomenOnly, n.In.MinAge, n.In.MaxAge, n.Owner, n.Now); err != nil {
		return err
	}
	_, err := conn.ExecContext(ctx, `
		INSERT INTO crew_members (id, crew_id, user_id, role, joined_at) VALUES ($1, $2, $3, 'owner', $4)`,
		uuid.Must(uuid.NewV7()), n.ID, n.Owner, n.Now)
	return err
}

func (r *Repository) crew(ctx context.Context, crewID uuid.UUID) (Crew, error) {
	var c Crew
	err := database.Conn(ctx, r.db).GetContext(ctx, &c, `SELECT `+crewColumns+crewFrom+` WHERE c.id = $1`, crewID)
	if stdErrors.Is(err, sql.ErrNoRows) {
		return Crew{}, ErrCrewNotFound
	}
	return c, err
}

// role returns the user's role on the crew's roster, or "".
func (r *Repository) role(ctx context.Context, userID, crewID uuid.UUID) (string, error) {
	var role string
	err := database.Conn(ctx, r.db).GetContext(ctx, &role, `
		SELECT m.role FROM crew_members m JOIN crews c ON c.id = m.crew_id
		WHERE m.crew_id = $2 AND m.user_id = $1 AND `+rosterSQL("m")+`
		ORDER BY m.joined_at DESC LIMIT 1`, userID, crewID)
	if stdErrors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return role, err
}

// viewable reports whether a non-member may see the crew: it would be listed
// to them in discovery, or they hold a live invite.
func (r *Repository) viewable(ctx context.Context, viewer, crewID uuid.UUID, today string, now time.Time) (bool, error) {
	var ok bool
	err := database.Conn(ctx, r.db).GetContext(ctx, &ok, `
		SELECT EXISTS (
		    SELECT 1 FROM (SELECT c.*, `+effectiveEndSQL+` AS eff_end FROM crews c WHERE c.id = $2) c
		    WHERE (c.status = 'open' AND c.join_policy = 'request' AND c.eff_end >= $3::date AND `+eligibleSQL("$1", "$3")+`)
		       OR (c.status IN ('open', 'closed') AND EXISTS (
		               SELECT 1 FROM crew_invites i
		               WHERE i.crew_id = c.id AND i.invitee_id = $1 AND i.status = 'pending' AND i.expires_at > $4)))`,
		viewer, crewID, today, now)
	return ok, err
}

const effectiveEndSQL = `COALESCE((SELECT d.end_date FROM trip_departures d WHERE d.id = c.departure_id AND d.removed_at IS NULL), c.end_date)`

// members lists the crew's roster with active accounts, owner first, then
// admins, then members, each by joining time. People in a block relationship
// with the viewer are left out.
func (r *Repository) members(ctx context.Context, crewID, viewer uuid.UUID) ([]memberRow, error) {
	rows := []memberRow{}
	err := database.Conn(ctx, r.db).SelectContext(ctx, &rows, `
		SELECT `+cardColumns+`, m.role, m.joined_at
		FROM crew_members m
		JOIN crews c ON c.id = m.crew_id
		JOIN users u ON u.id = m.user_id
		JOIN user_profiles up ON up.user_id = u.id
		WHERE m.crew_id = $1 AND `+rosterSQL("m")+` AND `+activeUserSQL+`
		  AND (u.id = $2 OR `+safety.NotBlockedSQL("$2", "u.id")+`)
		ORDER BY CASE m.role WHEN 'owner' THEN 0 WHEN 'admin' THEN 1 ELSE 2 END, m.joined_at, u.id`, crewID, viewer)
	return rows, err
}

// owners loads the owner cards of the given crews, skipping owners who are
// unavailable or in a block relationship with the viewer.
func (r *Repository) owners(ctx context.Context, crewIDs []uuid.UUID, viewer uuid.UUID) ([]ownerRow, error) {
	rows := []ownerRow{}
	if len(crewIDs) == 0 {
		return rows, nil
	}
	keys := make([]string, len(crewIDs))
	for i, id := range crewIDs {
		keys[i] = id.String()
	}
	err := database.Conn(ctx, r.db).SelectContext(ctx, &rows, `
		SELECT m.crew_id, `+cardColumns+`
		FROM crew_members m
		JOIN crews c ON c.id = m.crew_id
		JOIN users u ON u.id = m.user_id
		JOIN user_profiles up ON up.user_id = u.id
		WHERE m.crew_id = ANY($1::uuid[]) AND m.role = 'owner' AND `+rosterSQL("m")+` AND `+activeUserSQL+`
		  AND (u.id = $2 OR `+safety.NotBlockedSQL("$2", "u.id")+`)`, keys, viewer)
	return rows, err
}

// planDeparture returns the departure of the user's plan on the trip, if any.
func (r *Repository) planDeparture(ctx context.Context, userID, tripID uuid.UUID) (*uuid.UUID, error) {
	var dep *uuid.UUID
	err := database.Conn(ctx, r.db).GetContext(ctx, &dep,
		`SELECT departure_id FROM trip_plans WHERE user_id = $1 AND trip_id = $2`, userID, tripID)
	if stdErrors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return dep, err
}

type discoverQuery struct {
	Viewer      uuid.UUID
	TripID      uuid.UUID
	PlanDep     *uuid.UUID
	DepartureID *uuid.UUID
	MonthStart  string
	MonthEnd    string
	Today       string
	After       *discoverPos
	Limit       int
}

// discover lists open request-policy crews on the trip that are not over,
// which the viewer may join or already belongs to.
func (r *Repository) discover(ctx context.Context, q discoverQuery) ([]discoverRow, error) {
	args := []any{q.Viewer, q.TripID, q.Today, q.Limit}
	next := func(v any) string {
		args = append(args, v)
		return `$` + strconv.Itoa(len(args))
	}
	tier := `1`
	if q.PlanDep != nil {
		tier = `CASE WHEN c.departure_id = ` + next(*q.PlanDep) + `::uuid THEN 0 ELSE 1 END`
	}
	var where []string
	if q.DepartureID != nil {
		where = append(where, `y.departure_id = `+next(*q.DepartureID)+`::uuid`)
	}
	if q.MonthStart != "" {
		where = append(where, `y.start_date BETWEEN `+next(q.MonthStart)+`::date AND `+next(q.MonthEnd)+`::date`)
	}
	if p := q.After; p != nil {
		t, f, at, id := next(p.Tier), next(p.Full), next(time.UnixMicro(p.At)), next(p.ID)
		where = append(where, `(y.tier > `+t+` OR (y.tier = `+t+` AND y.full_rank > `+f+`)
			OR (y.tier = `+t+` AND y.full_rank = `+f+` AND (y.created_at, y.id) < (`+at+`, `+id+`)))`)
	}
	filter := ``
	if len(where) > 0 {
		filter = ` AND ` + strings.Join(where, ` AND `)
	}
	rows := []discoverRow{}
	err := database.Conn(ctx, r.db).SelectContext(ctx, &rows, `
		SELECT * FROM (
		    SELECT x.*, CASE WHEN x.member_count >= x.capacity THEN 1 ELSE 0 END AS full_rank
		    FROM (
		        SELECT `+crewColumns+`, `+tier+` AS tier,
		               COALESCE((SELECT om.role FROM crew_members om
		                         WHERE om.crew_id = c.id AND om.user_id = $1 AND om.left_at IS NULL), '') AS my_role`+crewFrom+`
		        WHERE c.trip_id = $2 AND c.status = 'open' AND c.join_policy = 'request'
		    ) x
		    WHERE x.end_date >= $3::date
		      AND (x.my_role <> '' OR EXISTS (SELECT 1 FROM crews c WHERE c.id = x.id AND `+eligibleSQL("$1", "$3")+`))
		) y
		WHERE TRUE`+filter+`
		ORDER BY y.tier, y.full_rank, y.created_at DESC, y.id DESC
		LIMIT $4`, args...)
	return rows, err
}

// listMine returns the user's running (soonest start first) or past (latest
// end first) crews after pos, with the user's role.
func (r *Repository) listMine(ctx context.Context, userID uuid.UUID, when string, pos *minePos, limit int) ([]roleRow, error) {
	filter := `m.left_at IS NULL AND c.status IN ('open', 'closed')`
	order, keyset := `x.start_date ASC, x.id ASC`, `TRUE`
	if when == WhenPast {
		filter = `((c.status = 'archived' AND m.left_at IS NULL) OR (c.status = 'disbanded' AND m.exit_reason = 'disbanded'))`
		order = `x.end_date DESC, x.id ASC`
	}
	args := []any{userID, limit}
	if pos != nil {
		args = append(args, pos.Date, pos.ID)
		keyset = `(x.start_date, x.id) > ($3::date, $4)`
		if when == WhenPast {
			keyset = `(x.end_date < $3::date OR (x.end_date = $3::date AND x.id > $4))`
		}
	}
	rows := []roleRow{}
	err := database.Conn(ctx, r.db).SelectContext(ctx, &rows, `
		SELECT * FROM (
		    SELECT `+crewColumns+`, m.role AS my_role
		    FROM crew_members m JOIN crews c ON c.id = m.crew_id JOIN trips t ON t.id = c.trip_id
		    WHERE m.user_id = $1 AND `+filter+`
		) x
		WHERE `+keyset+`
		ORDER BY `+order+`
		LIMIT $2`, args...)
	return rows, err
}

func (r *Repository) updateCrew(ctx context.Context, crewID uuid.UUID, u Update, now time.Time) error {
	args := []any{crewID, now}
	sets := []string{`updated_at = $2`}
	set := func(col string, v any) {
		args = append(args, v)
		sets = append(sets, col+` = $`+strconv.Itoa(len(args)))
	}
	if u.Name != nil {
		set("name", *u.Name)
	}
	if u.Description != nil {
		set("description", *u.Description)
	}
	if u.Capacity != nil {
		set("capacity", *u.Capacity)
	}
	if u.JoinPolicy != nil {
		set("join_policy", *u.JoinPolicy)
	}
	if u.Status != nil {
		set("status", *u.Status)
	}
	_, err := database.Conn(ctx, r.db).ExecContext(ctx, `UPDATE crews SET `+strings.Join(sets, ", ")+` WHERE id = $1`, args...)
	return err
}

// expireRequests expires the crew's pending join requests.
func (r *Repository) expireRequests(ctx context.Context, crewID uuid.UUID) error {
	_, err := database.Conn(ctx, r.db).ExecContext(ctx,
		`UPDATE crew_join_requests SET status = 'expired' WHERE crew_id = $1 AND status = 'pending'`, crewID)
	return err
}

// disband ends every active membership and cancels pending requests and
// invites. Callers hold the crew lock.
func (r *Repository) disband(ctx context.Context, crewID, by uuid.UUID, now time.Time) error {
	conn := database.Conn(ctx, r.db)
	for _, st := range []struct {
		q    string
		args []any
	}{
		{`UPDATE crews SET status = 'disbanded', disbanded_at = $2, updated_at = $2 WHERE id = $1`, []any{crewID, now}},
		{`UPDATE crew_members SET left_at = $2, exit_reason = 'disbanded', exited_by = $3 WHERE crew_id = $1 AND left_at IS NULL`, []any{crewID, now, by}},
		{`UPDATE crew_join_requests SET status = 'cancelled' WHERE crew_id = $1 AND status = 'pending'`, []any{crewID}},
		{`UPDATE crew_invites SET status = 'cancelled' WHERE crew_id = $1 AND status = 'pending'`, []any{crewID}},
	} {
		if _, err := conn.ExecContext(ctx, st.q, st.args...); err != nil {
			return err
		}
	}
	return nil
}
