package matching

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"

	"github.com/adi6859/travel-swipe-backend/internal/modules/catalog"
	"github.com/adi6859/travel-swipe-backend/internal/modules/discovery"
	"github.com/adi6859/travel-swipe-backend/internal/modules/plans"
	"github.com/adi6859/travel-swipe-backend/internal/modules/travelprofile"
	"github.com/adi6859/travel-swipe-backend/internal/platform/database"
	"github.com/adi6859/travel-swipe-backend/internal/platform/database/dbtest"
	"github.com/adi6859/travel-swipe-backend/internal/testutil/tripfixture"
	"github.com/adi6859/travel-swipe-backend/pkg/clock"
	apperrors "github.com/adi6859/travel-swipe-backend/pkg/errors"
)

type fakeDNA struct{}

func (fakeDNA) TravelDNA(context.Context, uuid.UUID) (discovery.DNA, error) {
	return discovery.DNA{Dimensions: []discovery.DNAScore{{Key: "nature", Score: 80}}, BasedOnSwipes: 0}, nil
}

// fakeRelations reports a fixed connection state for every pair.
type fakeRelations struct{ rel Relation }

func (f fakeRelations) Relation(context.Context, uuid.UUID, uuid.UUID) (Relation, error) {
	return f.rel, nil
}

type fixture struct {
	svc   *Service
	plans *plans.Service
	db    *sqlx.DB
	clk   *clock.MockClock
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db := dbtest.Open(t)
	clk := &clock.MockClock{Current: tripfixture.Now}
	tripfixture.Seed(t, db, clk)
	return &fixture{
		svc:   NewService(NewRepository(db), fakeDNA{}, fakeRelations{Relation{ConnectionStatus: ConnectionWaveSent, MutualConnections: 2}}, clk),
		plans: plans.NewService(plans.NewRepository(db), catalog.NewRepository(db), database.NewTxManager(db), clk),
		db:    db,
		clk:   clk,
	}
}

// traveller creates a complete, visible-capable user with a travel profile.
func (f *fixture) traveller(t *testing.T, name, gender string, tp travelprofile.Profile) uuid.UUID {
	t.Helper()
	id := tripfixture.User(t, f.db, tripfixture.Person{Name: name, DOB: "1996-06-15", Gender: gender})
	tp.UserID = id
	require.NoError(t, travelprofile.NewRepository(f.db).Save(context.Background(), tp, f.clk.Now()))
	return id
}

func (f *fixture) planDep(t *testing.T, user uuid.UUID, trip, dep string, visible bool) {
	t.Helper()
	d := tripfixture.Departure(t, f.db, dep)
	_, err := f.plans.Put(context.Background(), user, tripfixture.Trip(t, f.db, trip), plans.Input{DepartureID: &d, Stage: plans.StageBooked, Visible: visible})
	require.NoError(t, err)
}

func (f *fixture) planMonth(t *testing.T, user uuid.UUID, trip, month string, visible bool) {
	t.Helper()
	m, _ := plans.ParseMonth(month)
	_, err := f.plans.Put(context.Background(), user, tripfixture.Trip(t, f.db, trip), plans.Input{Month: &m, Stage: plans.StageInterested, Visible: visible})
	require.NoError(t, err)
}

func (f *fixture) co(t *testing.T, caller uuid.UUID, fl Filters) CoTravellerPage {
	t.Helper()
	page, err := f.svc.CoTravellers(context.Background(), caller, tripfixture.Trip(t, f.db, "kk"), fl, 50, "")
	require.NoError(t, err)
	return page
}

func names(items []CoTraveller) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.Traveller.DisplayName
	}
	return out
}

var hiker = travelprofile.Profile{Interests: []string{"trekking", "mountains"}, Languages: []string{"en", "hi"}, BudgetBand: sp("budget")}

func TestCoTravellersReciprocityAndOrder(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	kk := tripfixture.Trip(t, f.db, "kk")
	me := f.traveller(t, "Me", "male", hiker)

	_, err := f.svc.CoTravellers(ctx, me, kk, Filters{}, 0, "")
	require.True(t, apperrors.IsCode(err, apperrors.CodeForbidden), "no plan")
	f.planDep(t, me, "kk", "kk-dec12", false)
	_, err = f.svc.CoTravellers(ctx, me, kk, Filters{}, 0, "")
	require.True(t, apperrors.IsCode(err, apperrors.CodeForbidden), "hidden plan")
	f.planDep(t, me, "kk", "kk-dec12", true)

	same := f.traveller(t, "Same", "female", travelprofile.Profile{Languages: []string{"ta"}})
	december := f.traveller(t, "December", "male", hiker)
	later := f.traveller(t, "Later", "female", hiker)
	hidden := f.traveller(t, "Hidden", "female", hiker)
	f.planDep(t, same, "kk", "kk-dec12", true)
	f.planMonth(t, december, "kk", "2026-12", true)
	f.planDep(t, later, "kk", "kk-dec19", true)
	f.planDep(t, hidden, "kk", "kk-dec12", false)

	page := f.co(t, me, Filters{})
	require.Equal(t, []string{"Same", "December", "Later"}, names(page.Items), "same departure, then overlapping month, then other dates")
	require.Equal(t, 3, page.Total, "hidden plans are not counted")
	require.Equal(t, []int{TierSameDeparture, TierOverlapping, TierOther}, []int{page.Items[0].Tier, page.Items[1].Tier, page.Items[2].Tier})
	require.Greater(t, page.Items[1].Compatibility.MatchPercent, page.Items[0].Compatibility.MatchPercent, "tier beats compatibility")
}

func TestCoTravellersPagingAndCursorBinding(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	kk := tripfixture.Trip(t, f.db, "kk")
	me := f.traveller(t, "Me", "female", hiker)
	f.planDep(t, me, "kk", "kk-dec12", true)
	f.planDep(t, me, "gokarna", "gk-jan", true)
	for _, n := range []string{"A", "B", "C"} {
		f.planDep(t, f.traveller(t, n, "male", hiker), "kk", "kk-dec12", true)
	}

	first, err := f.svc.CoTravellers(ctx, me, kk, Filters{}, 2, "")
	require.NoError(t, err)
	require.Len(t, first.Items, 2)
	second, err := f.svc.CoTravellers(ctx, me, kk, Filters{}, 2, first.NextCursor)
	require.NoError(t, err)
	require.Len(t, second.Items, 1)
	require.NotContains(t, names(first.Items), second.Items[0].Traveller.DisplayName)
	require.Empty(t, second.NextCursor)

	_, err = f.svc.CoTravellers(ctx, me, tripfixture.Trip(t, f.db, "gokarna"), Filters{}, 2, first.NextCursor)
	require.True(t, apperrors.IsCode(err, apperrors.CodeInvalid), "cursor from another trip")
	require.Contains(t, apperrors.Details(err), "cursor")
	_, err = f.svc.CoTravellers(ctx, me, kk, Filters{WomenOnly: true}, 2, first.NextCursor)
	require.True(t, apperrors.IsCode(err, apperrors.CodeInvalid), "cursor with other filters")
}

func TestCoTravellerExclusions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	me := f.traveller(t, "Me", "male", hiker)
	f.planDep(t, me, "kk", "kk-dec12", true)
	ids := map[string]uuid.UUID{}
	for _, n := range []string{"Visible", "BlockedByMe", "BlockedMe", "Suspended", "Deleted", "Paused", "Past"} {
		ids[n] = f.traveller(t, n, "male", hiker)
		f.planDep(t, ids[n], "kk", "kk-dec12", true)
	}
	exec := func(q string, args ...any) {
		_, err := f.db.Exec(q, args...)
		require.NoError(t, err)
	}
	exec(`INSERT INTO user_blocks (blocker_id, blocked_id, created_at) VALUES ($1, $2, now())`, me, ids["BlockedByMe"])
	exec(`INSERT INTO user_blocks (blocker_id, blocked_id, created_at) VALUES ($1, $2, now())`, ids["BlockedMe"], me)
	exec(`UPDATE users SET status = 'suspended', suspended_at = now() WHERE id = $1`, ids["Suspended"])
	exec(`UPDATE users SET deleted_at = now() WHERE id = $1`, ids["Deleted"])
	for i := 0; i < 3; i++ {
		exec(`INSERT INTO user_reports (id, reporter_id, target_type, target_id, target_user_id, reason, created_at)
			VALUES ($1, $2, 'user', $3, $3, 'spam', $4)`, uuid.New(), f.traveller(t, "R", "male", hiker), ids["Paused"], f.clk.Now())
	}
	exec(`UPDATE trip_plans SET departure_id = NULL, start_date = '2026-09-01', end_date = '2026-09-05' WHERE user_id = $1`, ids["Past"])

	page := f.co(t, me, Filters{})
	require.Equal(t, []string{"Visible"}, names(page.Items))
	require.Equal(t, 1, page.Total)

	_, err := f.svc.CoTravellers(ctx, ids["BlockedMe"], tripfixture.Trip(t, f.db, "kk"), Filters{}, 0, "")
	require.NoError(t, err)
	require.NotContains(t, names(f.co(t, ids["BlockedMe"], Filters{}).Items), "Me", "blocks hide both ways")
}

func TestFilters(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	kk := tripfixture.Trip(t, f.db, "kk")
	woman := f.traveller(t, "Woman", "female", hiker)
	man := f.traveller(t, "Man", "male", hiker)
	unsaid := f.traveller(t, "Unsaid", "prefer_not_to_say", hiker)
	older := f.traveller(t, "Older", "female", hiker)
	_, err := f.db.Exec(`UPDATE user_profiles SET date_of_birth = '1970-01-01' WHERE user_id = $1`, older)
	require.NoError(t, err)
	for _, u := range []uuid.UUID{woman, man, unsaid, older} {
		f.planDep(t, u, "kk", "kk-dec12", true)
	}

	require.ElementsMatch(t, []string{"Older"}, names(f.co(t, woman, Filters{WomenOnly: true}).Items))
	_, err = f.svc.CoTravellers(ctx, man, kk, Filters{WomenOnly: true}, 0, "")
	require.True(t, apperrors.IsCode(err, apperrors.CodeForbidden))
	_, err = f.svc.CoTravellers(ctx, unsaid, kk, Filters{WomenOnly: true}, 0, "")
	require.True(t, apperrors.IsCode(err, apperrors.CodeForbidden))

	// Born 1996-06-15: 30 on 1 Oct 2026. Older is 56.
	require.ElementsMatch(t, []string{"Man", "Unsaid"}, names(f.co(t, woman, Filters{MinAge: 30, MaxAge: 30}).Items))
	require.ElementsMatch(t, []string{"Older"}, names(f.co(t, woman, Filters{MinAge: 31}).Items))
	require.ElementsMatch(t, []string{"Man", "Unsaid"}, names(f.co(t, woman, Filters{MaxAge: 55}).Items))

	_, err = f.svc.CoTravellers(ctx, woman, kk, Filters{MinAge: 40, MaxAge: 30}, 0, "")
	require.True(t, apperrors.IsCode(err, apperrors.CodeInvalid))
	require.Contains(t, apperrors.Details(err), "min_age")
	_, err = f.svc.CoTravellers(ctx, woman, kk, Filters{MinAge: 17}, 0, "")
	require.True(t, apperrors.IsCode(err, apperrors.CodeInvalid))
}

func TestGenderChangeKeepsScoreAndOrder(t *testing.T) {
	f := newFixture(t)
	me := f.traveller(t, "Me", "male", hiker)
	f.planDep(t, me, "kk", "kk-dec12", true)
	a := f.traveller(t, "A", "male", hiker)
	b := f.traveller(t, "B", "female", travelprofile.Profile{Interests: []string{"trekking"}, Languages: []string{"en"}})
	f.planDep(t, a, "kk", "kk-dec12", true)
	f.planDep(t, b, "kk", "kk-dec12", true)

	before := f.co(t, me, Filters{})
	_, err := f.db.Exec(`UPDATE user_profiles SET gender = 'non_binary' WHERE user_id = $1`, a)
	require.NoError(t, err)
	after := f.co(t, me, Filters{})
	require.Equal(t, names(before.Items), names(after.Items))
	for i := range before.Items {
		require.Equal(t, before.Items[i].Compatibility.MatchPercent, after.Items[i].Compatibility.MatchPercent)
	}
}

func TestMatchesAcrossPlans(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	me := f.traveller(t, "Me", "female", hiker)

	page, err := f.svc.Matches(ctx, me, Filters{}, 0, "")
	require.NoError(t, err)
	require.Empty(t, page.Items)
	require.Equal(t, ReasonNoVisible, page.Reason)

	f.planDep(t, me, "kk", "kk-dec12", true)
	f.planMonth(t, me, "gokarna", "2027-01", true)
	both := f.traveller(t, "Both", "male", travelprofile.Profile{Languages: []string{"ta"}})
	one := f.traveller(t, "One", "male", hiker)
	noOverlap := f.traveller(t, "NoOverlap", "male", hiker)
	f.planMonth(t, both, "kk", "2026-12", true)
	f.planDep(t, both, "gokarna", "gk-jan", true)
	f.planDep(t, one, "kk", "kk-dec12", true)
	f.planDep(t, noOverlap, "kk", "kk-jan09", true)

	page, err = f.svc.Matches(ctx, me, Filters{}, 0, "")
	require.NoError(t, err)
	require.Empty(t, page.Reason)
	require.Len(t, page.Items, 2)
	require.Equal(t, "Both", page.Items[0].Traveller.DisplayName, "more overlapping plans first")
	require.Len(t, page.Items[0].SharedPlans, 2)
	require.Equal(t, "Kedarkantha", page.Items[0].SharedPlans[0].Destination)
	require.Equal(t, "One", page.Items[1].Traveller.DisplayName)

	first, err := f.svc.Matches(ctx, me, Filters{}, 1, "")
	require.NoError(t, err)
	second, err := f.svc.Matches(ctx, me, Filters{}, 1, first.NextCursor)
	require.NoError(t, err)
	require.Equal(t, "One", second.Items[0].Traveller.DisplayName)
	require.Empty(t, second.NextCursor)
}

func TestProfile(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	me := f.traveller(t, "Me", "female", hiker)
	other := f.traveller(t, "Other", "prefer_not_to_say", hiker)
	f.planDep(t, me, "kk", "kk-dec12", true)
	f.planDep(t, other, "kk", "kk-dec19", true)
	f.planDep(t, other, "gokarna", "gk-jan", true)

	p, dna, err := f.svc.Profile(ctx, me, other)
	require.NoError(t, err)
	require.False(t, p.Viewer.IsSelf)
	require.Equal(t, Relation{ConnectionStatus: ConnectionWaveSent, MutualConnections: 2}, p.Viewer.Relation)
	require.Equal(t, 75, p.Viewer.Compatibility.MatchPercent, "identical but without styles or pace")
	require.Len(t, p.Viewer.SharedPlans, 1, "only trips both are visible on")
	require.Equal(t, "Kedarkantha", p.Viewer.SharedPlans[0].Destination)
	require.Equal(t, 0, dna.BasedOnSwipes)

	self, _, err := f.svc.Profile(ctx, me, me)
	require.NoError(t, err)
	require.True(t, self.Viewer.IsSelf)
	require.Nil(t, self.Viewer.Compatibility)
	require.Equal(t, Relation{ConnectionStatus: ConnectionNone}, self.Viewer.Relation, "no relation lookup for self")

	_, err = f.db.Exec(`INSERT INTO user_reports (id, reporter_id, target_type, target_id, target_user_id, reason, created_at)
		VALUES ($1, $2, 'user', $3, $3, 'spam', now())`, uuid.New(), me, other)
	require.NoError(t, err)
	_, _, err = f.svc.Profile(ctx, other, me)
	require.NoError(t, err, "reported users can still see the reporter")

	_, err = f.db.Exec(`INSERT INTO user_blocks (blocker_id, blocked_id, created_at) VALUES ($1, $2, now())`, other, me)
	require.NoError(t, err)
	for _, pair := range [][2]uuid.UUID{{me, other}, {other, me}} {
		_, _, err = f.svc.Profile(ctx, pair[0], pair[1])
		require.True(t, apperrors.IsCode(err, apperrors.CodeNotFound))
	}
	_, err = f.db.Exec(`DELETE FROM user_blocks`)
	require.NoError(t, err)
	_, err = f.db.Exec(`UPDATE users SET status = 'suspended', suspended_at = now() WHERE id = $1`, other)
	require.NoError(t, err)
	_, _, err = f.svc.Profile(ctx, me, other)
	require.True(t, apperrors.IsCode(err, apperrors.CodeNotFound))
	_, _, err = f.svc.Profile(ctx, me, uuid.New())
	require.True(t, apperrors.IsCode(err, apperrors.CodeNotFound))
}

func TestAgeOnUsesIST(t *testing.T) {
	dob := time.Date(1996, 10, 2, 0, 0, 0, 0, time.UTC)
	require.Equal(t, 29, AgeOn(dob, time.Date(2026, 10, 1, 18, 0, 0, 0, time.UTC)))
	require.Equal(t, 30, AgeOn(dob, time.Date(2026, 10, 1, 18, 31, 0, 0, time.UTC)), "already 2 Oct in IST")
}
