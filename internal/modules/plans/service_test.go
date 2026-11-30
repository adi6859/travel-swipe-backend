package plans

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"

	"github.com/adi6859/travel-swipe-backend/internal/modules/catalog"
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
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db := dbtest.Open(t)
	clk := &clock.MockClock{Current: tripfixture.Now}
	tripfixture.Seed(t, db, clk)
	return &fixture{svc: NewService(NewRepository(db), catalog.NewRepository(db), database.NewTxManager(db), clk), db: db, clk: clk}
}

func (f *fixture) trip(t *testing.T, id string) uuid.UUID { return tripfixture.Trip(t, f.db, id) }
func (f *fixture) dep(t *testing.T, id string) *uuid.UUID {
	d := tripfixture.Departure(t, f.db, id)
	return &d
}

func month(s string) *time.Time {
	m, _ := ParseMonth(s)
	return &m
}

var complete = tripfixture.Person{Name: "Asha", DOB: "1995-04-10", Gender: "female"}

func TestPutDeparturePlan(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u := tripfixture.User(t, f.db, complete)

	p, err := f.svc.Put(ctx, u, f.trip(t, "kk"), Input{DepartureID: f.dep(t, "kk-dec12"), Stage: StageInterested})
	require.NoError(t, err)
	require.False(t, p.Visible)
	require.Equal(t, "2026-12-12", p.StartDate.Format(dateLayout))
	require.Equal(t, "2026-12-17", p.EndDate.Format(dateLayout))

	f.clk.Advance(time.Hour)
	p2, err := f.svc.Put(ctx, u, f.trip(t, "kk"), Input{Month: month("2027-01"), Stage: StageBooked, Visible: true})
	require.NoError(t, err, "a plan is replaced in place")
	require.Nil(t, p2.DepartureID)
	require.Equal(t, "2027-01-31", p2.EndDate.Format(dateLayout))
	require.True(t, p2.Visible)
	require.True(t, p.CreatedAt.Equal(p2.CreatedAt))

	_, err = f.svc.Put(ctx, u, f.trip(t, "gokarna"), Input{DepartureID: f.dep(t, "gk-dec"), Stage: StageBooked})
	require.NoError(t, err, "sold-out departures can be planned")
}

func TestPutValidation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u := tripfixture.User(t, f.db, complete)
	kk := f.trip(t, "kk")

	for _, tc := range []struct {
		name  string
		trip  uuid.UUID
		in    Input
		field string
	}{
		{"both", kk, Input{DepartureID: f.dep(t, "kk-dec12"), Month: month("2026-12"), Stage: StageBooked}, "departure_id"},
		{"neither", kk, Input{Stage: StageBooked}, "departure_id"},
		{"stage", kk, Input{Month: month("2026-12"), Stage: "maybe"}, "stage"},
		{"past month", kk, Input{Month: month("2026-09"), Stage: StageBooked}, "month"},
		{"other trip's departure", kk, Input{DepartureID: f.dep(t, "gk-jan"), Stage: StageBooked}, "departure_id"},
		{"unknown departure", kk, Input{DepartureID: &uuid.Nil, Stage: StageBooked}, "departure_id"},
	} {
		_, err := f.svc.Put(ctx, u, tc.trip, tc.in)
		require.True(t, apperrors.IsCode(err, apperrors.CodeInvalid), tc.name)
		require.Contains(t, apperrors.Details(err), tc.field, tc.name)
	}
	_, err := f.svc.Put(ctx, u, kk, Input{Month: month("2026-10"), Stage: StageBooked})
	require.NoError(t, err, "the current month is allowed")

	f.clk.Current = time.Date(2026, 10, 18, 0, 0, 0, 0, time.UTC)
	_, err = f.svc.Put(ctx, u, f.trip(t, "triund"), Input{DepartureID: f.dep(t, "tr-oct"), Stage: StageBooked})
	require.True(t, apperrors.IsCode(err, apperrors.CodeInvalid), "departure already started")
}

func TestPutTripStatus(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u := tripfixture.User(t, f.db, complete)
	in := Input{Month: month("2026-12"), Stage: StageInterested}

	_, err := f.svc.Put(ctx, u, uuid.New(), in)
	require.True(t, apperrors.IsCode(err, apperrors.CodeNotFound))
	for status, code := range map[string]apperrors.Code{"hidden": apperrors.CodeNotFound, "draft": apperrors.CodeNotFound, "expired": apperrors.CodeConflict} {
		_, err := f.db.Exec(`UPDATE trips SET status = $2 WHERE id = $1`, f.trip(t, "spiti"), status)
		require.NoError(t, err)
		_, err = f.svc.Put(ctx, u, f.trip(t, "spiti"), in)
		require.True(t, apperrors.IsCode(err, code), status)
	}
}

func TestVisibilityNeedsCompleteProfile(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u := tripfixture.User(t, f.db, tripfixture.Person{DOB: "1990-01-01"})
	kk := f.trip(t, "kk")
	_, err := f.svc.Put(ctx, u, kk, Input{Month: month("2026-12"), Stage: StageInterested})
	require.NoError(t, err)

	_, err = f.svc.Put(ctx, u, kk, Input{Month: month("2027-01"), Stage: StageBooked, Visible: true})
	require.True(t, apperrors.IsCode(err, apperrors.CodeConflict))
	page, err := f.svc.List(ctx, u, "", 0, "")
	require.NoError(t, err)
	require.Equal(t, "2026-12-01", page.Items[0].Plan.StartDate.Format(dateLayout), "plan unchanged")
	require.False(t, page.Items[0].Plan.Visible)
}

func TestActivePlanCap(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u := tripfixture.User(t, f.db, complete)
	_, err := f.db.Exec(`
		WITH extra AS (
		    INSERT INTO trips (id, provider_id, source_id, slug, title, destination, duration_days, duration_nights, booking_url, status)
		    SELECT gen_random_uuid(), t.provider_id, t.source_id, 'cap-' || g, 'Cap', 'Cap', 2, 1, 'https://example.com/b', 'draft'
		    FROM generate_series(1, $2::int) g, (SELECT provider_id, source_id FROM trips LIMIT 1) t
		    RETURNING id
		)
		INSERT INTO trip_plans (id, user_id, trip_id, start_date, end_date, stage, created_at, updated_at)
		SELECT gen_random_uuid(), $1, id, '2026-11-01', '2026-11-30', 'interested', now(), now() FROM extra`, u, maxActivePlans-1)
	require.NoError(t, err)

	_, err = f.svc.Put(ctx, u, f.trip(t, "kk"), Input{Month: month("2026-12"), Stage: StageInterested})
	require.NoError(t, err, "the 20th active plan fits")
	_, err = f.svc.Put(ctx, u, f.trip(t, "gokarna"), Input{Month: month("2026-12"), Stage: StageInterested})
	require.True(t, apperrors.IsCode(err, apperrors.CodeConflict))
	_, err = f.svc.Put(ctx, u, f.trip(t, "kk"), Input{Month: month("2027-01"), Stage: StageBooked})
	require.NoError(t, err, "updates are never refused by the cap")

	f.clk.Current = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	_, err = f.svc.Put(ctx, u, f.trip(t, "gokarna"), Input{Month: month("2027-01"), Stage: StageInterested})
	require.NoError(t, err, "past plans do not count")
}

func TestListOrderPagingAndPast(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u := tripfixture.User(t, f.db, complete)
	_, err := f.svc.Put(ctx, u, f.trip(t, "kk"), Input{DepartureID: f.dep(t, "kk-dec12"), Stage: StageBooked})
	require.NoError(t, err)
	_, err = f.svc.Put(ctx, u, f.trip(t, "spiti"), Input{Month: month("2026-11"), Stage: StageInterested})
	require.NoError(t, err)
	_, err = f.svc.Put(ctx, u, f.trip(t, "triund"), Input{DepartureID: f.dep(t, "tr-oct"), Stage: StageInterested})
	require.NoError(t, err)

	first, err := f.svc.List(ctx, u, WhenUpcoming, 2, "")
	require.NoError(t, err)
	require.Equal(t, []string{"Triund", "Spiti Valley"}, destinations(first))
	second, err := f.svc.List(ctx, u, WhenUpcoming, 2, first.NextCursor)
	require.NoError(t, err)
	require.Equal(t, []string{"Kedarkantha"}, destinations(second))
	require.Empty(t, second.NextCursor)

	_, err = f.svc.List(ctx, u, WhenPast, 2, first.NextCursor)
	require.True(t, apperrors.IsCode(err, apperrors.CodeInvalid), "cursor is bound to when")
	_, err = f.svc.List(ctx, u, "soon", 0, "")
	require.True(t, apperrors.IsCode(err, apperrors.CodeInvalid))
	require.Contains(t, apperrors.Details(err), "when")

	f.clk.Current = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	past, err := f.svc.List(ctx, u, WhenPast, 0, "")
	require.NoError(t, err)
	require.Equal(t, []string{"Spiti Valley", "Triund"}, destinations(past), "most recent end first")
	upcoming, err := f.svc.List(ctx, u, "", 0, "")
	require.NoError(t, err)
	require.Equal(t, []string{"Kedarkantha"}, destinations(upcoming))
}

func TestDepartureChangesFlowThrough(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u := tripfixture.User(t, f.db, complete)
	dep := f.dep(t, "kk-dec12")
	_, err := f.svc.Put(ctx, u, f.trip(t, "kk"), Input{DepartureID: dep, Stage: StageBooked})
	require.NoError(t, err)

	_, err = f.db.Exec(`UPDATE trip_departures SET start_date = '2026-12-13', end_date = '2026-12-18' WHERE id = $1`, *dep)
	require.NoError(t, err)
	page, err := f.svc.List(ctx, u, "", 0, "")
	require.NoError(t, err)
	require.Equal(t, "2026-12-18", page.Items[0].Plan.EndDate.Format(dateLayout), "provider correction is used")

	_, err = f.db.Exec(`UPDATE trip_departures SET removed_at = now() WHERE id = $1`, *dep)
	require.NoError(t, err)
	f.clk.Current = time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	page, err = f.svc.List(ctx, u, "", 0, "")
	require.NoError(t, err)
	require.Len(t, page.Items, 1, "removed departure keeps the plan active until its recorded end")
	require.Equal(t, "2026-12-17", page.Items[0].Plan.EndDate.Format(dateLayout))
}

func TestDeleteTwice(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u := tripfixture.User(t, f.db, complete)
	_, err := f.svc.Put(ctx, u, f.trip(t, "kk"), Input{Month: month("2026-12"), Stage: StageBooked})
	require.NoError(t, err)
	require.NoError(t, f.svc.Delete(ctx, u, f.trip(t, "kk")))
	require.NoError(t, f.svc.Delete(ctx, u, f.trip(t, "kk")))
	page, err := f.svc.List(ctx, u, "", 0, "")
	require.NoError(t, err)
	require.Empty(t, page.Items)
}

func destinations(p ListPage) []string {
	out := make([]string, len(p.Items))
	for i, it := range p.Items {
		out[i] = it.Card.Destination
	}
	return out
}
