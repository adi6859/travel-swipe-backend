package crews

import (
	"context"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"

	"github.com/adi6859/travel-swipe-backend/internal/platform/database"
	"github.com/adi6859/travel-swipe-backend/internal/platform/database/dbtest"
	"github.com/adi6859/travel-swipe-backend/internal/testutil/tripfixture"
	"github.com/adi6859/travel-swipe-backend/pkg/clock"
	apperrors "github.com/adi6859/travel-swipe-backend/pkg/errors"
)

type fixture struct {
	svc *Service
	db  *sqlx.DB
	clk *clock.MockClock
	kk  uuid.UUID
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db := dbtest.Open(t)
	clk := &clock.MockClock{Current: tripfixture.Now}
	tripfixture.Seed(t, db, clk)
	svc := NewService(NewRepository(db), database.NewTxManager(db), clk)
	return &fixture{svc: svc, db: db, clk: clk, kk: tripfixture.Trip(t, db, "kk")}
}

// woman is 30 at the fixture clock.
func (f *fixture) woman(t *testing.T, name string) uuid.UUID {
	return tripfixture.User(t, f.db, tripfixture.Person{Name: name, DOB: "1996-06-15", Gender: "female"})
}

func (f *fixture) man(t *testing.T, name string) uuid.UUID {
	return tripfixture.User(t, f.db, tripfixture.Person{Name: name, DOB: "1996-06-15", Gender: "male"})
}

func depInput(t *testing.T, f *fixture, dep string) Input {
	id := tripfixture.Departure(t, f.db, dep)
	return Input{TripID: f.kk, DepartureID: &id, Name: "Snow crew", Capacity: 6, JoinPolicy: PolicyRequest}
}

func monthInput(f *fixture, month string) Input {
	return Input{TripID: f.kk, Month: &month, Name: "Month crew", Capacity: 6, JoinPolicy: PolicyRequest}
}

func (f *fixture) create(t *testing.T, owner uuid.UUID, in Input) View {
	t.Helper()
	v, err := f.svc.Create(context.Background(), owner, in)
	require.NoError(t, err)
	return v
}

// join adds an active member directly; admission flows arrive with membership.
func (f *fixture) join(t *testing.T, crew, user uuid.UUID, role string) {
	t.Helper()
	_, err := f.db.Exec(`INSERT INTO crew_members (id, crew_id, user_id, role, joined_at) VALUES ($1, $2, $3, $4, $5)`,
		uuid.Must(uuid.NewV7()), crew, user, role, f.clk.Now())
	require.NoError(t, err)
	f.clk.Advance(time.Second)
}

func (f *fixture) leave(t *testing.T, crew, user uuid.UUID, reason string) {
	t.Helper()
	_, err := f.db.Exec(`UPDATE crew_members SET left_at = $3, exit_reason = $4 WHERE crew_id = $1 AND user_id = $2 AND left_at IS NULL`,
		crew, user, f.clk.Now(), reason)
	require.NoError(t, err)
}

func (f *fixture) block(t *testing.T, blocker, blocked uuid.UUID) {
	t.Helper()
	_, err := f.db.Exec(`INSERT INTO user_blocks (blocker_id, blocked_id, created_at) VALUES ($1, $2, $3)`, blocker, blocked, f.clk.Now())
	require.NoError(t, err)
}

func (f *fixture) request(t *testing.T, crew, user uuid.UUID) {
	t.Helper()
	now := f.clk.Now()
	_, err := f.db.Exec(`INSERT INTO crew_join_requests (id, crew_id, user_id, created_at, expires_at) VALUES ($1, $2, $3, $4, $5)`,
		uuid.Must(uuid.NewV7()), crew, user, now, now.Add(14*24*time.Hour))
	require.NoError(t, err)
}

func (f *fixture) invite(t *testing.T, crew, invitee, inviter uuid.UUID) {
	t.Helper()
	now := f.clk.Now()
	_, err := f.db.Exec(`INSERT INTO crew_invites (id, crew_id, invitee_id, inviter_id, created_at, expires_at) VALUES ($1, $2, $3, $4, $5, $6)`,
		uuid.Must(uuid.NewV7()), crew, invitee, inviter, now, now.Add(14*24*time.Hour))
	require.NoError(t, err)
}

func (f *fixture) discover(t *testing.T, caller uuid.UUID, q DiscoverQuery) []uuid.UUID {
	t.Helper()
	if q.TripID == uuid.Nil {
		q.TripID = f.kk
	}
	page, err := f.svc.Discover(context.Background(), caller, q)
	require.NoError(t, err)
	ids := make([]uuid.UUID, len(page.Items))
	for i, v := range page.Items {
		ids[i] = v.Crew.ID
	}
	return ids
}

func requireCode(t *testing.T, err error, code apperrors.Code, msg ...any) {
	t.Helper()
	require.Error(t, err, msg...)
	require.Equal(t, code, apperrors.CodeOf(err), "%v: %s", msg, err)
}

func TestCreateForDeparture(t *testing.T) {
	f := newFixture(t)
	owner := f.woman(t, "Asha")
	v := f.create(t, owner, depInput(t, f, "kk-dec12"))
	require.Equal(t, StatusOpen, v.Crew.Status())
	require.Equal(t, 1, v.Crew.MemberCount)
	require.Equal(t, 5, v.Crew.SpotsLeft())
	require.Equal(t, RoleOwner, v.MyRole)
	require.Equal(t, "2026-12-12", v.Crew.StartDate.Format(dateLayout))
	require.Equal(t, "2026-12-17", v.Crew.EndDate.Format(dateLayout))
	require.Equal(t, "Kedarkantha Trip", v.Crew.TripTitle)
	require.Len(t, v.Members, 1)
	require.Equal(t, owner, v.Members[0].Traveller.UserID)
	require.NotNil(t, v.Owner)

	m := f.create(t, owner, monthInput(f, "2027-02"))
	require.Equal(t, "2027-02-01", m.Crew.StartDate.Format(dateLayout))
	require.Equal(t, "2027-02-28", m.Crew.EndDate.Format(dateLayout))
	require.Equal(t, "2027-02", m.Crew.Month.Format(monthLayout))
}

func TestCreateInvalidFields(t *testing.T) {
	f := newFixture(t)
	owner := f.woman(t, "Asha")
	ctx := context.Background()

	in := depInput(t, f, "kk-dec12")
	month := "2026-12"
	in.Capacity, in.Name, in.Month = 1, "ab", &month
	_, err := f.svc.Create(ctx, owner, in)
	requireCode(t, err, apperrors.CodeInvalid)
	require.Equal(t, []string{"capacity", "departure_id", "name"}, sortedKeys(apperrors.Details(err)))

	in = monthInput(f, "2026-09")
	in.Capacity, in.JoinPolicy = 21, "open"
	low, high := 40, 30
	in.MinAge, in.MaxAge = &low, &high
	_, err = f.svc.Create(ctx, owner, in)
	require.Equal(t, []string{"capacity", "join_policy", "max_age", "month"}, sortedKeys(apperrors.Details(err)))

	in = monthInput(f, "Dec 2026")
	_, err = f.svc.Create(ctx, owner, in)
	require.Equal(t, map[string]string{"month": "must be YYYY-MM"}, apperrors.Details(err))

	in = depInput(t, f, "gk-jan")
	_, err = f.svc.Create(ctx, owner, in)
	require.Contains(t, apperrors.Details(err), "departure_id", "departure of another trip")

	in = monthInput(f, "2026-12")
	in.TripID = uuid.Must(uuid.NewV7())
	_, err = f.svc.Create(ctx, owner, in)
	require.Contains(t, apperrors.Details(err), "trip_id")
}

func sortedKeys(m map[string]string) []string {
	return slices.Sorted(maps.Keys(m))
}

func TestCreatorMustSatisfyRules(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	incomplete := tripfixture.User(t, f.db, tripfixture.Person{Name: "Nia"})
	_, err := f.svc.Create(ctx, incomplete, monthInput(f, "2026-12"))
	requireCode(t, err, apperrors.CodeConflict)
	require.Equal(t, ReasonProfileIncomplete, apperrors.Details(err)["reason"])

	in := monthInput(f, "2026-12")
	in.WomenOnly = true
	_, err = f.svc.Create(ctx, f.man(t, "Ravi"), in)
	requireCode(t, err, apperrors.CodeForbidden)
	require.Equal(t, ReasonWomenOnly, apperrors.Details(err)["reason"])

	older := tripfixture.User(t, f.db, tripfixture.Person{Name: "Kavya", DOB: "1991-03-01", Gender: "female"})
	in = monthInput(f, "2026-12")
	thirty := 30
	in.MaxAge = &thirty
	_, err = f.svc.Create(ctx, older, in)
	requireCode(t, err, apperrors.CodeForbidden)
	require.Equal(t, ReasonAgeRange, apperrors.Details(err)["reason"])
}

func TestOwnedCrewCap(t *testing.T) {
	f := newFixture(t)
	owner := f.woman(t, "Asha")
	var first View
	for i := range maxOwnedCrews {
		v := f.create(t, owner, monthInput(f, "2026-12"))
		if i == 0 {
			first = v
		}
	}
	_, err := f.svc.Create(context.Background(), owner, monthInput(f, "2026-12"))
	requireCode(t, err, apperrors.CodeConflict)
	require.Equal(t, ReasonOwnedLimit, apperrors.Details(err)["reason"])

	require.NoError(t, f.svc.Disband(context.Background(), owner, first.Crew.ID))
	f.create(t, owner, monthInput(f, "2026-12"))
}

func TestDiscoverHidesIneligibleCrews(t *testing.T) {
	f := newFixture(t)
	owner, member, man, stranger := f.woman(t, "Asha"), f.woman(t, "Bela"), f.man(t, "Ravi"), f.woman(t, "Chitra")

	open := f.create(t, owner, depInput(t, f, "kk-dec12")).Crew.ID
	womenIn := depInput(t, f, "kk-dec19")
	womenIn.WomenOnly = true
	women := f.create(t, owner, womenIn).Crew.ID
	inviteIn := monthInput(f, "2027-01")
	inviteIn.JoinPolicy = PolicyInviteOnly
	f.create(t, owner, inviteIn)
	closed := f.create(t, f.woman(t, "Deepa"), monthInput(f, "2026-12")).Crew.ID
	_, err := f.svc.Update(context.Background(), f.ownerOf(t, closed), closed, Update{Status: ptr(StatusClosed)})
	require.NoError(t, err)

	require.ElementsMatch(t, []uuid.UUID{open, women}, f.discover(t, stranger, DiscoverQuery{}))
	require.Equal(t, []uuid.UUID{open}, f.discover(t, man, DiscoverQuery{}), "women-only crews are hidden from men")

	f.join(t, open, member, RoleMember)
	f.block(t, stranger, member)
	require.Equal(t, []uuid.UUID{women}, f.discover(t, stranger, DiscoverQuery{}), "a block with any member hides the crew")
	f.block(t, owner, man)
	require.Empty(t, f.discover(t, man, DiscoverQuery{}), "blocks work in both directions")

	page, err := f.svc.Discover(context.Background(), member, DiscoverQuery{TripID: f.kk})
	require.NoError(t, err)
	require.Len(t, page.Items, 2)
	for _, v := range page.Items {
		if v.Crew.ID == open {
			require.Equal(t, RoleMember, v.MyRole, "members see their own crew with their role")
		}
	}

	f.leave(t, open, member, ReasonRemoved)
	require.NotContains(t, f.discover(t, member, DiscoverQuery{}), open, "removed users no longer see the crew")
}

func (f *fixture) ownerOf(t *testing.T, crew uuid.UUID) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	require.NoError(t, f.db.Get(&id, `SELECT user_id FROM crew_members WHERE crew_id = $1 AND role = 'owner' AND left_at IS NULL`, crew))
	return id
}

func ptr[T any](v T) *T { return &v }

func TestDiscoverOrderFiltersAndCursor(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	caller := f.woman(t, "Asha")
	dec19 := tripfixture.Departure(t, f.db, "kk-dec19")
	_, err := f.db.Exec(`
		INSERT INTO trip_plans (id, user_id, trip_id, departure_id, start_date, end_date, stage, visible, created_at, updated_at)
		VALUES ($1, $2, $3, $4, '2026-12-19', '2026-12-24', 'interested', false, $5, $5)`,
		uuid.Must(uuid.NewV7()), caller, f.kk, dec19, f.clk.Now())
	require.NoError(t, err)

	mk := func(in Input, capacity int) uuid.UUID {
		in.Capacity = capacity
		id := f.create(t, f.woman(t, "Owner"), in).Crew.ID
		f.clk.Advance(time.Minute)
		return id
	}
	oldDec12 := mk(depInput(t, f, "kk-dec12"), 6)
	fullDec19 := mk(depInput(t, f, "kk-dec19"), 2)
	f.join(t, fullDec19, f.woman(t, "Filler"), RoleMember)
	sameDep := mk(depInput(t, f, "kk-dec19"), 6)
	jan := mk(monthInput(f, "2027-01"), 6)
	newDec12 := mk(depInput(t, f, "kk-dec12"), 6)
	fullJan := mk(depInput(t, f, "kk-jan09"), 2)
	f.join(t, fullJan, f.woman(t, "Filler"), RoleMember)

	want := []uuid.UUID{sameDep, fullDec19, newDec12, jan, oldDec12, fullJan}
	require.Equal(t, want, f.discover(t, caller, DiscoverQuery{}),
		"plan departure first, then crews with spots, then newest")

	var got []uuid.UUID
	cursor := ""
	for {
		page, err := f.svc.Discover(ctx, caller, DiscoverQuery{TripID: f.kk, Limit: 4, Cursor: cursor})
		require.NoError(t, err)
		for _, v := range page.Items {
			got = append(got, v.Crew.ID)
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	require.Equal(t, want, got, "pages concatenate to the full ordering")

	page, err := f.svc.Discover(ctx, caller, DiscoverQuery{TripID: f.kk, Limit: 1})
	require.NoError(t, err)
	_, err = f.svc.Discover(ctx, caller, DiscoverQuery{TripID: f.kk, Month: "2027-01", Cursor: page.NextCursor})
	requireCode(t, err, apperrors.CodeInvalid)
	_, err = f.svc.Discover(ctx, f.woman(t, "Other"), DiscoverQuery{TripID: f.kk, Cursor: page.NextCursor})
	requireCode(t, err, apperrors.CodeInvalid)

	dec12 := tripfixture.Departure(t, f.db, "kk-dec12")
	require.Equal(t, []uuid.UUID{newDec12, oldDec12}, f.discover(t, caller, DiscoverQuery{DepartureID: &dec12}))
	require.Equal(t, []uuid.UUID{jan, fullJan}, f.discover(t, caller, DiscoverQuery{Month: "2027-01"}),
		"month filter matches crews starting in that month")
	_, err = f.svc.Discover(ctx, caller, DiscoverQuery{TripID: f.kk, DepartureID: &dec12, Month: "2027-01"})
	requireCode(t, err, apperrors.CodeInvalid)
	_, err = f.svc.Discover(ctx, caller, DiscoverQuery{TripID: uuid.Must(uuid.NewV7())})
	requireCode(t, err, apperrors.CodeNotFound)

	f.clk.Current = time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	require.NotContains(t, f.discover(t, caller, DiscoverQuery{}), oldDec12, "crews whose dates are over are not listed")
}

func TestViewProjection(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner, member, stranger := f.woman(t, "Asha"), f.woman(t, "Bela"), f.woman(t, "Chitra")
	crew := f.create(t, owner, depInput(t, f, "kk-dec12")).Crew.ID
	f.join(t, crew, member, RoleMember)

	v, err := f.svc.Get(ctx, stranger, crew)
	require.NoError(t, err)
	require.Nil(t, v.Members, "non-members get no member list")
	require.NotNil(t, v.Owner)
	require.Equal(t, owner, v.Owner.UserID)
	require.Equal(t, 2, v.Crew.MemberCount)
	require.Empty(t, v.MyRole)

	v, err = f.svc.Get(ctx, member, crew)
	require.NoError(t, err)
	require.Len(t, v.Members, 2)
	require.Equal(t, RoleOwner, v.Members[0].Role)
	require.Equal(t, RoleMember, v.MyRole)

	inviteIn := monthInput(f, "2027-01")
	inviteIn.JoinPolicy = PolicyInviteOnly
	private := f.create(t, owner, inviteIn).Crew.ID
	_, err = f.svc.Get(ctx, stranger, private)
	requireCode(t, err, apperrors.CodeNotFound)
	f.invite(t, private, stranger, owner)
	_, err = f.svc.Get(ctx, stranger, private)
	require.NoError(t, err, "a pending invite makes the crew visible")

	womenIn := monthInput(f, "2027-01")
	womenIn.WomenOnly = true
	women := f.create(t, owner, womenIn).Crew.ID
	_, err = f.svc.Get(ctx, f.man(t, "Ravi"), women)
	requireCode(t, err, apperrors.CodeNotFound)
	_, err = f.svc.Get(ctx, stranger, uuid.Must(uuid.NewV7()))
	requireCode(t, err, apperrors.CodeNotFound)

	f.block(t, member, owner)
	v, err = f.svc.Get(ctx, member, crew)
	require.NoError(t, err, "a block between members keeps both in the crew")
	require.Nil(t, v.Owner, "but hides the blocked person's card")
	require.Len(t, v.Members, 1)
	require.Equal(t, 2, v.Crew.MemberCount)
}

func TestUpdateCrew(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner, admin, member, stranger := f.woman(t, "Asha"), f.woman(t, "Bela"), f.woman(t, "Chitra"), f.woman(t, "Deepa")
	crew := f.create(t, owner, depInput(t, f, "kk-dec12")).Crew.ID
	f.join(t, crew, admin, RoleAdmin)
	f.join(t, crew, member, RoleMember)
	f.join(t, crew, f.woman(t, "Esha"), RoleMember)

	_, err := f.svc.Update(ctx, owner, crew, Update{Capacity: ptr(3)})
	requireCode(t, err, apperrors.CodeConflict)

	_, err = f.svc.Update(ctx, owner, crew, Update{Immutable: []string{"women_only"}})
	requireCode(t, err, apperrors.CodeInvalid)
	require.Contains(t, apperrors.Details(err), "women_only")

	_, err = f.svc.Update(ctx, member, crew, Update{Name: ptr("Members crew")})
	requireCode(t, err, apperrors.CodeForbidden)
	_, err = f.svc.Update(ctx, stranger, crew, Update{Name: ptr("Strangers crew")})
	requireCode(t, err, apperrors.CodeForbidden, "a non-member who can see the crew")

	v, err := f.svc.Update(ctx, admin, crew, Update{Name: ptr("  Dawn patrol  "), Description: ptr("Early starts"), Capacity: ptr(4)})
	require.NoError(t, err)
	require.Equal(t, "Dawn patrol", v.Crew.Name)
	require.Equal(t, StatusFull, v.Crew.Status(), "four members at capacity four")

	f.leave(t, crew, member, "left")
	v, err = f.svc.Get(ctx, owner, crew)
	require.NoError(t, err)
	require.Equal(t, StatusOpen, v.Crew.Status(), "a leaver reopens a full crew")

	f.request(t, crew, stranger)
	v, err = f.svc.Update(ctx, owner, crew, Update{Status: ptr(StatusClosed)})
	require.NoError(t, err)
	require.Equal(t, StatusClosed, v.Crew.Status())
	var status string
	require.NoError(t, f.db.Get(&status, `SELECT status FROM crew_join_requests WHERE crew_id = $1`, crew))
	require.Equal(t, "expired", status, "closing expires pending requests")
	_, err = f.svc.Update(ctx, stranger, crew, Update{Name: ptr("Strangers crew")})
	requireCode(t, err, apperrors.CodeNotFound, "a closed crew is invisible to non-members")

	_, err = f.db.Exec(`UPDATE crews SET status = 'archived' WHERE id = $1`, crew)
	require.NoError(t, err)
	_, err = f.svc.Update(ctx, owner, crew, Update{Status: ptr(StatusOpen)})
	requireCode(t, err, apperrors.CodeConflict)
}

func TestDisbandCrew(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner, admin, requester, invitee, stranger := f.woman(t, "Asha"), f.woman(t, "Bela"), f.woman(t, "Chitra"), f.woman(t, "Deepa"), f.woman(t, "Esha")
	crew := f.create(t, owner, depInput(t, f, "kk-dec12")).Crew.ID
	f.join(t, crew, admin, RoleAdmin)
	f.request(t, crew, requester)
	f.invite(t, crew, invitee, owner)

	requireCode(t, f.svc.Disband(ctx, admin, crew), apperrors.CodeForbidden)
	require.NoError(t, f.svc.Disband(ctx, owner, crew))
	require.NoError(t, f.svc.Disband(ctx, owner, crew), "repeating is a no-op")

	var active, pending int
	require.NoError(t, f.db.Get(&active, `SELECT count(*) FROM crew_members WHERE crew_id = $1 AND left_at IS NULL`, crew))
	require.Zero(t, active)
	require.NoError(t, f.db.Get(&pending, `
		SELECT (SELECT count(*) FROM crew_join_requests WHERE crew_id = $1 AND status = 'pending')
		     + (SELECT count(*) FROM crew_invites WHERE crew_id = $1 AND status = 'pending')`, crew))
	require.Zero(t, pending)

	_, err := f.svc.Get(ctx, stranger, crew)
	requireCode(t, err, apperrors.CodeNotFound)
	_, err = f.svc.Get(ctx, invitee, crew)
	requireCode(t, err, apperrors.CodeNotFound)
	v, err := f.svc.Get(ctx, admin, crew)
	require.NoError(t, err, "members at disbanding can still open it")
	require.Equal(t, StatusDisbanded, v.Crew.Status())
	require.Len(t, v.Members, 2)
	_, err = f.svc.Update(ctx, owner, crew, Update{Name: ptr("Again")})
	requireCode(t, err, apperrors.CodeConflict)

	archived := f.create(t, owner, monthInput(f, "2026-12")).Crew.ID
	_, err = f.db.Exec(`UPDATE crews SET status = 'archived' WHERE id = $1`, archived)
	require.NoError(t, err)
	requireCode(t, f.svc.Disband(ctx, owner, archived), apperrors.CodeConflict)
}

func TestListMyCrews(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	me, other := f.woman(t, "Asha"), f.woman(t, "Bela")
	jan := f.create(t, me, depInput(t, f, "kk-jan09")).Crew.ID
	dec := f.create(t, other, depInput(t, f, "kk-dec12")).Crew.ID
	f.join(t, dec, me, RoleAdmin)
	disbanded := f.create(t, other, monthInput(f, "2026-11")).Crew.ID
	f.join(t, disbanded, me, RoleMember)
	require.NoError(t, f.svc.Disband(ctx, other, disbanded))
	left := f.create(t, other, monthInput(f, "2026-10")).Crew.ID
	f.join(t, left, me, RoleMember)
	f.leave(t, left, me, "left")
	require.NoError(t, f.svc.Disband(ctx, other, left))
	archived := f.create(t, other, monthInput(f, "2026-10")).Crew.ID
	f.join(t, archived, me, RoleMember)
	_, err := f.db.Exec(`UPDATE crews SET status = 'archived' WHERE id = $1`, archived)
	require.NoError(t, err)

	page, err := f.svc.ListMine(ctx, me, "", 0, "")
	require.NoError(t, err)
	require.Len(t, page.Items, 2)
	require.Equal(t, dec, page.Items[0].Crew.ID, "soonest start first")
	require.Equal(t, RoleAdmin, page.Items[0].MyRole)
	require.Equal(t, jan, page.Items[1].Crew.ID)
	require.Equal(t, RoleOwner, page.Items[1].MyRole)
	require.NotNil(t, page.Items[0].Owner)

	page, err = f.svc.ListMine(ctx, me, WhenPast, 1, "")
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	require.Equal(t, disbanded, page.Items[0].Crew.ID, "latest end first")
	page, err = f.svc.ListMine(ctx, me, WhenPast, 1, page.NextCursor)
	require.NoError(t, err)
	require.Equal(t, archived, page.Items[0].Crew.ID, "a crew left before disbanding is not past for me")
	require.Empty(t, page.NextCursor)

	_, err = f.svc.ListMine(ctx, me, "later", 0, "")
	requireCode(t, err, apperrors.CodeInvalid)
	_, err = f.svc.ListMine(ctx, me, WhenActive, 0, page.NextCursor+"x")
	requireCode(t, err, apperrors.CodeInvalid)
}

func TestDatesFollowDeparture(t *testing.T) {
	f := newFixture(t)
	owner := f.woman(t, "Asha")
	crew := f.create(t, owner, depInput(t, f, "kk-dec12")).Crew.ID
	_, err := f.db.Exec(`UPDATE trip_departures SET start_date = '2026-12-13', end_date = '2026-12-18' WHERE id = $1`,
		tripfixture.Departure(t, f.db, "kk-dec12"))
	require.NoError(t, err)
	v, err := f.svc.Get(context.Background(), owner, crew)
	require.NoError(t, err)
	require.Equal(t, "2026-12-13", v.Crew.StartDate.Format(dateLayout))
	require.Equal(t, "2026-12-18", v.Crew.EndDate.Format(dateLayout))
}
