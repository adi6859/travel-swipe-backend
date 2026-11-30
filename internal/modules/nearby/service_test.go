package nearby

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"

	"github.com/adi6859/travel-swipe-backend/internal/modules/matching"
	"github.com/adi6859/travel-swipe-backend/internal/platform/database"
	"github.com/adi6859/travel-swipe-backend/internal/platform/database/dbtest"
	"github.com/adi6859/travel-swipe-backend/internal/testutil/tripfixture"
	"github.com/adi6859/travel-swipe-backend/pkg/clock"
	apperrors "github.com/adi6859/travel-swipe-backend/pkg/errors"
	"github.com/adi6859/travel-swipe-backend/pkg/patch"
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
	svc := NewService(NewRepository(db), matching.NewRepository(db), NewPinner(testPinSecret), database.NewTxManager(db), clk)
	return &fixture{svc: svc, db: db, clk: clk}
}

const testPinSecret = "pin-secret-0123456789abcdef0123456789"

func (f *fixture) user(t *testing.T, name string) uuid.UUID {
	t.Helper()
	dob := "1996-06-15"
	if name == "" {
		dob = ""
	}
	return tripfixture.User(t, f.db, tripfixture.Person{Name: name, DOB: dob, Gender: "female"})
}

type storedLocation struct {
	Cell      int64     `db:"h3_cell"`
	UpdatedAt time.Time `db:"updated_at"`
}

func (f *fixture) location(t *testing.T, userID uuid.UUID) *storedLocation {
	t.Helper()
	var rows []storedLocation
	require.NoError(t, f.db.Select(&rows, `SELECT h3_cell, updated_at FROM user_locations WHERE user_id = $1`, userID))
	if len(rows) == 0 {
		return nil
	}
	return &rows[0]
}

func ptr(v float64) *float64 { return &v }

// Kedarkantha base camp (Sankri) and a point ~3 km away.
const (
	sankriLat, sankriLng = 31.0761, 78.1847
	farLat, farLng       = 31.1030, 78.1847
)

func TestLocationStoresOnlyTheCell(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u := f.user(t, "Asha")

	require.NoError(t, f.svc.UpdateLocation(ctx, u, ptr(sankriLat), ptr(sankriLng)))
	loc := f.location(t, u)
	require.NotNil(t, loc)
	want, err := toCell(sankriLat, sankriLng)
	require.NoError(t, err)
	require.Equal(t, want, loc.Cell)
	require.True(t, validCell(loc.Cell))

	var cols []string
	require.NoError(t, f.db.Select(&cols, `
		SELECT column_name FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = 'user_locations' ORDER BY column_name`))
	require.Equal(t, []string{"h3_cell", "updated_at", "user_id"}, cols, "no coordinate columns exist")
}

func TestSameCellUpdatesSkipTheWrite(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u := f.user(t, "Asha")
	t0 := f.clk.Now()

	require.NoError(t, f.svc.UpdateLocation(ctx, u, ptr(sankriLat), ptr(sankriLng)))
	f.clk.Advance(5 * time.Minute)
	require.NoError(t, f.svc.UpdateLocation(ctx, u, ptr(sankriLat+0.0001), ptr(sankriLng)))
	require.WithinDuration(t, t0, f.location(t, u).UpdatedAt, time.Millisecond, "same cell within 10 minutes is not rewritten")

	f.clk.Advance(6 * time.Minute)
	require.NoError(t, f.svc.UpdateLocation(ctx, u, ptr(sankriLat), ptr(sankriLng)))
	require.WithinDuration(t, f.clk.Now(), f.location(t, u).UpdatedAt, time.Millisecond, "same cell after 10 minutes refreshes")

	f.clk.Advance(time.Minute)
	require.NoError(t, f.svc.UpdateLocation(ctx, u, ptr(farLat), ptr(farLng)))
	far, err := toCell(farLat, farLng)
	require.NoError(t, err)
	loc := f.location(t, u)
	require.Equal(t, far, loc.Cell, "a new cell is always written")
	require.WithinDuration(t, f.clk.Now(), loc.UpdatedAt, time.Millisecond)
}

func TestLocationValidation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u := f.user(t, "Asha")

	cases := []struct {
		lat, lng *float64
		fields   []string
	}{
		{ptr(91), ptr(78), []string{"latitude"}},
		{ptr(-90.5), ptr(78), []string{"latitude"}},
		{ptr(31), ptr(180.01), []string{"longitude"}},
		{nil, nil, []string{"latitude", "longitude"}},
		{ptr(31), nil, []string{"longitude"}},
	}
	for _, tc := range cases {
		err := f.svc.UpdateLocation(ctx, u, tc.lat, tc.lng)
		require.Equal(t, apperrors.CodeInvalid, apperrors.CodeOf(err))
		details := apperrors.Details(err)
		require.Len(t, details, len(tc.fields))
		for _, field := range tc.fields {
			require.Contains(t, details, field)
		}
	}
	require.NoError(t, f.svc.UpdateLocation(ctx, u, ptr(-90), ptr(180)), "range ends are valid")
	require.NoError(t, f.svc.UpdateLocation(ctx, u, ptr(90), ptr(-180)))
}

func TestClearLocation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u := f.user(t, "Asha")

	require.NoError(t, f.svc.ClearLocation(ctx, u), "clearing nothing is fine")
	require.NoError(t, f.svc.UpdateLocation(ctx, u, ptr(sankriLat), ptr(sankriLng)))
	require.NoError(t, f.svc.ClearLocation(ctx, u))
	require.Nil(t, f.location(t, u))
}

func TestSettingsDefaultsAndMerge(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u := f.user(t, "Asha")

	st, err := f.svc.Settings(ctx, u)
	require.NoError(t, err)
	require.Equal(t, DefaultSettings(), st)
	require.False(t, st.Discoverable)
	require.Equal(t, VisibilityNearbyOnly, st.DistanceVisibility)

	st, err = f.svc.UpdateSettings(ctx, u, SettingsUpdate{Discoverable: patch.Of(true), DistanceVisibility: patch.Of(VisibilityWithin10km)})
	require.NoError(t, err)
	require.Equal(t, Settings{Discoverable: true, DistanceVisibility: VisibilityWithin10km, ShowInterests: true, ShowCommonTrips: true}, st)

	st, err = f.svc.UpdateSettings(ctx, u, SettingsUpdate{ShowInterests: patch.Of(false)})
	require.NoError(t, err)
	require.Equal(t, Settings{Discoverable: true, DistanceVisibility: VisibilityWithin10km, ShowInterests: false, ShowCommonTrips: true}, st)

	again, err := f.svc.Settings(ctx, u)
	require.NoError(t, err)
	require.Equal(t, st, again, "merged settings persist")
}

func TestSettingsValidation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u := f.user(t, "Asha")

	_, err := f.svc.UpdateSettings(ctx, u, SettingsUpdate{DistanceVisibility: patch.Of("everywhere"), ShowCommonTrips: patch.Null[bool]()})
	require.Equal(t, apperrors.CodeInvalid, apperrors.CodeOf(err))
	require.Contains(t, apperrors.Details(err), "distance_visibility")
	require.Contains(t, apperrors.Details(err), "show_common_trips")

	st, err := f.svc.Settings(ctx, u)
	require.NoError(t, err)
	require.Equal(t, DefaultSettings(), st, "a rejected update changes nothing")
}

func TestDiscoverableNeedsCompleteProfile(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	incomplete := f.user(t, "")

	_, err := f.svc.UpdateSettings(ctx, incomplete, SettingsUpdate{Discoverable: patch.Of(true)})
	require.Equal(t, apperrors.CodeConflict, apperrors.CodeOf(err))
	require.Equal(t, "profile_incomplete", apperrors.Details(err)["reason"])
	st, err := f.svc.Settings(ctx, incomplete)
	require.NoError(t, err)
	require.False(t, st.Discoverable, "the setting stays false")

	st, err = f.svc.UpdateSettings(ctx, incomplete, SettingsUpdate{Discoverable: patch.Of(false), DistanceVisibility: patch.Of(VisibilityHidden)})
	require.NoError(t, err, "other settings and turning off need no complete profile")
	require.Equal(t, VisibilityHidden, st.DistanceVisibility)

	complete := f.user(t, "Bela")
	st, err = f.svc.UpdateSettings(ctx, complete, SettingsUpdate{Discoverable: patch.Of(true)})
	require.NoError(t, err)
	require.True(t, st.Discoverable)
	st, err = f.svc.UpdateSettings(ctx, complete, SettingsUpdate{Discoverable: patch.Of(false)})
	require.NoError(t, err)
	require.False(t, st.Discoverable)
}

func TestSweepDeletesLocationsAfterSevenDays(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	now := f.clk.Now()
	old, edge, fresh := f.user(t, "Asha"), f.user(t, "Bela"), f.user(t, "Chhaya")
	cell, err := toCell(sankriLat, sankriLng)
	require.NoError(t, err)
	put := func(u uuid.UUID, at time.Time) {
		_, err := f.db.Exec(`INSERT INTO user_locations (user_id, h3_cell, updated_at) VALUES ($1, $2, $3)`, u, cell, at)
		require.NoError(t, err)
	}
	put(old, now.Add(-locationRetention-time.Second))
	put(edge, now.Add(-locationRetention))
	put(fresh, now.Add(-time.Hour))

	n, err := f.svc.Sweep(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Nil(t, f.location(t, old), "older than 7 days is deleted")
	require.NotNil(t, f.location(t, edge), "exactly 7 days is kept")
	require.NotNil(t, f.location(t, fresh))
}

func TestSweepSkipsWhileAnotherInstanceSweeps(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u := f.user(t, "Asha")
	cell, err := toCell(sankriLat, sankriLng)
	require.NoError(t, err)
	_, err = f.db.Exec(`INSERT INTO user_locations (user_id, h3_cell, updated_at) VALUES ($1, $2, $3)`, u, cell, f.clk.Now().Add(-8*24*time.Hour))
	require.NoError(t, err)

	holder, err := f.db.BeginTxx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = holder.Rollback() }()
	var got bool
	require.NoError(t, holder.Get(&got, `SELECT pg_try_advisory_xact_lock(hashtext($1))`, sweeperLockKey))
	require.True(t, got)

	n, err := f.svc.Sweep(ctx)
	require.NoError(t, err)
	require.Zero(t, n)
	require.NotNil(t, f.location(t, u))

	require.NoError(t, holder.Rollback())
	n, err = f.svc.Sweep(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
}
