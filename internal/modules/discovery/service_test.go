package discovery

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"

	"github.com/adi6859/travel-swipe-backend/internal/modules/catalog"
	"github.com/adi6859/travel-swipe-backend/internal/modules/ingest"
	"github.com/adi6859/travel-swipe-backend/internal/modules/travelprofile"
	"github.com/adi6859/travel-swipe-backend/internal/platform/database"
	"github.com/adi6859/travel-swipe-backend/internal/platform/database/dbtest"
	"github.com/adi6859/travel-swipe-backend/pkg/clock"
	apperrors "github.com/adi6859/travel-swipe-backend/pkg/errors"
)

func fp(v float64) *float64 { return &v }

func dep(id, start, end string, price float64, availability string) ingest.Departure {
	return ingest.Departure{ExternalID: id, StartDate: start, EndDate: end, DepartureCity: "Delhi", PriceINR: fp(price), Availability: availability}
}

// fixtureListings: with the clock at 2026-10-01 the feed-eligible trips are
// Kedarkantha, Everest Base Camp, Triund and Gokarna. Spiti has no departures
// and Goa is sold out.
func fixtureListings() []ingest.Listing {
	base := func(id, destination string, days int, interests ...string) ingest.Listing {
		return ingest.Listing{
			ExternalID: id, SourceURL: "https://example.com/" + id, BookingURL: "https://example.com/" + id + "/book",
			Provider: ingest.Provider{Slug: "acme", Name: "Acme Treks"},
			Title:    destination + " Trip", Destination: destination, DurationDays: days, DurationNights: days - 1, Interests: interests,
		}
	}
	kk := base("kk", "Kedarkantha", 6, "trekking", "mountains")
	kk.Departures = []ingest.Departure{dep("kk-dec", "2026-12-20", "2026-12-25", 9499, "available")}
	ebc := base("ebc", "Everest Base Camp", 14, "trekking", "mountains")
	ebc.CountryCode = "NP"
	ebc.Departures = []ingest.Departure{dep("ebc-apr", "2027-04-05", "2027-04-18", 105000, "available")}
	triund := base("triund", "Triund", 2, "trekking")
	triund.Departures = []ingest.Departure{dep("tr-oct", "2026-10-17", "2026-10-18", 2499, "available")}
	gokarna := base("gokarna", "Gokarna", 3, "beaches")
	gokarna.Departures = []ingest.Departure{
		dep("gk-dec", "2026-12-11", "2026-12-13", 5499, "sold_out"),
		dep("gk-jan", "2027-01-15", "2027-01-17", 5999, "available"),
	}
	goa := base("goa", "Goa", 4, "beaches")
	goa.Departures = []ingest.Departure{dep("goa-nov", "2026-11-10", "2026-11-13", 8000, "sold_out")}
	spiti := base("spiti", "Spiti Valley", 8, "road_trips")
	return []ingest.Listing{kk, ebc, triund, gokarna, goa, spiti}
}

type fixture struct {
	svc      *Service
	catalog  *catalog.Service
	profiles *travelprofile.Repository
	db       *sqlx.DB
	clk      *clock.MockClock
	phones   int
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db := dbtest.Open(t)
	clk := &clock.MockClock{Current: time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)}
	txm := database.NewTxManager(db)
	ing := ingest.NewService(ingest.NewRepository(db), txm, clk, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	ctx := context.Background()
	_, err := ing.PutSource(ctx, "fixtures", ingest.SourceInput{
		DisplayName: "Fixtures", BaseURL: "https://example.com", Enabled: true, AutoPublish: true,
		RightsBasis: ingest.BasisFirstParty, ImageAllowed: true, DescriptionAllowed: true, EvidenceRef: "test",
	})
	require.NoError(t, err)
	run, err := ing.Import(ctx, "fixtures", ingest.Batch{Trigger: ingest.TriggerSeed, Complete: true, Listings: fixtureListings()})
	require.NoError(t, err)
	require.Zero(t, run.RejectedCount, run.Rejections)

	catRepo := catalog.NewRepository(db)
	profiles := travelprofile.NewRepository(db)
	return &fixture{
		svc:      NewService(NewRepository(db), catRepo, profiles, txm, clk),
		catalog:  catalog.NewService(catRepo, clk),
		profiles: profiles,
		db:       db,
		clk:      clk,
	}
}

func (f *fixture) user(t *testing.T) uuid.UUID {
	t.Helper()
	f.phones++
	id := uuid.Must(uuid.NewV7())
	_, err := f.db.Exec(`INSERT INTO users (id, phone_e164, phone_verified_at) VALUES ($1, $2, now())`,
		id, fmt.Sprintf("+9198%08d", f.phones))
	require.NoError(t, err)
	return id
}

func (f *fixture) setProfile(t *testing.T, userID uuid.UUID, p travelprofile.Profile) {
	t.Helper()
	p.UserID = userID
	require.NoError(t, f.profiles.Save(context.Background(), p, f.clk.Now()))
}

func (f *fixture) trip(t *testing.T, externalID string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	require.NoError(t, f.db.Get(&id, `SELECT trip_id FROM source_listings WHERE external_id = $1`, externalID))
	return id
}

func destinations(items []FeedItem) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.Card.Destination
	}
	return out
}

func savedDestinations(items []SavedItem) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.Card.Destination
	}
	return out
}

func (f *fixture) feed(t *testing.T, userID uuid.UUID) FeedPage {
	t.Helper()
	page, err := f.svc.Feed(context.Background(), userID, 30, "")
	require.NoError(t, err)
	return page
}

func TestFeedPersonalizedAndPopular(t *testing.T) {
	f := newFixture(t)
	trekker, newcomer := f.user(t), f.user(t)
	f.setProfile(t, trekker, travelprofile.Profile{Interests: []string{"trekking", "mountains"}})

	page := f.feed(t, trekker)
	require.Equal(t, ModePersonalized, page.Mode)
	require.Equal(t, []string{"Kedarkantha", "Everest Base Camp", "Triund", "Gokarna"}, destinations(page.Items))
	kk := page.Items[0]
	require.Equal(t, 100, *kk.Match.MatchPercent, "interests only: unset budget and style are ignored")
	require.Equal(t, []string{"mountains", "trekking"}, kk.Match.SharedInterests)
	require.Equal(t, ReasonSharedInterests, kk.Match.Reasons[0])
	require.Equal(t, "2026-12-20", kk.Card.NextDeparture.Format("2006-01-02"))
	require.Zero(t, *page.Items[3].Match.MatchPercent)

	popular := f.feed(t, newcomer)
	require.Equal(t, ModePopular, popular.Mode)
	require.Equal(t, []string{"Triund", "Kedarkantha", "Gokarna", "Everest Base Camp"}, destinations(popular.Items))
	for _, it := range popular.Items {
		require.Nil(t, it.Match.MatchPercent)
		require.NotContains(t, it.Match.Reasons, ReasonSharedInterests)
	}
}

func TestFeedIgnoresGender(t *testing.T) {
	f := newFixture(t)
	u := f.user(t)
	f.setProfile(t, u, travelprofile.Profile{Interests: []string{"beaches"}, BudgetBand: sp("budget")})
	before := destinations(f.feed(t, u).Items)
	_, err := f.db.Exec(`UPDATE user_profiles SET gender = 'female' WHERE user_id = $1`, u)
	require.NoError(t, err)
	require.Equal(t, before, destinations(f.feed(t, u).Items))
}

func TestFeedPaginationAfterSwipes(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u := f.user(t)
	f.setProfile(t, u, travelprofile.Profile{Interests: []string{"trekking", "mountains"}})

	first, err := f.svc.Feed(ctx, u, 2, "")
	require.NoError(t, err)
	require.Equal(t, []string{"Kedarkantha", "Everest Base Camp"}, destinations(first.Items))
	require.NotEmpty(t, first.NextCursor)

	_, err = f.svc.Swipe(ctx, u, f.trip(t, "kk"), ActionSkip)
	require.NoError(t, err)
	_, err = f.svc.Swipe(ctx, u, f.trip(t, "triund"), ActionMaybe)
	require.NoError(t, err)

	second, err := f.svc.Feed(ctx, u, 2, first.NextCursor)
	require.NoError(t, err)
	require.Equal(t, []string{"Gokarna"}, destinations(second.Items), "no page-one trip and no swiped trip")
	require.Empty(t, second.NextCursor)
}

func TestFeedCursorRules(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u, other := f.user(t), f.user(t)
	f.setProfile(t, u, travelprofile.Profile{Interests: []string{"trekking"}})
	page, err := f.svc.Feed(ctx, u, 1, "")
	require.NoError(t, err)

	_, err = f.svc.Feed(ctx, other, 1, page.NextCursor)
	require.True(t, apperrors.IsCode(err, apperrors.CodeInvalid))
	require.Contains(t, apperrors.Details(err), "cursor")

	f.clk.Advance(time.Minute)
	f.setProfile(t, u, travelprofile.Profile{Interests: []string{"trekking", "beaches"}})
	_, err = f.svc.Feed(ctx, u, 1, page.NextCursor)
	require.True(t, apperrors.IsCode(err, apperrors.CodeConflict), "profile edited mid-session")

	for _, limit := range []int{-1, 31} {
		_, err = f.svc.Feed(ctx, u, limit, "")
		require.True(t, apperrors.IsCode(err, apperrors.CodeInvalid), limit)
	}
}

func TestFeedEligibilityAndSkipCooldown(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u := f.user(t)

	require.NoError(t, f.svc.Save(ctx, u, f.trip(t, "kk")))
	_, err := f.svc.Swipe(ctx, u, f.trip(t, "triund"), ActionSkip)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"Gokarna", "Everest Base Camp"}, destinations(f.feed(t, u).Items))

	_, err = f.db.Exec(`UPDATE trip_swipes SET swiped_at = $2 WHERE user_id = $1`, u, f.clk.Now().Add(-31*24*time.Hour))
	require.NoError(t, err)
	require.Contains(t, destinations(f.feed(t, u).Items), "Triund", "skipped trip returns after 30 days")
}

func TestSwipeActions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u, other := f.user(t), f.user(t)
	kk := f.trip(t, "kk")
	detail := func(viewer uuid.UUID) catalog.TripDetail {
		d, err := f.catalog.Trip(ctx, kk, viewer)
		require.NoError(t, err)
		return d
	}

	res, err := f.svc.Swipe(ctx, u, kk, ActionInterested)
	require.NoError(t, err)
	require.Equal(t, SwipeResult{Action: ActionInterested, Saved: true, Interested: true}, res)
	d := detail(u)
	require.True(t, d.Saved)
	require.True(t, d.Interested)
	require.Equal(t, 1, d.InterestedCount)
	require.False(t, detail(other).Saved, "flags are per caller")
	require.Equal(t, 1, detail(other).InterestedCount)

	var savedAt time.Time
	require.NoError(t, f.db.Get(&savedAt, `SELECT saved_at FROM saved_trips WHERE user_id = $1`, u))
	f.clk.Advance(time.Hour)
	res, err = f.svc.Swipe(ctx, u, kk, ActionMaybe)
	require.NoError(t, err)
	require.Equal(t, SwipeResult{Action: ActionMaybe, Saved: true}, res)
	var savedAgain time.Time
	require.NoError(t, f.db.Get(&savedAgain, `SELECT saved_at FROM saved_trips WHERE user_id = $1`, u))
	require.True(t, savedAt.Equal(savedAgain), "maybe after interested keeps the saved time")
	require.Zero(t, detail(u).InterestedCount)

	res, err = f.svc.Swipe(ctx, u, kk, ActionSkip)
	require.NoError(t, err)
	require.Equal(t, SwipeResult{Action: ActionSkip}, res)
	require.False(t, detail(u).Saved)

	_, err = f.svc.Swipe(ctx, u, kk, "like")
	require.True(t, apperrors.IsCode(err, apperrors.CodeInvalid))
	_, err = f.svc.Swipe(ctx, u, uuid.New(), ActionMaybe)
	require.True(t, apperrors.IsCode(err, apperrors.CodeNotFound))

	_, err = f.db.Exec(`UPDATE trips SET status = 'hidden' WHERE id = $1`, kk)
	require.NoError(t, err)
	_, err = f.svc.Swipe(ctx, u, kk, ActionMaybe)
	require.True(t, apperrors.IsCode(err, apperrors.CodeNotFound), "hidden trips are not viewable")

	_, err = f.db.Exec(`UPDATE trips SET status = 'expired' WHERE id = $1`, kk)
	require.NoError(t, err)
	_, err = f.svc.Swipe(ctx, u, kk, ActionInterested)
	require.True(t, apperrors.IsCode(err, apperrors.CodeConflict), "expired trips cannot be saved")
}

func TestInterestedCountSkipsSuspendedAndUnsave(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b, c := f.user(t), f.user(t), f.user(t)
	kk := f.trip(t, "kk")
	for _, u := range []uuid.UUID{a, b} {
		_, err := f.svc.Swipe(ctx, u, kk, ActionInterested)
		require.NoError(t, err)
	}
	_, err := f.svc.Swipe(ctx, c, kk, ActionMaybe)
	require.NoError(t, err)
	count := func() int {
		d, err := f.catalog.Trip(ctx, kk, c)
		require.NoError(t, err)
		return d.InterestedCount
	}
	require.Equal(t, 2, count())

	_, err = f.db.Exec(`UPDATE users SET status = 'suspended', suspended_at = now() WHERE id = $1`, b)
	require.NoError(t, err)
	require.Equal(t, 1, count())

	require.NoError(t, f.svc.Unsave(ctx, a, kk))
	require.Zero(t, count(), "unsaving clears the interested mark")
	require.Contains(t, destinations(f.feed(t, a).Items), "Kedarkantha", "unsaved trip may return to the feed")
}

func TestSavedTripsListAndStatusChanges(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u := f.user(t)
	for _, id := range []string{"gokarna", "kk", "triund"} {
		require.NoError(t, f.svc.Save(ctx, u, f.trip(t, id)))
		f.clk.Advance(time.Minute)
	}
	_, err := f.svc.Swipe(ctx, u, f.trip(t, "kk"), ActionInterested)
	require.NoError(t, err)
	require.NoError(t, f.svc.Save(ctx, u, f.trip(t, "kk")), "saving again is a no-op")

	first, err := f.svc.SavedTrips(ctx, u, 2, "")
	require.NoError(t, err)
	require.Equal(t, []string{"Triund", "Kedarkantha"}, savedDestinations(first.Items))
	require.True(t, first.Items[1].Interested)
	require.Equal(t, 1, first.Items[1].Card.InterestedCount)
	second, err := f.svc.SavedTrips(ctx, u, 2, first.NextCursor)
	require.NoError(t, err)
	require.Equal(t, []string{"Gokarna"}, savedDestinations(second.Items))
	require.Empty(t, second.NextCursor)

	_, err = f.svc.SavedTrips(ctx, f.user(t), 2, first.NextCursor)
	require.True(t, apperrors.IsCode(err, apperrors.CodeInvalid), "cursor from another user")

	_, err = f.db.Exec(`UPDATE trips SET status = 'expired' WHERE id = $1`, f.trip(t, "gokarna"))
	require.NoError(t, err)
	_, err = f.db.Exec(`UPDATE trips SET status = 'draft' WHERE id = $1`, f.trip(t, "triund"))
	require.NoError(t, err)
	all, err := f.svc.SavedTrips(ctx, u, 50, "")
	require.NoError(t, err)
	require.Equal(t, []string{"Kedarkantha", "Gokarna"}, savedDestinations(all.Items))
	require.Equal(t, "expired", all.Items[1].Card.Status)

	_, err = f.db.Exec(`UPDATE trips SET status = 'published' WHERE id = $1`, f.trip(t, "triund"))
	require.NoError(t, err)
	all, err = f.svc.SavedTrips(ctx, u, 50, "")
	require.NoError(t, err)
	require.Equal(t, "Triund", all.Items[0].Card.Destination, "republished trip returns with its original saved time")

	require.NoError(t, f.svc.Unsave(ctx, u, f.trip(t, "triund")))
	require.NoError(t, f.svc.Unsave(ctx, u, f.trip(t, "triund")), "unsave twice")
	require.True(t, apperrors.IsCode(f.svc.Save(ctx, u, f.trip(t, "gokarna")), apperrors.CodeConflict), "expired trips cannot be saved")
	require.NoError(t, f.svc.Unsave(ctx, u, f.trip(t, "gokarna")), "expired trips can still be unsaved")
	require.True(t, apperrors.IsCode(f.svc.Save(ctx, u, uuid.New()), apperrors.CodeNotFound))
}

func TestSavedTripsCap(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u := f.user(t)
	_, err := f.db.Exec(`
		WITH extra AS (
		    INSERT INTO trips (id, provider_id, source_id, slug, title, destination, duration_days, duration_nights, booking_url, status)
		    SELECT gen_random_uuid(), t.provider_id, t.source_id, 'cap-' || g, 'Cap', 'Cap', 2, 1, 'https://example.com/b', 'draft'
		    FROM generate_series(1, $2::int) g, (SELECT provider_id, source_id FROM trips LIMIT 1) t
		    RETURNING id
		)
		INSERT INTO saved_trips (user_id, trip_id, saved_at) SELECT $1, id, now() FROM extra`, u, maxSavedTrips-1)
	require.NoError(t, err)

	require.NoError(t, f.svc.Save(ctx, u, f.trip(t, "kk")), "the 500th save fits")
	_, err = f.svc.Swipe(ctx, u, f.trip(t, "triund"), ActionInterested)
	require.True(t, apperrors.IsCode(err, apperrors.CodeConflict))
	var swipes, saved int
	require.NoError(t, f.db.Get(&swipes, `SELECT count(*) FROM trip_swipes WHERE user_id = $1`, u))
	require.NoError(t, f.db.Get(&saved, `SELECT count(*) FROM saved_trips WHERE user_id = $1`, u))
	require.Zero(t, swipes, "the rejected swipe is not recorded")
	require.Equal(t, maxSavedTrips, saved)
	_, err = f.svc.Swipe(ctx, u, f.trip(t, "kk"), ActionInterested)
	require.NoError(t, err, "re-marking an already saved trip is not blocked by the cap")
}

func TestTravelDNAService(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	u := f.user(t)
	f.setProfile(t, u, travelprofile.Profile{Interests: []string{"trekking", "mountains"}, BudgetBand: sp("budget")})
	for _, id := range []string{"kk", "ebc", "triund"} {
		_, err := f.svc.Swipe(ctx, u, f.trip(t, id), ActionInterested)
		require.NoError(t, err)
	}
	_, err := f.svc.Swipe(ctx, u, f.trip(t, "gokarna"), ActionSkip)
	require.NoError(t, err)

	dna, err := f.svc.TravelDNA(ctx, u)
	require.NoError(t, err)
	require.Zero(t, dna.BasedOnSwipes, "three positive swipes are not enough")
	s := scores(dna)
	require.Equal(t, 100, s["nature"])
	require.Equal(t, 80, s["budget"])

	rows, err := f.svc.repo.PositiveSwipes(ctx, u, f.clk.Now().Add(-dnaWindow), dnaMaxSwipes)
	require.NoError(t, err)
	require.Len(t, rows, 3, "skips are not behaviour")
}
