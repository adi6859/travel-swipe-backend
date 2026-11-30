package crews

import (
	"context"
	"database/sql"
	stdErrors "errors"
	"time"

	"github.com/google/uuid"

	"github.com/adi6859/travel-swipe-backend/internal/modules/matching"
	"github.com/adi6859/travel-swipe-backend/internal/modules/notify"
	"github.com/adi6859/travel-swipe-backend/internal/modules/safety"
	"github.com/adi6859/travel-swipe-backend/internal/platform/database"
)

const requestColumns = `r.id, r.crew_id, r.user_id, r.message, r.status, r.created_at, r.expires_at, r.decided_at`

const inviteColumns = `i.id, i.crew_id, i.invitee_id, i.inviter_id, i.status, i.created_at, i.expires_at, i.answered_at`

func uuidKeys(ids []uuid.UUID) []string {
	keys := make([]string, len(ids))
	for i, id := range ids {
		keys[i] = id.String()
	}
	return keys
}

// liveRequest returns the user's live pending request to the crew.
func (r *Repository) liveRequest(ctx context.Context, crewID, userID uuid.UUID, now time.Time) (Request, bool, error) {
	var req Request
	err := database.Conn(ctx, r.db).GetContext(ctx, &req, `
		SELECT `+requestColumns+` FROM crew_join_requests r
		WHERE r.crew_id = $1 AND r.user_id = $2 AND r.status = 'pending' AND r.expires_at > $3`, crewID, userID, now)
	if stdErrors.Is(err, sql.ErrNoRows) {
		return Request{}, false, nil
	}
	return req, err == nil, err
}

// expireStale persists expiry of the pair's overdue pending request and
// invite so the one-pending indexes are free.
func (r *Repository) expireStale(ctx context.Context, crewID, userID uuid.UUID, now time.Time) error {
	conn := database.Conn(ctx, r.db)
	if _, err := conn.ExecContext(ctx, `
		UPDATE crew_join_requests SET status = 'expired'
		WHERE crew_id = $1 AND user_id = $2 AND status = 'pending' AND expires_at <= $3`, crewID, userID, now); err != nil {
		return err
	}
	_, err := conn.ExecContext(ctx, `
		UPDATE crew_invites SET status = 'expired'
		WHERE crew_id = $1 AND invitee_id = $2 AND status = 'pending' AND expires_at <= $3`, crewID, userID, now)
	return err
}

func (r *Repository) countLiveRequestsByUser(ctx context.Context, userID uuid.UUID, now time.Time) (int, error) {
	var n int
	err := database.Conn(ctx, r.db).GetContext(ctx, &n, `
		SELECT count(*) FROM crew_join_requests WHERE user_id = $1 AND status = 'pending' AND expires_at > $2`, userID, now)
	return n, err
}

func (r *Repository) countLiveRequestsByCrew(ctx context.Context, crewID uuid.UUID, now time.Time) (int, error) {
	var n int
	err := database.Conn(ctx, r.db).GetContext(ctx, &n, `
		SELECT count(*) FROM crew_join_requests WHERE crew_id = $1 AND status = 'pending' AND expires_at > $2`, crewID, now)
	return n, err
}

func (r *Repository) insertRequest(ctx context.Context, req Request) error {
	_, err := database.Conn(ctx, r.db).ExecContext(ctx, `
		INSERT INTO crew_join_requests (id, crew_id, user_id, message, status, created_at, expires_at)
		VALUES ($1, $2, $3, $4, 'pending', $5, $6)`, req.ID, req.CrewID, req.UserID, req.Message, req.CreatedAt, req.ExpiresAt)
	return err
}

// requestForUpdate loads and locks a request of the crew.
func (r *Repository) requestForUpdate(ctx context.Context, crewID, requestID uuid.UUID) (Request, error) {
	var req Request
	err := database.Conn(ctx, r.db).GetContext(ctx, &req, `
		SELECT `+requestColumns+` FROM crew_join_requests r WHERE r.id = $1 AND r.crew_id = $2 FOR UPDATE`, requestID, crewID)
	if stdErrors.Is(err, sql.ErrNoRows) {
		return Request{}, errRequestNotFound
	}
	return req, err
}

func (r *Repository) decideRequest(ctx context.Context, requestID uuid.UUID, status string, by uuid.UUID, now time.Time) error {
	_, err := database.Conn(ctx, r.db).ExecContext(ctx, `
		UPDATE crew_join_requests SET status = $2, decided_at = $3, decided_by = $4 WHERE id = $1`, requestID, status, now, by)
	return err
}

// cancelRequest cancels the user's pending request to the crew, if any.
func (r *Repository) cancelRequest(ctx context.Context, crewID, userID uuid.UUID) error {
	_, err := database.Conn(ctx, r.db).ExecContext(ctx, `
		UPDATE crew_join_requests SET status = 'cancelled' WHERE crew_id = $1 AND user_id = $2 AND status = 'pending'`, crewID, userID)
	return err
}

// cancelInvite cancels the user's pending invite to the crew, if any.
func (r *Repository) cancelInvite(ctx context.Context, crewID, userID uuid.UUID) error {
	_, err := database.Conn(ctx, r.db).ExecContext(ctx, `
		UPDATE crew_invites SET status = 'cancelled' WHERE crew_id = $1 AND invitee_id = $2 AND status = 'pending'`, crewID, userID)
	return err
}

// listRequests returns the crew's live pending requests oldest first, with
// requesters who are active and not in a block relationship with the viewer.
func (r *Repository) listRequests(ctx context.Context, crewID, viewer uuid.UUID, now time.Time) ([]requestRow, error) {
	rows := []requestRow{}
	err := database.Conn(ctx, r.db).SelectContext(ctx, &rows, `
		SELECT `+requestColumns+`, `+cardColumns+`
		FROM crew_join_requests r
		JOIN users u ON u.id = r.user_id
		JOIN user_profiles up ON up.user_id = u.id
		WHERE r.crew_id = $1 AND r.status = 'pending' AND r.expires_at > $3 AND `+activeUserSQL+`
		  AND `+safety.NotBlockedSQL("$2", "u.id")+`
		ORDER BY r.created_at, r.id`, crewID, viewer, now)
	return rows, err
}

// connected reports whether a and b are connected.
func (r *Repository) connected(ctx context.Context, a, b uuid.UUID) (bool, error) {
	var ok bool
	err := database.Conn(ctx, r.db).GetContext(ctx, &ok, `
		SELECT EXISTS (SELECT 1 FROM connections
		               WHERE (user_low = $1 AND user_high = $2) OR (user_low = $2 AND user_high = $1))`, a, b)
	return ok, err
}

func (r *Repository) userActive(ctx context.Context, userID uuid.UUID) (bool, error) {
	var ok bool
	err := database.Conn(ctx, r.db).GetContext(ctx, &ok,
		`SELECT EXISTS (SELECT 1 FROM users u WHERE u.id = $1 AND `+activeUserSQL+`)`, userID)
	return ok, err
}

func (r *Repository) liveInvite(ctx context.Context, crewID, inviteeID uuid.UUID, now time.Time) (Invite, bool, error) {
	var inv Invite
	err := database.Conn(ctx, r.db).GetContext(ctx, &inv, `
		SELECT `+inviteColumns+` FROM crew_invites i
		WHERE i.crew_id = $1 AND i.invitee_id = $2 AND i.status = 'pending' AND i.expires_at > $3`, crewID, inviteeID, now)
	if stdErrors.Is(err, sql.ErrNoRows) {
		return Invite{}, false, nil
	}
	return inv, err == nil, err
}

func (r *Repository) countLiveInvitesByCrew(ctx context.Context, crewID uuid.UUID, now time.Time) (int, error) {
	var n int
	err := database.Conn(ctx, r.db).GetContext(ctx, &n, `
		SELECT count(*) FROM crew_invites WHERE crew_id = $1 AND status = 'pending' AND expires_at > $2`, crewID, now)
	return n, err
}

func (r *Repository) insertInvite(ctx context.Context, inv Invite) error {
	_, err := database.Conn(ctx, r.db).ExecContext(ctx, `
		INSERT INTO crew_invites (id, crew_id, invitee_id, inviter_id, status, created_at, expires_at)
		VALUES ($1, $2, $3, $4, 'pending', $5, $6)`, inv.ID, inv.CrewID, inv.InviteeID, inv.InviterID, inv.CreatedAt, inv.ExpiresAt)
	return err
}

// invite loads an invite, locking it when forUpdate is set.
func (r *Repository) invite(ctx context.Context, inviteID uuid.UUID, forUpdate bool) (Invite, error) {
	q := `SELECT ` + inviteColumns + ` FROM crew_invites i WHERE i.id = $1`
	if forUpdate {
		q += ` FOR UPDATE`
	}
	var inv Invite
	err := database.Conn(ctx, r.db).GetContext(ctx, &inv, q, inviteID)
	if stdErrors.Is(err, sql.ErrNoRows) {
		return Invite{}, errInviteNotFound
	}
	return inv, err
}

func (r *Repository) answerInvite(ctx context.Context, inviteID uuid.UUID, status string, now time.Time) error {
	_, err := database.Conn(ctx, r.db).ExecContext(ctx,
		`UPDATE crew_invites SET status = $2, answered_at = $3 WHERE id = $1`, inviteID, status, now)
	return err
}

// listInvites returns the user's live pending invites to running crews after
// pos, newest first.
func (r *Repository) listInvites(ctx context.Context, userID uuid.UUID, now time.Time, pos *invitePos, limit int) ([]Invite, error) {
	args := []any{userID, now, limit}
	keyset := `TRUE`
	if pos != nil {
		args = append(args, time.UnixMicro(pos.At), pos.ID)
		keyset = `(i.created_at, i.id) < ($4, $5)`
	}
	rows := []Invite{}
	err := database.Conn(ctx, r.db).SelectContext(ctx, &rows, `
		SELECT `+inviteColumns+`
		FROM crew_invites i JOIN crews c ON c.id = i.crew_id
		WHERE i.invitee_id = $1 AND i.status = 'pending' AND i.expires_at > $2 AND c.status IN ('open', 'closed')
		  AND `+keyset+`
		ORDER BY i.created_at DESC, i.id DESC
		LIMIT $3`, args...)
	return rows, err
}

func (r *Repository) crewsByIDs(ctx context.Context, ids []uuid.UUID) ([]Crew, error) {
	rows := []Crew{}
	if len(ids) == 0 {
		return rows, nil
	}
	err := database.Conn(ctx, r.db).SelectContext(ctx, &rows,
		`SELECT `+crewColumns+crewFrom+` WHERE c.id = ANY($1::uuid[])`, uuidKeys(ids))
	return rows, err
}

// cards loads the cards of active users not in a block relationship with
// the viewer.
func (r *Repository) cards(ctx context.Context, ids []uuid.UUID, viewer uuid.UUID) ([]matching.Traveller, error) {
	rows := []matching.Traveller{}
	if len(ids) == 0 {
		return rows, nil
	}
	err := database.Conn(ctx, r.db).SelectContext(ctx, &rows, `
		SELECT `+cardColumns+` FROM users u JOIN user_profiles up ON up.user_id = u.id
		WHERE u.id = ANY($1::uuid[]) AND `+activeUserSQL+` AND `+safety.NotBlockedSQL("$2", "u.id"), uuidKeys(ids), viewer)
	return rows, err
}

func (r *Repository) addMember(ctx context.Context, crewID, userID uuid.UUID, role string, now time.Time) error {
	_, err := database.Conn(ctx, r.db).ExecContext(ctx, `
		INSERT INTO crew_members (id, crew_id, user_id, role, joined_at) VALUES ($1, $2, $3, $4, $5)`,
		uuid.Must(uuid.NewV7()), crewID, userID, role, now)
	return err
}

// activeRole returns the user's role as an active member, or "".
func (r *Repository) activeRole(ctx context.Context, crewID, userID uuid.UUID) (string, error) {
	var role string
	err := database.Conn(ctx, r.db).GetContext(ctx, &role,
		`SELECT role FROM crew_members WHERE crew_id = $1 AND user_id = $2 AND left_at IS NULL`, crewID, userID)
	if stdErrors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return role, err
}

func (r *Repository) endMembership(ctx context.Context, crewID, userID uuid.UUID, reason string, by uuid.UUID, now time.Time) error {
	_, err := database.Conn(ctx, r.db).ExecContext(ctx, `
		UPDATE crew_members SET left_at = $3, exit_reason = $4, exited_by = $5
		WHERE crew_id = $1 AND user_id = $2 AND left_at IS NULL`, crewID, userID, now, reason, by)
	return err
}

func (r *Repository) setRole(ctx context.Context, crewID, userID uuid.UUID, role string) error {
	_, err := database.Conn(ctx, r.db).ExecContext(ctx,
		`UPDATE crew_members SET role = $3 WHERE crew_id = $1 AND user_id = $2 AND left_at IS NULL`, crewID, userID, role)
	return err
}

// activeMemberIDs lists the crew's active members holding one of roles, or
// every active member when roles is empty.
func (r *Repository) activeMemberIDs(ctx context.Context, crewID uuid.UUID, roles ...string) ([]uuid.UUID, error) {
	if roles == nil {
		roles = []string{}
	}
	ids := []uuid.UUID{}
	err := database.Conn(ctx, r.db).SelectContext(ctx, &ids, `
		SELECT user_id FROM crew_members
		WHERE crew_id = $1 AND left_at IS NULL AND (cardinality($2::text[]) = 0 OR role = ANY($2::text[]))
		ORDER BY joined_at, id`, crewID, roles)
	return ids, err
}

func (r *Repository) notify(ctx context.Context, ev notify.Event) error {
	return notify.Append(ctx, r.db, ev)
}

// successor picks the oldest admin, else the oldest member.
func (r *Repository) successor(ctx context.Context, crewID uuid.UUID) (uuid.UUID, bool, error) {
	var id uuid.UUID
	err := database.Conn(ctx, r.db).GetContext(ctx, &id, `
		SELECT user_id FROM crew_members
		WHERE crew_id = $1 AND left_at IS NULL AND role IN ('admin', 'member')
		ORDER BY CASE role WHEN 'admin' THEN 0 ELSE 1 END, joined_at, id
		LIMIT 1`, crewID)
	if stdErrors.Is(err, sql.ErrNoRows) {
		return uuid.Nil, false, nil
	}
	return id, err == nil, err
}
