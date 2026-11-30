package crews

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/adi6859/travel-swipe-backend/internal/modules/safety"
	"github.com/adi6859/travel-swipe-backend/internal/platform/database"
	"github.com/adi6859/travel-swipe-backend/internal/testutil/tripfixture"
	apperrors "github.com/adi6859/travel-swipe-backend/pkg/errors"
)

// ist returns the UTC instant of the given IST wall-clock time.
func ist(year int, month time.Month, day, hour, minute, sec int) time.Time {
	return time.Date(year, month, day, hour, minute, sec, 0, time.FixedZone("IST", 5*3600+1800)).UTC()
}

func (f *fixture) sweep(t *testing.T) Swept {
	t.Helper()
	n, err := f.svc.Sweep(context.Background())
	require.NoError(t, err)
	return n
}

func TestSweeperArchivesFinishedCrews(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner, member, asha, friend := f.woman(t, "Owner"), f.woman(t, "Member"), f.woman(t, "Asha"), f.woman(t, "Friend")
	dep := f.create(t, owner, depInput(t, f, "kk-dec12")).Crew.ID
	f.join(t, dep, member, RoleMember)
	closed := f.create(t, owner, depInput(t, f, "kk-dec12")).Crew.ID
	closedStatus := StatusClosed
	_, err := f.svc.Update(ctx, owner, closed, Update{Status: &closedStatus})
	require.NoError(t, err)
	month := f.create(t, owner, monthInput(f, "2026-12")).Crew.ID
	gone := f.create(t, owner, depInput(t, f, "kk-dec12")).Crew.ID
	require.NoError(t, f.svc.Disband(ctx, owner, gone))

	f.clk.Current = ist(2026, 12, 18, 9, 0, 0)
	_, _, err = f.svc.RequestJoin(ctx, asha, dep, nil)
	requireCode(t, err, apperrors.CodeConflict, "a finished trip takes no new members before it is archived")

	f.clk.Current = ist(2026, 12, 24, 23, 59, 59)
	require.Zero(t, f.sweep(t).Archived, "seven full days after the end date have not passed yet")
	f.clk.Current = ist(2026, 12, 25, 0, 0, 0)
	require.Equal(t, Swept{Archived: 2}, f.sweep(t))
	for id, want := range map[uuid.UUID]string{dep: StatusArchived, closed: StatusArchived, month: StatusOpen, gone: StatusDisbanded} {
		require.Equal(t, want, f.storedStatus(t, "crews", id))
	}
	require.Zero(t, f.sweep(t).Archived, "archiving is done once")

	_, _, err = f.svc.RequestJoin(ctx, asha, dep, nil)
	requireCode(t, err, apperrors.CodeConflict, "request to an archived crew")
	requireCode(t, f.svc.Leave(ctx, member, dep), apperrors.CodeConflict, "leave an archived crew")
	requireCode(t, f.svc.Remove(ctx, owner, dep, member), apperrors.CodeConflict, "remove from an archived crew")
	name := "Renamed"
	_, err = f.svc.Update(ctx, owner, dep, Update{Name: &name})
	requireCode(t, err, apperrors.CodeConflict, "edit an archived crew")
	requireCode(t, f.svc.Disband(ctx, owner, dep), apperrors.CodeConflict, "disband an archived crew")

	v, err := f.svc.Get(ctx, member, dep)
	require.NoError(t, err, "members keep read access")
	require.Equal(t, StatusArchived, v.Crew.Status())
	require.Len(t, v.Members, 2)
	past, err := f.svc.ListMine(ctx, member, WhenPast, 0, "")
	require.NoError(t, err)
	require.Len(t, past.Items, 1)
	require.Equal(t, dep, past.Items[0].Crew.ID)

	f.clk.Current = ist(2026, 12, 30, 12, 0, 0)
	r := f.requestJoin(t, month, asha)
	f.connect(t, owner, friend)
	inv, _, err := f.svc.Invite(ctx, owner, month, friend)
	require.NoError(t, err)
	f.clk.Current = ist(2027, 1, 8, 0, 0, 0)
	require.Equal(t, Swept{Archived: 1}, f.sweep(t), "archiving expires the crew's requests and invites itself")
	require.Equal(t, StatusExpired, f.storedStatus(t, "crew_join_requests", r.ID))
	require.Equal(t, StatusExpired, f.storedStatus(t, "crew_invites", inv.ID))
}

func TestArchiveFollowsDepartureDates(t *testing.T) {
	f := newFixture(t)
	owner := f.woman(t, "Owner")
	moved := f.create(t, owner, depInput(t, f, "kk-dec12")).Crew.ID
	removed := f.create(t, owner, depInput(t, f, "kk-dec19")).Crew.ID
	_, err := f.db.Exec(`UPDATE trip_departures SET start_date = '2026-12-23', end_date = '2026-12-28' WHERE id = $1`,
		tripfixture.Departure(t, f.db, "kk-dec12"))
	require.NoError(t, err)
	_, err = f.db.Exec(`UPDATE trip_departures SET end_date = '2027-01-20', removed_at = $2 WHERE id = $1`,
		tripfixture.Departure(t, f.db, "kk-dec19"), f.clk.Now())
	require.NoError(t, err)

	f.clk.Current = ist(2026, 12, 25, 0, 0, 0)
	require.Zero(t, f.sweep(t).Archived, "the moved departure ends later than the stored date")
	f.clk.Current = ist(2027, 1, 1, 0, 0, 0)
	require.Equal(t, 1, f.sweep(t).Archived)
	require.Equal(t, StatusArchived, f.storedStatus(t, "crews", removed), "a removed departure leaves the stored dates")
	require.Equal(t, StatusOpen, f.storedStatus(t, "crews", moved))
	f.clk.Current = ist(2027, 1, 5, 0, 0, 0)
	require.Equal(t, 1, f.sweep(t).Archived)
	require.Equal(t, StatusArchived, f.storedStatus(t, "crews", moved))
}

func TestSweeperPersistsExpiry(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner, asha, friend := f.woman(t, "Owner"), f.woman(t, "Asha"), f.woman(t, "Friend")
	crew := f.create(t, owner, depInput(t, f, "kk-dec12")).Crew.ID
	f.connect(t, owner, friend)
	inv, _, err := f.svc.Invite(ctx, owner, crew, friend)
	require.NoError(t, err)
	f.clk.Advance(time.Minute)
	r, _, err := f.svc.RequestJoin(ctx, asha, crew, nil)
	require.NoError(t, err)

	f.clk.Current = r.ExpiresAt.Add(-time.Second)
	require.Equal(t, Swept{Expired: 1}, f.sweep(t), "only the invite is overdue")
	require.Equal(t, StatusExpired, f.storedStatus(t, "crew_invites", inv.ID))
	require.Equal(t, StatusPending, f.storedStatus(t, "crew_join_requests", r.ID))

	f.clk.Current = r.ExpiresAt
	tx, err := f.db.Beginx()
	require.NoError(t, err)
	_, err = tx.Exec(`SELECT pg_advisory_xact_lock(hashtext($1))`, sweeperLockKey)
	require.NoError(t, err)
	require.Equal(t, Swept{}, f.sweep(t), "another instance holds the sweeper lock")
	require.NoError(t, tx.Rollback())

	require.Equal(t, Swept{Expired: 1}, f.sweep(t))
	require.Equal(t, StatusExpired, f.storedStatus(t, "crew_join_requests", r.ID))
	again, created, err := f.svc.RequestJoin(ctx, asha, crew, nil)
	require.NoError(t, err)
	require.True(t, created, "an expired request does not block a new one")
	require.NotEqual(t, r.ID, again.ID)
}

type noBlockHook struct{}

func (noBlockHook) OnBlock(context.Context, uuid.UUID, uuid.UUID, time.Time) error { return nil }

func (f *fixture) safety() *safety.Service {
	revoker := safety.RevokerFunc(func(context.Context, uuid.UUID, time.Time) (int, error) { return 0, nil })
	svc := safety.NewService(safety.NewRepository(f.db), revoker, noBlockHook{}, database.NewTxManager(f.db), f.clk)
	svc.RegisterTarget(safety.TargetTypeCrew, f.svc)
	return svc
}

func TestReportCrew(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	reports := f.safety()
	owner, member, extra := f.woman(t, "Owner"), f.woman(t, "Member"), f.woman(t, "Extra")
	in := depInput(t, f, "kk-dec12")
	in.WomenOnly = true
	crew := f.create(t, owner, in).Crew.ID
	f.join(t, crew, member, RoleMember)
	f.join(t, crew, extra, RoleMember)
	report := func(reporter, target uuid.UUID) (safety.Report, error) {
		r, _, err := reports.Report(ctx, reporter, safety.ReportInput{TargetType: safety.TargetTypeCrew, TargetID: target, Reason: "scam"})
		return r, err
	}

	stranger := f.woman(t, "Stranger")
	r, err := report(stranger, crew)
	require.NoError(t, err)
	require.Equal(t, safety.TargetTypeCrew, r.TargetType)
	require.Equal(t, crew, r.TargetID)
	require.Equal(t, owner, r.TargetUserID, "crew reports are attributed to the owner")

	_, err = report(f.man(t, "Ravi"), crew)
	requireCode(t, err, apperrors.CodeNotFound, "a crew the reporter cannot see")
	_, err = report(stranger, uuid.Must(uuid.NewV7()))
	requireCode(t, err, apperrors.CodeNotFound, "an unknown crew")
	_, err = report(owner, crew)
	requireCode(t, err, apperrors.CodeInvalid, "reporting your own crew")
	require.Contains(t, apperrors.Details(err), "target_id")

	_, err = report(member, crew)
	require.NoError(t, err)
	_, err = report(f.woman(t, "Third"), crew)
	require.NoError(t, err)
	var paused bool
	require.NoError(t, f.db.Get(&paused, `SELECT `+safety.MatchingPausedSQL("$1::uuid", "$2"), owner, f.clk.Now()))
	require.False(t, paused, "three crew reports do not pause the owner's matching")

	require.NoError(t, f.svc.Disband(ctx, owner, crew))
	r, err = report(extra, crew)
	require.NoError(t, err, "people in a crew when it was disbanded can still report it")
	require.Equal(t, owner, r.TargetUserID)
	_, err = report(f.woman(t, "Late"), crew)
	requireCode(t, err, apperrors.CodeNotFound)
}
