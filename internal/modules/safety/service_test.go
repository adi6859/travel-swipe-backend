package safety

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"

	"github.com/adi6859/travel-swipe-backend/internal/platform/database"
	"github.com/adi6859/travel-swipe-backend/internal/platform/database/dbtest"
	"github.com/adi6859/travel-swipe-backend/pkg/clock"
	apperrors "github.com/adi6859/travel-swipe-backend/pkg/errors"
)

// recordingHook records block side-effect calls and can fail them.
type recordingHook struct {
	calls [][2]uuid.UUID
	err   error
}

func (h *recordingHook) OnBlock(_ context.Context, blocker, blocked uuid.UUID, _ time.Time) error {
	h.calls = append(h.calls, [2]uuid.UUID{blocker, blocked})
	return h.err
}

type fixture struct {
	svc    *Service
	repo   *Repository
	hook   *recordingHook
	db     *sqlx.DB
	clk    *clock.MockClock
	phones int
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db := dbtest.Open(t)
	clk := &clock.MockClock{Current: time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)}
	repo := NewRepository(db)
	revoker := RevokerFunc(func(ctx context.Context, userID uuid.UUID, at time.Time) (int, error) {
		res, err := database.Conn(ctx, db).ExecContext(ctx,
			`UPDATE auth_sessions SET revoked_at = $2, revoke_reason = 'admin' WHERE user_id = $1 AND revoked_at IS NULL`, userID, at)
		if err != nil {
			return 0, err
		}
		n, err := res.RowsAffected()
		return int(n), err
	})
	hook := &recordingHook{}
	return &fixture{svc: NewService(repo, revoker, hook, database.NewTxManager(db), clk), repo: repo, hook: hook, db: db, clk: clk}
}

func (f *fixture) user(t *testing.T, name string) uuid.UUID {
	t.Helper()
	f.phones++
	id := uuid.Must(uuid.NewV7())
	_, err := f.db.Exec(`INSERT INTO users (id, phone_e164, phone_verified_at) VALUES ($1, $2, now())`, id, fmt.Sprintf("+9197%08d", f.phones))
	require.NoError(t, err)
	_, err = f.db.Exec(`INSERT INTO user_profiles (user_id, display_name) VALUES ($1, $2)`, id, name)
	require.NoError(t, err)
	return id
}

func (f *fixture) paused(t *testing.T, id uuid.UUID) bool {
	t.Helper()
	var p bool
	require.NoError(t, f.db.Get(&p, `SELECT `+MatchingPausedSQL("$1::uuid", "$2"), id, f.clk.Now()))
	return p
}

func strp(s string) *string { return &s }

func TestBlockLifecycle(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.user(t, "Asha"), f.user(t, "Bala")

	blk, created, err := f.svc.Block(ctx, a, b, strp("spam"))
	require.NoError(t, err)
	require.True(t, created)
	require.Equal(t, b, blk.UserID)
	f.clk.Advance(time.Minute)
	again, created, err := f.svc.Block(ctx, a, b, strp("other"))
	require.NoError(t, err)
	require.False(t, created, "already blocked")
	require.True(t, blk.BlockedAt.Equal(again.BlockedAt))
	require.Equal(t, "spam", *again.Reason, "first reason is kept")
	require.Equal(t, [][2]uuid.UUID{{a, b}, {a, b}}, f.hook.calls, "side effects are re-applied on every block")

	for _, pair := range [][2]uuid.UUID{{a, b}, {b, a}} {
		blocked, err := f.svc.EitherBlocked(ctx, pair[0], pair[1])
		require.NoError(t, err)
		require.True(t, blocked, "blocks apply both ways")
	}

	_, _, err = f.svc.Block(ctx, a, a, nil)
	require.True(t, apperrors.IsCode(err, apperrors.CodeInvalid))
	require.Contains(t, apperrors.Details(err), "user_id")
	_, _, err = f.svc.Block(ctx, a, uuid.New(), nil)
	require.True(t, apperrors.IsCode(err, apperrors.CodeNotFound))
	long := string(make([]rune, 201))
	_, _, err = f.svc.Block(ctx, a, b, &long)
	require.True(t, apperrors.IsCode(err, apperrors.CodeInvalid))

	require.NoError(t, f.svc.Unblock(ctx, a, b))
	require.NoError(t, f.svc.Unblock(ctx, a, b), "unblock twice")
	blocked, err := f.svc.EitherBlocked(ctx, a, b)
	require.NoError(t, err)
	require.False(t, blocked)
}

func TestListBlocksPagingAndDeletedUsers(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	me := f.user(t, "Me")
	var targets []uuid.UUID
	for _, name := range []string{"One", "Two", "Three"} {
		id := f.user(t, name)
		targets = append(targets, id)
		_, _, err := f.svc.Block(ctx, me, id, nil)
		require.NoError(t, err)
		f.clk.Advance(time.Minute)
	}
	_, err := f.db.Exec(`UPDATE users SET deleted_at = now() WHERE id = $1`, targets[2])
	require.NoError(t, err)

	first, err := f.svc.Blocks(ctx, me, 2, "")
	require.NoError(t, err)
	require.Len(t, first.Items, 2)
	require.Equal(t, targets[2], first.Items[0].UserID, "newest first")
	require.Nil(t, first.Items[0].Profile, "deleted users have no card")
	require.Equal(t, "Two", first.Items[1].Profile.DisplayName)

	second, err := f.svc.Blocks(ctx, me, 2, first.NextCursor)
	require.NoError(t, err)
	require.Len(t, second.Items, 1)
	require.Equal(t, targets[0], second.Items[0].UserID)
	require.Empty(t, second.NextCursor)

	_, err = f.svc.Blocks(ctx, targets[0], 2, first.NextCursor)
	require.True(t, apperrors.IsCode(err, apperrors.CodeInvalid), "cursor is caller-bound")
	_, err = f.svc.Blocks(ctx, me, 51, "")
	require.True(t, apperrors.IsCode(err, apperrors.CodeInvalid))
}

func TestBlockCap(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	me, target := f.user(t, "Me"), f.user(t, "Target")
	_, err := f.db.Exec(`
		WITH extra AS (
		    INSERT INTO users (id, phone_e164, phone_verified_at)
		    SELECT gen_random_uuid(), '+9196' || lpad(g::text, 8, '0'), now() FROM generate_series(1, $2::int) g
		    RETURNING id
		)
		INSERT INTO user_blocks (blocker_id, blocked_id, created_at) SELECT $1, id, now() FROM extra`, me, maxBlocks)
	require.NoError(t, err)
	_, _, err = f.svc.Block(ctx, me, target, nil)
	require.True(t, apperrors.IsCode(err, apperrors.CodeConflict))
}

func TestBlockRollsBackWhenHookFails(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.user(t, "Asha"), f.user(t, "Bala")
	f.hook.err = fmt.Errorf("boom")

	_, _, err := f.svc.Block(ctx, a, b, nil)
	require.Equal(t, apperrors.CodeInternal, apperrors.CodeOf(err))
	blocked, err := f.svc.EitherBlocked(ctx, a, b)
	require.NoError(t, err)
	require.False(t, blocked, "block and side effects commit together")
}

func TestReportsDedupeAndDailyLimit(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	reporter, target := f.user(t, "R"), f.user(t, "T")
	in := ReportInput{TargetType: TargetTypeUser, TargetID: target, Reason: "harassment"}

	first, created, err := f.svc.Report(ctx, reporter, in)
	require.NoError(t, err)
	require.True(t, created)
	require.Equal(t, ReportStatusOpen, first.Status)
	dup, created, err := f.svc.Report(ctx, reporter, in)
	require.NoError(t, err)
	require.False(t, created)
	require.Equal(t, first.ID, dup.ID)

	for _, tc := range []struct {
		in    ReportInput
		field string
	}{
		{ReportInput{TargetType: "crew", TargetID: target, Reason: "spam"}, "target_type"},
		{ReportInput{TargetType: "user", TargetID: target, Reason: "rude"}, "reason"},
		{ReportInput{TargetType: "user", TargetID: target, Reason: "spam", Details: strp(string(make([]rune, 1001)))}, "details"},
		{ReportInput{TargetType: "user", TargetID: reporter, Reason: "spam"}, "target_id"},
	} {
		_, _, err := f.svc.Report(ctx, reporter, tc.in)
		require.True(t, apperrors.IsCode(err, apperrors.CodeInvalid), tc.field)
		require.Contains(t, apperrors.Details(err), tc.field)
	}
	_, _, err = f.svc.Report(ctx, reporter, ReportInput{TargetType: "user", TargetID: uuid.New(), Reason: "spam"})
	require.True(t, apperrors.IsCode(err, apperrors.CodeNotFound))

	for i := 1; i < reportsPerDay; i++ {
		_, created, err := f.svc.Report(ctx, reporter, ReportInput{TargetType: "user", TargetID: f.user(t, "x"), Reason: "spam"})
		require.NoError(t, err)
		require.True(t, created)
	}
	_, _, err = f.svc.Report(ctx, reporter, ReportInput{TargetType: "user", TargetID: f.user(t, "y"), Reason: "spam"})
	require.True(t, apperrors.IsCode(err, apperrors.CodeTooManyRequests))
	_, created, err = f.svc.Report(ctx, reporter, in)
	require.NoError(t, err, "a duplicate is not a new filing")
	require.False(t, created)

	f.clk.Advance(reportWindow + time.Second)
	_, _, err = f.svc.Report(ctx, reporter, ReportInput{TargetType: "user", TargetID: f.user(t, "z"), Reason: "spam"})
	require.NoError(t, err, "the limit is a rolling 24 hours")
}

func TestPauseAfterThreeReportersAndLiftOnResolve(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	target := f.user(t, "T")
	var reports []Report
	for i := 0; i < 3; i++ {
		require.False(t, f.paused(t, target), "fewer than three reporters")
		rep, _, err := f.svc.Report(ctx, f.user(t, "R"), ReportInput{TargetType: "user", TargetID: target, Reason: "scam"})
		require.NoError(t, err)
		reports = append(reports, rep)
	}
	require.True(t, f.paused(t, target))

	queue, err := f.svc.Reports(ctx, "", 0, "")
	require.NoError(t, err)
	require.Len(t, queue.Items, 3)
	require.Equal(t, reports[0].ID, queue.Items[0].ID, "oldest open first")
	require.Equal(t, 3, queue.Items[0].TargetOpenReports)

	resolved, err := f.svc.Resolve(ctx, reports[0].ID, ResolveDismiss, strp("no evidence"))
	require.NoError(t, err)
	require.Equal(t, ReportStatusDismiss, resolved.Status)
	require.False(t, f.paused(t, target), "two open reporters no longer pause")

	_, err = f.svc.Resolve(ctx, reports[0].ID, ResolveDismiss, nil)
	require.True(t, apperrors.IsCode(err, apperrors.CodeConflict))
	_, err = f.svc.Resolve(ctx, uuid.New(), ResolveDismiss, nil)
	require.True(t, apperrors.IsCode(err, apperrors.CodeNotFound))
	_, err = f.svc.Resolve(ctx, reports[1].ID, "ban", nil)
	require.True(t, apperrors.IsCode(err, apperrors.CodeInvalid))

	dismissed, err := f.svc.Reports(ctx, ReportStatusDismiss, 0, "")
	require.NoError(t, err)
	require.Len(t, dismissed.Items, 1)
	_, err = f.svc.Reports(ctx, "closed", 0, "")
	require.True(t, apperrors.IsCode(err, apperrors.CodeInvalid))
}

func TestPauseIgnoresReportsOnOwnedObjects(t *testing.T) {
	f := newFixture(t)
	owner := f.user(t, "Owner")
	for i := 0; i < 3; i++ {
		_, err := f.db.Exec(`INSERT INTO user_reports (id, reporter_id, target_type, target_id, target_user_id, reason, created_at)
			VALUES ($1, $2, 'crew', $3, $4, 'scam', $5)`, uuid.New(), f.user(t, "R"), uuid.New(), owner, f.clk.Now())
		require.NoError(t, err)
	}
	require.False(t, f.paused(t, owner), "crew reports go to the moderation queue only")
}

func TestPauseIgnoresOldReports(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	target := f.user(t, "T")
	for i := 0; i < 3; i++ {
		_, _, err := f.svc.Report(ctx, f.user(t, "R"), ReportInput{TargetType: "user", TargetID: target, Reason: "spam"})
		require.NoError(t, err)
	}
	f.clk.Advance(8 * 24 * time.Hour)
	require.False(t, f.paused(t, target), "only reports from the last 7 days count")
}

func TestSuspendRevokesSessionsAndUnsuspend(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u := f.user(t, "U")
	for i := 0; i < 2; i++ {
		_, err := f.db.Exec(`INSERT INTO auth_sessions (id, user_id, expires_at) VALUES ($1, $2, now() + interval '1 day')`, uuid.Must(uuid.NewV7()), u)
		require.NoError(t, err)
	}

	state, err := f.svc.Suspend(ctx, u, "fake profile")
	require.NoError(t, err)
	require.Equal(t, "suspended", state.Status)
	var status string
	var live int
	require.NoError(t, f.db.Get(&status, `SELECT status FROM users WHERE id = $1`, u))
	require.NoError(t, f.db.Get(&live, `SELECT count(*) FROM auth_sessions WHERE user_id = $1 AND revoked_at IS NULL`, u))
	require.Equal(t, "suspended", status)
	require.Zero(t, live)
	_, err = f.svc.Suspend(ctx, u, "again")
	require.NoError(t, err, "idempotent")

	state, err = f.svc.Unsuspend(ctx, u)
	require.NoError(t, err)
	require.Equal(t, "active", state.Status)
	_, err = f.svc.Unsuspend(ctx, u)
	require.NoError(t, err)
	require.NoError(t, f.db.Get(&live, `SELECT count(*) FROM auth_sessions WHERE user_id = $1 AND revoked_at IS NULL`, u))
	require.Zero(t, live, "sessions are not restored")

	_, err = f.svc.Suspend(ctx, uuid.New(), "x")
	require.True(t, apperrors.IsCode(err, apperrors.CodeNotFound))
	_, err = f.svc.Suspend(ctx, u, "")
	require.True(t, apperrors.IsCode(err, apperrors.CodeInvalid))
}

func TestResolveWithSuspension(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	target := f.user(t, "T")
	rep, _, err := f.svc.Report(ctx, f.user(t, "R"), ReportInput{TargetType: "user", TargetID: target, Reason: "underage"})
	require.NoError(t, err)
	resolved, err := f.svc.Resolve(ctx, rep.ID, ResolveSuspendUser, nil)
	require.NoError(t, err)
	require.Equal(t, ReportStatusActioned, resolved.Status)
	var status string
	require.NoError(t, f.db.Get(&status, `SELECT status FROM users WHERE id = $1`, target))
	require.Equal(t, "suspended", status)
}
