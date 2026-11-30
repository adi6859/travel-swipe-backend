package social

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
	"github.com/adi6859/travel-swipe-backend/internal/modules/notify"
	"github.com/adi6859/travel-swipe-backend/internal/modules/safety"
	"github.com/adi6859/travel-swipe-backend/internal/platform/database"
)

const waveColumns = `w.id, w.sender_id, w.recipient_id, w.trip_id, w.note, w.status, w.created_at, w.expires_at, w.responded_at`

// cardColumns reads the public card of user u joined with user_profiles up.
const cardColumns = `u.id AS user_id, up.display_name, up.avatar_url, up.avatar_meta, up.date_of_birth, up.gender, up.home_city`

const activeUserSQL = `u.status = 'active' AND u.deleted_at IS NULL`

// pairSQL matches waves between $1 and $2 in either direction.
const pairSQL = `((sender_id = $1 AND recipient_id = $2) OR (sender_id = $2 AND recipient_id = $1))`

// connectionsOfSQL lists (other_id, trip_id, connected_at) for the user bound
// to arg, using both one-sided indexes.
func connectionsOfSQL(arg string) string {
	return `SELECT user_high AS other_id, trip_id, connected_at FROM connections WHERE user_low = ` + arg + `
		UNION ALL
		SELECT user_low AS other_id, trip_id, connected_at FROM connections WHERE user_high = ` + arg
}

// Repository is the PostgreSQL store for waves and connections. Methods join
// the caller's transaction when one is present in ctx.
type Repository struct {
	db *sqlx.DB
}

func NewRepository(db *sqlx.DB) *Repository {
	return &Repository{db: db}
}

// notify records ev in the caller's transaction.
func (r *Repository) notify(ctx context.Context, ev notify.Event) error {
	return notify.Append(ctx, r.db, ev)
}

// lockPair serialises every wave and connection write for the unordered pair.
func (r *Repository) lockPair(ctx context.Context, a, b uuid.UUID) error {
	lo, hi := ordered(a, b)
	_, err := database.Conn(ctx, r.db).ExecContext(ctx,
		`SELECT pg_advisory_xact_lock(hashtextextended('pair:' || $1::text || ':' || $2::text, 0))`, lo, hi)
	return err
}

// available reports whether target is active, not deleted and not in a block
// relationship with viewer.
func (r *Repository) available(ctx context.Context, viewer, target uuid.UUID) (bool, error) {
	var ok bool
	err := database.Conn(ctx, r.db).GetContext(ctx, &ok, `
		SELECT EXISTS (SELECT 1 FROM users u WHERE u.id = $2 AND `+activeUserSQL+` AND `+safety.NotBlockedSQL("$1", "u.id")+`)`,
		viewer, target)
	return ok, err
}

func (r *Repository) tripPublished(ctx context.Context, tripID uuid.UUID, now time.Time) (bool, error) {
	var ok bool
	err := database.Conn(ctx, r.db).GetContext(ctx, &ok, `
		SELECT EXISTS (SELECT 1 FROM trips t WHERE t.id = $1 AND t.status = 'published' AND `+catalog.RightsGate("$2")+`)`,
		tripID, now)
	return ok, err
}

func (r *Repository) connected(ctx context.Context, a, b uuid.UUID) (bool, error) {
	lo, hi := ordered(a, b)
	var ok bool
	err := database.Conn(ctx, r.db).GetContext(ctx, &ok,
		`SELECT EXISTS (SELECT 1 FROM connections WHERE user_low = $1 AND user_high = $2)`, lo, hi)
	return ok, err
}

// expireStale persists expiry of the pair's pending waves past expires_at so
// the pending-pair index is free.
func (r *Repository) expireStale(ctx context.Context, a, b uuid.UUID, now time.Time) error {
	_, err := database.Conn(ctx, r.db).ExecContext(ctx, `
		UPDATE waves SET status = 'expired'
		WHERE status = 'pending' AND expires_at <= $3 AND `+pairSQL, a, b, now)
	return err
}

// liveWave returns sender's newest wave to recipient that the sender still
// sees as pending (pending or declined, not expired), locking it.
func (r *Repository) liveWave(ctx context.Context, sender, recipient uuid.UUID, now time.Time) (Wave, bool, error) {
	var w Wave
	err := database.Conn(ctx, r.db).GetContext(ctx, &w, `
		SELECT `+waveColumns+` FROM waves w
		WHERE w.sender_id = $1 AND w.recipient_id = $2 AND w.status IN ('pending', 'declined') AND w.expires_at > $3
		ORDER BY w.created_at DESC LIMIT 1
		FOR UPDATE`, sender, recipient, now)
	if stdErrors.Is(err, sql.ErrNoRows) {
		return Wave{}, false, nil
	}
	return w, err == nil, err
}

// inCooldown reports whether a declined or expired wave from sender to
// recipient expired after since.
func (r *Repository) inCooldown(ctx context.Context, sender, recipient uuid.UUID, since time.Time) (bool, error) {
	var ok bool
	err := database.Conn(ctx, r.db).GetContext(ctx, &ok, `
		SELECT EXISTS (SELECT 1 FROM waves
		               WHERE sender_id = $1 AND recipient_id = $2 AND status IN ('declined', 'expired') AND expires_at > $3)`,
		sender, recipient, since)
	return ok, err
}

func (r *Repository) countSentSince(ctx context.Context, sender uuid.UUID, since time.Time) (int, error) {
	var n int
	err := database.Conn(ctx, r.db).GetContext(ctx, &n,
		`SELECT count(*) FROM waves WHERE sender_id = $1 AND created_at > $2`, sender, since)
	return n, err
}

func (r *Repository) countSentToSince(ctx context.Context, sender, recipient uuid.UUID, since time.Time) (int, error) {
	var n int
	err := database.Conn(ctx, r.db).GetContext(ctx, &n,
		`SELECT count(*) FROM waves WHERE sender_id = $1 AND recipient_id = $2 AND created_at > $3`, sender, recipient, since)
	return n, err
}

// countPendingSent counts the sender's waves that read as pending to them.
func (r *Repository) countPendingSent(ctx context.Context, sender uuid.UUID, now time.Time) (int, error) {
	var n int
	err := database.Conn(ctx, r.db).GetContext(ctx, &n, `
		SELECT count(*) FROM waves WHERE sender_id = $1 AND status IN ('pending', 'declined') AND expires_at > $2`, sender, now)
	return n, err
}

func (r *Repository) insertWave(ctx context.Context, w Wave) error {
	_, err := database.Conn(ctx, r.db).ExecContext(ctx, `
		INSERT INTO waves (id, sender_id, recipient_id, trip_id, note, status, created_at, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		w.ID, w.SenderID, w.RecipientID, w.TripID, w.Note, w.Status, w.CreatedAt, w.ExpiresAt)
	return err
}

func (r *Repository) setStatus(ctx context.Context, id uuid.UUID, status string, respondedAt *time.Time) error {
	_, err := database.Conn(ctx, r.db).ExecContext(ctx,
		`UPDATE waves SET status = $2, responded_at = COALESCE($3, responded_at) WHERE id = $1`, id, status, respondedAt)
	return err
}

// waveByID loads a wave, locking it when forUpdate is set.
func (r *Repository) waveByID(ctx context.Context, id uuid.UUID, forUpdate bool) (Wave, error) {
	q := `SELECT ` + waveColumns + ` FROM waves w WHERE w.id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	var w Wave
	err := database.Conn(ctx, r.db).GetContext(ctx, &w, q, id)
	if stdErrors.Is(err, sql.ErrNoRows) {
		return Wave{}, ErrWaveNotFound
	}
	return w, err
}

func (r *Repository) countConnections(ctx context.Context, userID uuid.UUID) (int, error) {
	var n int
	err := database.Conn(ctx, r.db).GetContext(ctx, &n, `
		SELECT (SELECT count(*) FROM connections WHERE user_low = $1) + (SELECT count(*) FROM connections WHERE user_high = $1)`, userID)
	return n, err
}

func (r *Repository) insertConnection(ctx context.Context, a, b uuid.UUID, tripID *uuid.UUID, at time.Time) error {
	lo, hi := ordered(a, b)
	_, err := database.Conn(ctx, r.db).ExecContext(ctx, `
		INSERT INTO connections (user_low, user_high, trip_id, connected_at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (user_low, user_high) DO NOTHING`, lo, hi, tripID, at)
	return err
}

func (r *Repository) deleteConnection(ctx context.Context, a, b uuid.UUID) error {
	lo, hi := ordered(a, b)
	_, err := database.Conn(ctx, r.db).ExecContext(ctx,
		`DELETE FROM connections WHERE user_low = $1 AND user_high = $2`, lo, hi)
	return err
}

// cancelPair cancels every wave between a and b that either side still sees
// as pending.
func (r *Repository) cancelPair(ctx context.Context, a, b uuid.UUID, at time.Time) error {
	_, err := database.Conn(ctx, r.db).ExecContext(ctx, `
		UPDATE waves SET status = 'cancelled', responded_at = COALESCE(responded_at, $3)
		WHERE status IN ('pending', 'declined') AND `+pairSQL, a, b, at)
	return err
}

// listWaves returns up to limit waves after pos, newest first, with the other
// party's card. Received lists live pending waves; sent lists waves created
// after since. Waves with unavailable or blocked counterparts are left out.
func (r *Repository) listWaves(ctx context.Context, caller uuid.UUID, kind string, now, since time.Time, pos *wavePos, limit int) ([]waveRow, error) {
	args := []any{caller, limit}
	var join, where string
	if kind == ListReceived {
		args = append(args, now)
		join, where = `w.sender_id`, `w.recipient_id = $1 AND w.status = 'pending' AND w.expires_at > $3`
	} else {
		args = append(args, since)
		join, where = `w.recipient_id`, `w.sender_id = $1 AND w.created_at > $3`
	}
	if pos != nil {
		args = append(args, time.UnixMicro(pos.At), pos.ID)
		where += ` AND (w.created_at, w.id) < ($4, $5)`
	}
	rows := []waveRow{}
	err := database.Conn(ctx, r.db).SelectContext(ctx, &rows, `
		SELECT `+waveColumns+`, `+cardColumns+`
		FROM waves w
		JOIN users u ON u.id = `+join+`
		JOIN user_profiles up ON up.user_id = u.id
		WHERE `+where+` AND `+activeUserSQL+` AND `+safety.NotBlockedSQL("$1", "u.id")+`
		ORDER BY w.created_at DESC, w.id DESC
		LIMIT $2`, args...)
	return rows, err
}

// escapeLike escapes LIKE wildcards so q matches literally.
func escapeLike(q string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q)
}

// listConnections returns up to limit of the caller's connections with
// available users after pos, newest first then by user ID, filtered by a
// case-insensitive display-name substring when q is set.
func (r *Repository) listConnections(ctx context.Context, caller uuid.UUID, q string, pos *connectionPos, limit int) ([]connectionRow, error) {
	args := []any{caller, limit}
	where := activeUserSQL
	if q != "" {
		args = append(args, "%"+escapeLike(q)+"%")
		where += ` AND up.display_name ILIKE $` + strconv.Itoa(len(args))
	}
	if pos != nil {
		args = append(args, time.UnixMicro(pos.At), pos.ID)
		at, id := `$`+strconv.Itoa(len(args)-1), `$`+strconv.Itoa(len(args))
		where += ` AND (c.connected_at < ` + at + ` OR (c.connected_at = ` + at + ` AND c.other_id > ` + id + `))`
	}
	rows := []connectionRow{}
	err := database.Conn(ctx, r.db).SelectContext(ctx, &rows, `
		SELECT c.other_id, c.trip_id, c.connected_at, `+cardColumns+`
		FROM (`+connectionsOfSQL("$1")+`) c
		JOIN users u ON u.id = c.other_id
		JOIN user_profiles up ON up.user_id = u.id
		WHERE `+where+`
		ORDER BY c.connected_at DESC, c.other_id ASC
		LIMIT $2`, args...)
	return rows, err
}

// connectionStatus returns the viewer's connection state with target.
func (r *Repository) connectionStatus(ctx context.Context, viewer, target uuid.UUID, now time.Time) (string, error) {
	lo, hi := ordered(viewer, target)
	var status string
	err := database.Conn(ctx, r.db).GetContext(ctx, &status, `
		SELECT CASE
		    WHEN EXISTS (SELECT 1 FROM connections WHERE user_low = $3 AND user_high = $4) THEN 'connected'
		    WHEN EXISTS (SELECT 1 FROM waves WHERE sender_id = $2 AND recipient_id = $1
		                 AND status = 'pending' AND expires_at > $5) THEN 'wave_received'
		    WHEN EXISTS (SELECT 1 FROM waves WHERE sender_id = $1 AND recipient_id = $2
		                 AND status IN ('pending', 'declined') AND expires_at > $5) THEN 'wave_sent'
		    ELSE 'none'
		END`, viewer, target, lo, hi, now)
	return status, err
}

// mutualConnections counts available users connected to both viewer and
// target, excluding users in a block relationship with the viewer.
func (r *Repository) mutualConnections(ctx context.Context, viewer, target uuid.UUID) (int, error) {
	var n int
	err := database.Conn(ctx, r.db).GetContext(ctx, &n, `
		SELECT count(*)
		FROM (`+connectionsOfSQL("$1")+`) mine
		JOIN (`+connectionsOfSQL("$2")+`) theirs ON theirs.other_id = mine.other_id
		JOIN users u ON u.id = mine.other_id
		WHERE `+activeUserSQL+` AND `+safety.NotBlockedSQL("$1", "u.id"), viewer, target)
	return n, err
}

// tryLockSweeper takes the transaction-scoped sweeper lock if it is free.
func (r *Repository) tryLockSweeper(ctx context.Context) (bool, error) {
	var ok bool
	err := database.Conn(ctx, r.db).GetContext(ctx, &ok, `SELECT pg_try_advisory_xact_lock(hashtext($1))`, sweeperLockKey)
	return ok, err
}

// expireBatch marks up to limit overdue pending waves expired.
func (r *Repository) expireBatch(ctx context.Context, now time.Time, limit int) (int, error) {
	res, err := database.Conn(ctx, r.db).ExecContext(ctx, `
		UPDATE waves SET status = 'expired'
		WHERE id IN (SELECT id FROM waves WHERE status = 'pending' AND expires_at <= $1
		             ORDER BY expires_at LIMIT $2 FOR UPDATE SKIP LOCKED)`, now, limit)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}
