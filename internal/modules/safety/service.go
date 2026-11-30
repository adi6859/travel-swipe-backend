package safety

import (
	"context"
	stdErrors "errors"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/adi6859/travel-swipe-backend/internal/platform/database"
	"github.com/adi6859/travel-swipe-backend/internal/platform/pagecursor"
	"github.com/adi6859/travel-swipe-backend/pkg/clock"
	apperrors "github.com/adi6859/travel-swipe-backend/pkg/errors"
	"github.com/adi6859/travel-swipe-backend/pkg/require"
)

// SessionRevoker ends every active session of a user (reason: admin).
type SessionRevoker interface {
	RevokeUserSessions(ctx context.Context, userID uuid.UUID, at time.Time) (int, error)
}

// RevokerFunc adapts a function to SessionRevoker.
type RevokerFunc func(ctx context.Context, userID uuid.UUID, at time.Time) (int, error)

func (f RevokerFunc) RevokeUserSessions(ctx context.Context, userID uuid.UUID, at time.Time) (int, error) {
	return f(ctx, userID, at)
}

// BlockHook applies other modules' side effects of a block (for example
// ending waves and connections). It runs inside the block transaction on
// every block request, including repeats, so it must be idempotent.
type BlockHook interface {
	OnBlock(ctx context.Context, blocker, blocked uuid.UUID, at time.Time) error
}

// TargetResolver lets another module make its objects reportable. It runs
// inside the report transaction and returns the user accountable for the
// target, with ok false when the target does not exist or the reporter
// cannot see it.
type TargetResolver interface {
	ReportTarget(ctx context.Context, reporter, targetID uuid.UUID) (owner uuid.UUID, ok bool, err error)
}

type Service struct {
	repo    *Repository
	revoker SessionRevoker
	hook    BlockHook
	tx      database.TxRunner
	clock   clock.Clock
	targets map[string]TargetResolver
}

func NewService(repo *Repository, revoker SessionRevoker, hook BlockHook, tx database.TxRunner, clk clock.Clock) *Service {
	require.AllNotNil("safety service", map[string]any{"repo": repo, "revoker": revoker, "hook": hook, "tx": tx, "clock": clk})
	return &Service{repo: repo, revoker: revoker, hook: hook, tx: tx, clock: clk, targets: map[string]TargetResolver{}}
}

// RegisterTarget accepts reports with the given target type. Call it during
// wiring, before the service handles requests.
func (s *Service) RegisterTarget(targetType string, r TargetResolver) {
	require.AllNotNil("report target "+targetType, map[string]any{"resolver": r})
	s.targets[targetType] = r
}

// resolveTarget returns the user accountable for the report target.
func (s *Service) resolveTarget(ctx context.Context, reporter uuid.UUID, in ReportInput) (uuid.UUID, error) {
	if in.TargetType == TargetTypeUser {
		ok, err := s.repo.UserExists(ctx, in.TargetID)
		if err != nil || !ok {
			return uuid.Nil, orMissing(err, ErrUserNotFound)
		}
		return in.TargetID, nil
	}
	owner, ok, err := s.targets[in.TargetType].ReportTarget(ctx, reporter, in.TargetID)
	if err != nil || !ok {
		return uuid.Nil, orMissing(err, errTargetNotFound)
	}
	if owner == reporter {
		return uuid.Nil, invalidField("target_id", "cannot report your own "+in.TargetType)
	}
	return owner, nil
}

func orMissing(err, missing error) error {
	if err != nil {
		return err
	}
	return missing
}

func invalidField(field, msg string) error {
	return apperrors.InvalidFields("request validation failed", map[string]string{field: msg})
}

func pageLimit(limit, def, max int) (int, error) {
	switch {
	case limit == 0:
		return def, nil
	case limit < 1 || limit > max:
		return 0, invalidField("limit", "must be between 1 and "+strconv.Itoa(max))
	}
	return limit, nil
}

// EitherBlocked reports whether a or b has blocked the other.
func (s *Service) EitherBlocked(ctx context.Context, a, b uuid.UUID) (bool, error) {
	return s.repo.EitherBlocked(ctx, a, b)
}

// Block blocks target for the caller. created is false when it already was.
func (s *Service) Block(ctx context.Context, caller, target uuid.UUID, reason *string) (Block, bool, error) {
	if target == caller {
		return Block{}, false, invalidField("user_id", "cannot block yourself")
	}
	if reason != nil && utf8.RuneCountInString(*reason) > maxBlockReasonLen {
		return Block{}, false, invalidField("reason", "must be at most 200 characters")
	}
	var (
		out     Block
		created bool
	)
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		ok, err := s.repo.UserExists(ctx, target)
		if err != nil {
			return err
		}
		if !ok {
			return ErrUserNotFound
		}
		now := s.clock.Now()
		if out, created, err = s.repo.Block(ctx, caller, target, reason, now); err != nil {
			return err
		}
		return s.hook.OnBlock(ctx, caller, target, now)
	})
	switch {
	case stdErrors.Is(err, ErrUserNotFound):
		return Block{}, false, apperrors.NotFound("user not found")
	case stdErrors.Is(err, errBlockCapFull):
		return Block{}, false, apperrors.Conflict("block limit reached; unblock someone first")
	case err != nil:
		return Block{}, false, apperrors.Internal("block user", err)
	}
	return out, created, nil
}

func (s *Service) Unblock(ctx context.Context, caller, target uuid.UUID) error {
	if err := s.repo.Unblock(ctx, caller, target); err != nil {
		return apperrors.Internal("unblock user", err)
	}
	return nil
}

func (s *Service) Blocks(ctx context.Context, caller uuid.UUID, limit int, cursor string) (BlockPage, error) {
	limit, err := pageLimit(limit, defaultBlocksLimit, maxBlocksLimit)
	if err != nil {
		return BlockPage{}, err
	}
	scope := pagecursor.Scope("blocks", caller.String())
	var pos blockPos
	ok, err := pagecursor.Decode(cursor, scope, &pos)
	if err != nil {
		return BlockPage{}, invalidField("cursor", "is invalid")
	}
	var after *blockPos
	if ok {
		after = &pos
	}
	rows, err := s.repo.ListBlocks(ctx, caller, after, limit+1)
	if err != nil {
		return BlockPage{}, apperrors.Internal("list blocks", err)
	}
	var page BlockPage
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[limit-1]
		page.NextCursor = pagecursor.Encode(scope, blockPos{At: last.CreatedAt.UnixMicro(), ID: last.BlockedID})
	}
	page.Items = make([]Block, len(rows))
	for i, r := range rows {
		b := Block{UserID: r.BlockedID, BlockedAt: r.CreatedAt, Reason: r.Reason}
		if !r.Deleted && r.DisplayName != nil {
			b.Profile = &MiniProfile{DisplayName: *r.DisplayName, AvatarURL: r.AvatarURL, AvatarMeta: r.AvatarMeta}
		}
		page.Items[i] = b
	}
	return page, nil
}

// Report files a report. created is false when the caller already has an
// open report on the same target, which is returned instead.
func (s *Service) Report(ctx context.Context, reporter uuid.UUID, in ReportInput) (Report, bool, error) {
	switch {
	case in.TargetType != TargetTypeUser && s.targets[in.TargetType] == nil:
		return Report{}, false, invalidField("target_type", "is not a reportable type")
	case !reportReasons[in.Reason]:
		return Report{}, false, invalidField("reason", "is not a supported reason")
	case in.Details != nil && utf8.RuneCountInString(*in.Details) > maxReportDetailsLen:
		return Report{}, false, invalidField("details", "must be at most 1000 characters")
	case in.TargetType == TargetTypeUser && in.TargetID == reporter:
		return Report{}, false, invalidField("target_id", "cannot report yourself")
	}
	var (
		out     Report
		created bool
		limited bool
	)
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		accountable, err := s.resolveTarget(ctx, reporter, in)
		if err != nil {
			return err
		}
		if err := s.repo.LockReporter(ctx, reporter); err != nil {
			return err
		}
		existing, found, err := s.repo.OpenReport(ctx, reporter, in.TargetType, in.TargetID)
		if err != nil || found {
			out = existing
			return err
		}
		now := s.clock.Now()
		n, err := s.repo.CountReportsSince(ctx, reporter, now.Add(-reportWindow))
		if err != nil {
			return err
		}
		if n >= reportsPerDay {
			limited = true
			return nil
		}
		out = Report{
			ID: uuid.Must(uuid.NewV7()), ReporterID: reporter, TargetType: in.TargetType, TargetID: in.TargetID,
			TargetUserID: accountable, Reason: in.Reason, Details: in.Details, Status: ReportStatusOpen, CreatedAt: now,
		}
		created = true
		return s.repo.InsertReport(ctx, out)
	})
	var appErr *apperrors.AppError
	switch {
	case stdErrors.Is(err, ErrUserNotFound):
		return Report{}, false, apperrors.NotFound("user not found")
	case stdErrors.Is(err, errTargetNotFound):
		return Report{}, false, apperrors.NotFound(in.TargetType + " not found")
	case stdErrors.As(err, &appErr):
		return Report{}, false, err
	case err != nil:
		return Report{}, false, apperrors.Internal("file report", err)
	case limited:
		return Report{}, false, apperrors.TooManyRequests("report limit reached; try again later")
	}
	return out, created, nil
}

// Reports lists reports for the admin queue.
func (s *Service) Reports(ctx context.Context, status string, limit int, cursor string) (ReportPage, error) {
	if status == "" {
		status = ReportStatusOpen
	}
	if status != ReportStatusOpen && status != ReportStatusActioned && status != ReportStatusDismiss {
		return ReportPage{}, invalidField("status", "must be one of: open, actioned, dismissed")
	}
	limit, err := pageLimit(limit, defaultReportsLimit, maxReportsLimit)
	if err != nil {
		return ReportPage{}, err
	}
	scope := pagecursor.Scope("reports", status)
	var pos reportPos
	ok, err := pagecursor.Decode(cursor, scope, &pos)
	if err != nil {
		return ReportPage{}, invalidField("cursor", "is invalid")
	}
	var after *reportPos
	if ok {
		after = &pos
	}
	rows, err := s.repo.ListReports(ctx, status, after, limit+1)
	if err != nil {
		return ReportPage{}, apperrors.Internal("list reports", err)
	}
	var page ReportPage
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[limit-1]
		page.NextCursor = pagecursor.Encode(scope, reportPos{At: last.CreatedAt.UnixMicro(), ID: last.ID})
	}
	page.Items = rows
	return page, nil
}

// Resolve closes an open report, suspending the target for suspend_user.
func (s *Service) Resolve(ctx context.Context, id uuid.UUID, action string, note *string) (Report, error) {
	status := map[string]string{ResolveDismiss: ReportStatusDismiss, ResolveSuspendUser: ReportStatusActioned}[action]
	if status == "" {
		return Report{}, invalidField("action", "must be one of: dismiss, suspend_user")
	}
	if note != nil && utf8.RuneCountInString(*note) > maxResolveNoteLen {
		return Report{}, invalidField("note", "must be at most 500 characters")
	}
	var out Report
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		now := s.clock.Now()
		rep, err := s.repo.ResolveReport(ctx, id, status, action, note, now)
		if err != nil {
			return err
		}
		out = rep
		if action == ResolveSuspendUser {
			reason := "report " + rep.ID.String() + ": " + rep.Reason
			return s.suspend(ctx, rep.TargetUserID, &reason, now)
		}
		return nil
	})
	switch {
	case stdErrors.Is(err, ErrReportNotFound):
		return Report{}, apperrors.NotFound("report not found")
	case stdErrors.Is(err, ErrReportResolved):
		return Report{}, apperrors.Conflict("report is already resolved")
	case stdErrors.Is(err, ErrUserNotFound):
		return Report{}, apperrors.NotFound("reported user no longer exists")
	case err != nil:
		return Report{}, apperrors.Internal("resolve report", err)
	}
	return out, nil
}

func (s *Service) suspend(ctx context.Context, userID uuid.UUID, reason *string, now time.Time) error {
	if err := s.repo.SetSuspended(ctx, userID, true, reason, now); err != nil {
		return err
	}
	_, err := s.revoker.RevokeUserSessions(ctx, userID, now)
	return err
}

// Suspend suspends the user and revokes all their sessions. Idempotent.
func (s *Service) Suspend(ctx context.Context, userID uuid.UUID, reason string) (UserState, error) {
	if n := utf8.RuneCountInString(reason); n == 0 || n > maxSuspendReasonLen {
		return UserState{}, invalidField("reason", "must be 1 to 500 characters")
	}
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		return s.suspend(ctx, userID, &reason, s.clock.Now())
	})
	if stdErrors.Is(err, ErrUserNotFound) {
		return UserState{}, apperrors.NotFound("user not found")
	}
	if err != nil {
		return UserState{}, apperrors.Internal("suspend user", err)
	}
	return UserState{ID: userID, Status: "suspended"}, nil
}

// Unsuspend reactivates the user. Revoked sessions stay revoked. Idempotent.
func (s *Service) Unsuspend(ctx context.Context, userID uuid.UUID) (UserState, error) {
	err := s.repo.SetSuspended(ctx, userID, false, nil, s.clock.Now())
	if stdErrors.Is(err, ErrUserNotFound) {
		return UserState{}, apperrors.NotFound("user not found")
	}
	if err != nil {
		return UserState{}, apperrors.Internal("unsuspend user", err)
	}
	return UserState{ID: userID, Status: "active"}, nil
}
