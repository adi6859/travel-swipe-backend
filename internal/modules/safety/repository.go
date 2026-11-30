package safety

import (
	"context"
	"database/sql"
	stdErrors "errors"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	"github.com/adi6859/travel-swipe-backend/internal/platform/database"
)

// Repository is the PostgreSQL store for blocks and reports. Methods join the
// caller's transaction when one is present in ctx.
type Repository struct {
	db *sqlx.DB
}

func NewRepository(db *sqlx.DB) *Repository {
	return &Repository{db: db}
}

func (r *Repository) lock(ctx context.Context, kind string, userID uuid.UUID) error {
	_, err := database.Conn(ctx, r.db).ExecContext(ctx,
		`SELECT pg_advisory_xact_lock(hashtext($1 || ':' || $2::text))`, kind, userID)
	return err
}

// UserExists reports whether the account exists and is not deleted.
func (r *Repository) UserExists(ctx context.Context, id uuid.UUID) (bool, error) {
	var ok bool
	err := database.Conn(ctx, r.db).GetContext(ctx, &ok,
		`SELECT EXISTS (SELECT 1 FROM users WHERE id = $1 AND deleted_at IS NULL)`, id)
	return ok, err
}

// EitherBlocked reports whether a or b has blocked the other.
func (r *Repository) EitherBlocked(ctx context.Context, a, b uuid.UUID) (bool, error) {
	var blocked bool
	err := database.Conn(ctx, r.db).GetContext(ctx, &blocked, `SELECT NOT `+NotBlockedSQL("$1", "$2::uuid"), a, b)
	return blocked, err
}

// Block inserts the block unless it exists, enforcing the cap. Callers run it
// in a transaction. created is false when the block already existed.
func (r *Repository) Block(ctx context.Context, blocker, blocked uuid.UUID, reason *string, now time.Time) (Block, bool, error) {
	if err := r.lock(ctx, "blocks", blocker); err != nil {
		return Block{}, false, err
	}
	conn := database.Conn(ctx, r.db)
	var existing blockRow
	err := conn.GetContext(ctx, &existing,
		`SELECT blocked_id, created_at, reason, false AS deleted FROM user_blocks WHERE blocker_id = $1 AND blocked_id = $2`,
		blocker, blocked)
	if err == nil {
		return Block{UserID: existing.BlockedID, BlockedAt: existing.CreatedAt, Reason: existing.Reason}, false, nil
	}
	if !stdErrors.Is(err, sql.ErrNoRows) {
		return Block{}, false, err
	}
	var n int
	if err := conn.GetContext(ctx, &n, `SELECT count(*) FROM user_blocks WHERE blocker_id = $1`, blocker); err != nil {
		return Block{}, false, err
	}
	if n >= maxBlocks {
		return Block{}, false, errBlockCapFull
	}
	if _, err := conn.ExecContext(ctx,
		`INSERT INTO user_blocks (blocker_id, blocked_id, reason, created_at) VALUES ($1, $2, $3, $4)`,
		blocker, blocked, reason, now); err != nil {
		return Block{}, false, err
	}
	return Block{UserID: blocked, BlockedAt: now, Reason: reason}, true, nil
}

var errBlockCapFull = stdErrors.New("safety: block limit reached")

func (r *Repository) Unblock(ctx context.Context, blocker, blocked uuid.UUID) error {
	_, err := database.Conn(ctx, r.db).ExecContext(ctx,
		`DELETE FROM user_blocks WHERE blocker_id = $1 AND blocked_id = $2`, blocker, blocked)
	return err
}

// ListBlocks returns up to limit blocks after pos, newest first.
func (r *Repository) ListBlocks(ctx context.Context, blocker uuid.UUID, pos *blockPos, limit int) ([]blockRow, error) {
	keyset, args := "TRUE", []any{blocker, limit}
	if pos != nil {
		keyset = `(b.created_at, b.blocked_id) < ($3, $4)`
		args = append(args, time.UnixMicro(pos.At), pos.ID)
	}
	rows := []blockRow{}
	err := database.Conn(ctx, r.db).SelectContext(ctx, &rows, `
		SELECT b.blocked_id, b.created_at, b.reason, u.deleted_at IS NOT NULL AS deleted,
		       p.display_name, p.avatar_url, p.avatar_meta
		FROM user_blocks b
		JOIN users u ON u.id = b.blocked_id
		LEFT JOIN user_profiles p ON p.user_id = b.blocked_id
		WHERE b.blocker_id = $1 AND `+keyset+`
		ORDER BY b.created_at DESC, b.blocked_id DESC
		LIMIT $2`, args...)
	return rows, err
}

// OpenReport returns the reporter's open report on the target, if any.
func (r *Repository) OpenReport(ctx context.Context, reporter uuid.UUID, targetType string, targetID uuid.UUID) (Report, bool, error) {
	var rep Report
	err := database.Conn(ctx, r.db).GetContext(ctx, &rep, `
		SELECT `+reportColumns+`, 0 AS target_open_reports FROM user_reports
		WHERE reporter_id = $1 AND target_type = $2 AND target_id = $3 AND status = 'open'`,
		reporter, targetType, targetID)
	if stdErrors.Is(err, sql.ErrNoRows) {
		return Report{}, false, nil
	}
	return rep, err == nil, err
}

const reportColumns = `id, reporter_id, target_type, target_id, target_user_id, reason, details, status,
	resolution_action, resolution_note, resolved_at, created_at`

// LockReporter serialises a reporter's filings so the daily limit holds.
func (r *Repository) LockReporter(ctx context.Context, reporter uuid.UUID) error {
	return r.lock(ctx, "reports", reporter)
}

func (r *Repository) CountReportsSince(ctx context.Context, reporter uuid.UUID, since time.Time) (int, error) {
	var n int
	err := database.Conn(ctx, r.db).GetContext(ctx, &n,
		`SELECT count(*) FROM user_reports WHERE reporter_id = $1 AND created_at > $2`, reporter, since)
	return n, err
}

func (r *Repository) InsertReport(ctx context.Context, rep Report) error {
	_, err := database.Conn(ctx, r.db).ExecContext(ctx, `
		INSERT INTO user_reports (id, reporter_id, target_type, target_id, target_user_id, reason, details, status, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, 'open', $8)`,
		rep.ID, rep.ReporterID, rep.TargetType, rep.TargetID, rep.TargetUserID, rep.Reason, rep.Details, rep.CreatedAt)
	return err
}

// ListReports returns reports with the given status after pos: oldest first
// for open reports, newest first otherwise.
func (r *Repository) ListReports(ctx context.Context, status string, pos *reportPos, limit int) ([]Report, error) {
	order, cmp := "ASC", ">"
	if status != ReportStatusOpen {
		order, cmp = "DESC", "<"
	}
	keyset, args := "TRUE", []any{status, limit}
	if pos != nil {
		keyset = `(r.created_at, r.id) ` + cmp + ` ($3, $4)`
		args = append(args, time.UnixMicro(pos.At), pos.ID)
	}
	rows := []Report{}
	err := database.Conn(ctx, r.db).SelectContext(ctx, &rows, `
		SELECT r.id, r.reporter_id, r.target_type, r.target_id, r.target_user_id, r.reason, r.details, r.status,
		       r.resolution_action, r.resolution_note, r.resolved_at, r.created_at,
		       (SELECT count(*) FROM user_reports o WHERE o.target_user_id = r.target_user_id AND o.status = 'open') AS target_open_reports
		FROM user_reports r
		WHERE r.status = $1 AND `+keyset+`
		ORDER BY r.created_at `+order+`, r.id `+order+`
		LIMIT $2`, args...)
	return rows, err
}

// ResolveReport marks an open report resolved and returns it.
func (r *Repository) ResolveReport(ctx context.Context, id uuid.UUID, status, action string, note *string, now time.Time) (Report, error) {
	conn := database.Conn(ctx, r.db)
	var current string
	err := conn.GetContext(ctx, &current, `SELECT status FROM user_reports WHERE id = $1 FOR UPDATE`, id)
	if stdErrors.Is(err, sql.ErrNoRows) {
		return Report{}, ErrReportNotFound
	}
	if err != nil {
		return Report{}, err
	}
	if current != ReportStatusOpen {
		return Report{}, ErrReportResolved
	}
	var rep Report
	err = conn.GetContext(ctx, &rep, `
		UPDATE user_reports SET status = $2, resolution_action = $3, resolution_note = $4, resolved_at = $5
		WHERE id = $1
		RETURNING `+reportColumns+`, 0 AS target_open_reports`, id, status, action, note, now)
	return rep, err
}

// SetSuspended suspends or reactivates a user. It returns ErrUserNotFound
// for unknown or deleted users.
func (r *Repository) SetSuspended(ctx context.Context, id uuid.UUID, suspend bool, reason *string, now time.Time) error {
	query := `UPDATE users SET status = 'active', suspended_at = NULL, suspension_reason = NULL, updated_at = $2
		WHERE id = $1 AND deleted_at IS NULL`
	args := []any{id, now}
	if suspend {
		query = `UPDATE users SET status = 'suspended', suspended_at = COALESCE(suspended_at, $2),
		    suspension_reason = $3, updated_at = $2
		WHERE id = $1 AND deleted_at IS NULL`
		args = append(args, reason)
	}
	res, err := database.Conn(ctx, r.db).ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrUserNotFound
	}
	return nil
}
