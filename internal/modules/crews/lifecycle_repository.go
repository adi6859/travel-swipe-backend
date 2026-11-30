package crews

import (
	"context"
	"database/sql"
	stdErrors "errors"
	"time"

	"github.com/google/uuid"

	"github.com/adi6859/travel-swipe-backend/internal/platform/database"
)

// tryLockSweeper takes the transaction-scoped sweeper lock if it is free.
func (r *Repository) tryLockSweeper(ctx context.Context) (bool, error) {
	var ok bool
	err := database.Conn(ctx, r.db).GetContext(ctx, &ok, `SELECT pg_try_advisory_xact_lock(hashtext($1))`, sweeperLockKey)
	return ok, err
}

// archiveBatch archives up to limit running crews whose effective end date
// is more than archiveAfterDays before today (IST), expiring their pending
// requests and invites. Crews locked by a membership change are skipped
// until the next batch.
func (r *Repository) archiveBatch(ctx context.Context, today string, now time.Time, limit int) (int, error) {
	var n int
	err := database.Conn(ctx, r.db).GetContext(ctx, &n, `
		WITH due AS (
		    SELECT c.id FROM crews c
		    WHERE c.status IN ('open', 'closed') AND `+effectiveEndSQL+` + $3::int < $1::date
		    ORDER BY c.end_date, c.id
		    LIMIT $4
		    FOR UPDATE OF c SKIP LOCKED
		), archived AS (
		    UPDATE crews c SET status = 'archived', archived_at = $2, updated_at = $2
		    FROM due WHERE c.id = due.id
		    RETURNING c.id
		), requests AS (
		    UPDATE crew_join_requests SET status = 'expired'
		    WHERE status = 'pending' AND crew_id IN (SELECT id FROM archived)
		), invites AS (
		    UPDATE crew_invites SET status = 'expired'
		    WHERE status = 'pending' AND crew_id IN (SELECT id FROM archived)
		)
		SELECT count(*) FROM archived`, today, now, archiveAfterDays, limit)
	return n, err
}

// expireBatch marks up to limit overdue pending requests and up to limit
// overdue pending invites expired, returning the total. Reads already treat
// them as expired; this only makes the stored status agree.
func (r *Repository) expireBatch(ctx context.Context, now time.Time, limit int) (int, error) {
	var n int
	err := database.Conn(ctx, r.db).GetContext(ctx, &n, `
		WITH requests AS (
		    UPDATE crew_join_requests SET status = 'expired'
		    WHERE id IN (SELECT id FROM crew_join_requests WHERE status = 'pending' AND expires_at <= $1
		                 ORDER BY expires_at LIMIT $2 FOR UPDATE SKIP LOCKED)
		    RETURNING 1
		), invites AS (
		    UPDATE crew_invites SET status = 'expired'
		    WHERE id IN (SELECT id FROM crew_invites WHERE status = 'pending' AND expires_at <= $1
		                 ORDER BY expires_at LIMIT $2 FOR UPDATE SKIP LOCKED)
		    RETURNING 1
		)
		SELECT (SELECT count(*) FROM requests) + (SELECT count(*) FROM invites)`, now, limit)
	return n, err
}

// ownerID returns the owner on the crew's roster: the current owner, or for
// a disbanded crew the owner at disbanding.
func (r *Repository) ownerID(ctx context.Context, crewID uuid.UUID) (uuid.UUID, bool, error) {
	var id uuid.UUID
	err := database.Conn(ctx, r.db).GetContext(ctx, &id, `
		SELECT m.user_id FROM crew_members m JOIN crews c ON c.id = m.crew_id
		WHERE m.crew_id = $1 AND m.role = 'owner' AND `+rosterSQL("m")+`
		LIMIT 1`, crewID)
	if stdErrors.Is(err, sql.ErrNoRows) {
		return uuid.Nil, false, nil
	}
	return id, err == nil, err
}
