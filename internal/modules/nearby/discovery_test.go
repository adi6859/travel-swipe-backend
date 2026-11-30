package nearby

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/uber/h3-go/v4"

	"github.com/adi6859/travel-swipe-backend/internal/modules/catalog"
	"github.com/adi6859/travel-swipe-backend/internal/modules/plans"
	"github.com/adi6859/travel-swipe-backend/internal/modules/safety"
	"github.com/adi6859/travel-swipe-backend/internal/modules/travelprofile"
	"github.com/adi6859/travel-swipe-backend/internal/platform/database"
	"github.com/adi6859/travel-swipe-backend/internal/platform/ratelimit"
	"github.com/adi6859/travel-swipe-backend/internal/testutil/tripfixture"
	apperrors "github.com/adi6859/travel-swipe-backend/pkg/errors"
	"github.com/adi6859/travel-swipe-backend/pkg/patch"
)

// kmNorth is the latitude of a point km kilometres north of Sankri.
func kmNorth(km float64) float64 { return sankriLat + km/111.195 }

// shownKm is the distance_km shown between points a and b km north of Sankri.
func shownKm(t *testing.T, a, b float64) int {
	t.Helper()
	ca, err := toCell(kmNorth(a), sankriLng)
	require.NoError(t, err)
	cb, err := toCell(kmNorth(b), sankriLng)
	require.NoError(t, err)
	d, err := distanceKm(ca, cb)
	require.NoError(t, err)
	return displayKm(d)
}

type person struct {
	name       string
	km         float64
	visibility string
	interests  []string
	hideInts   bool
	hideTrips  bool
}

// traveller creates a discoverable user km north of Sankri.
func (f *fixture) traveller(t *testing.T, p person) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	id := f.user(t, p.name)
	interests := p.interests
	if interests == nil {
		interests = []string{"trekking", "mountains"}
	}
	require.NoError(t, travelprofile.NewRepository(f.db).Save(ctx, travelprofile.Profile{UserID: id, Interests: interests, Languages: []string{"en"}}, f.clk.Now()))
	vis := p.visibility
	if vis == "" {
		vis = VisibilityWithin10km
	}
	_, err := f.svc.UpdateSettings(ctx, id, SettingsUpdate{
		Discoverable: patch.Of(true), DistanceVisibility: patch.Of(vis),
		ShowInterests: patch.Of(!p.hideInts), ShowCommonTrips: patch.Of(!p.hideTrips),
	})
	require.NoError(t, err)
	require.NoError(t, f.svc.UpdateLocation(ctx, id, ptr(kmNorth(p.km)), ptr(sankriLng)))
	return id
}

func (f *fixture) list(t *testing.T, caller uuid.UUID, q Query) Page {
	t.Helper()
	page, err := f.svc.List(context.Background(), caller, q)
	require.NoError(t, err)
	return page
}

func itemNames(items []Item) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.Traveller.DisplayName
	}
	return out
}

func (f *fixture) planOn(t *testing.T, user uuid.UUID, trip, dep string, visible bool) {
	t.Helper()
	d := tripfixture.Departure(t, f.db, dep)
	svc := plans.NewService(plans.NewRepository(f.db), catalog.NewRepository(f.db), database.NewTxManager(f.db), f.clk)
	_, err := svc.Put(context.Background(), user, tripfixture.Trip(t, f.db, trip), plans.Input{DepartureID: &d, Stage: plans.StageBooked, Visible: visible})
	require.NoError(t, err)
}

type noHook struct{}

func (noHook) OnBlock(context.Context, uuid.UUID, uuid.UUID, time.Time) error { return nil }

func (f *fixture) safety() *safety.Service {
	revoker := safety.RevokerFunc(func(context.Context, uuid.UUID, time.Time) (int, error) { return 0, nil })
	return safety.NewService(safety.NewRepository(f.db), revoker, noHook{}, database.NewTxManager(f.db), f.clk)
}

func TestNearbyIsReciprocal(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	me := f.user(t, "Me")

	_, err := f.svc.List(ctx, me, Query{})
	require.Equal(t, apperrors.CodeForbidden, apperrors.CodeOf(err), "not discoverable")
	_, err = f.svc.Map(ctx, me, 0)
	require.Equal(t, apperrors.CodeForbidden, apperrors.CodeOf(err))

	_, err = f.svc.UpdateSettings(ctx, me, SettingsUpdate{Discoverable: patch.Of(true)})
	require.NoError(t, err)
	_, err = f.svc.List(ctx, me, Query{})
	require.Equal(t, apperrors.CodeConflict, apperrors.CodeOf(err), "no location")
	require.Equal(t, ReasonLocationRequired, apperrors.Details(err)["reason"])

	require.NoError(t, f.svc.UpdateLocation(ctx, me, ptr(sankriLat), ptr(sankriLng)))
	require.Empty(t, f.list(t, me, Query{}).Items)

	f.clk.Advance(25 * time.Hour)
	_, err = f.svc.List(ctx, me, Query{})
	require.Equal(t, ReasonLocationRequired, apperrors.Details(err)["reason"], "a day-old location is stale")
	require.NoError(t, f.svc.UpdateLocation(ctx, me, ptr(sankriLat), ptr(sankriLng)))
	require.NoError(t, f.svc.ClearLocation(ctx, me))
	_, err = f.svc.Map(ctx, me, 0)
	require.Equal(t, ReasonLocationRequired, apperrors.Details(err)["reason"], "cleared location")
}

func TestNearbyRadiusReachAndOrder(t *testing.T) {
	f := newFixture(t)
	me := f.traveller(t, person{name: "Me", km: 0})
	f.traveller(t, person{name: "Same", km: 0.05, visibility: VisibilityNearbyOnly})
	f.traveller(t, person{name: "NearbyOnly4", km: 4, visibility: VisibilityNearbyOnly})
	f.traveller(t, person{name: "Within5_4", km: 4, visibility: VisibilityWithin5km})
	f.traveller(t, person{name: "Within10_8", km: 8, visibility: VisibilityWithin10km})
	f.traveller(t, person{name: "Hidden15", km: 15, visibility: VisibilityHidden})
	f.traveller(t, person{name: "Hidden25", km: 25, visibility: VisibilityHidden})

	five := f.list(t, me, Query{})
	require.Equal(t, []string{"Same", "Within5_4"}, itemNames(five.Items), "default 5 km; nearby_only reaches 2 km")
	require.Equal(t, 2, five.Total)
	require.Equal(t, 1, *five.Items[0].DistanceKm, "same cell shows 1 km")
	require.Equal(t, shownKm(t, 0, 4), *five.Items[1].DistanceKm)

	require.Equal(t, []string{"Same", "Within5_4", "Within10_8"}, itemNames(f.list(t, me, Query{RadiusKm: 10}).Items))

	twenty := f.list(t, me, Query{RadiusKm: 20})
	require.Equal(t, []string{"Same", "Within5_4", "Within10_8", "Hidden15"}, itemNames(twenty.Items), "hidden distances sort last")
	require.Nil(t, twenty.Items[3].DistanceKm)
	require.Equal(t, 4, twenty.Total)

	_, err := f.svc.List(context.Background(), me, Query{RadiusKm: 3})
	require.Equal(t, apperrors.CodeInvalid, apperrors.CodeOf(err))
	require.Contains(t, apperrors.Details(err), "radius_km")
}

func TestNearbyOrdersByMatchWithinADistance(t *testing.T) {
	f := newFixture(t)
	me := f.traveller(t, person{name: "Me", km: 0, interests: []string{"trekking", "mountains", "camping"}})
	f.traveller(t, person{name: "Low", km: 0.05, interests: []string{"beaches"}})
	f.traveller(t, person{name: "High", km: 0.05, interests: []string{"trekking", "mountains", "camping"}})

	page := f.list(t, me, Query{RadiusKm: 2})
	require.Equal(t, []string{"High", "Low"}, itemNames(page.Items))
	require.Greater(t, page.Items[0].Compatibility.MatchPercent, page.Items[1].Compatibility.MatchPercent)
}

func TestNearbyExclusions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	me := f.traveller(t, person{name: "Me", km: 0})
	ids := map[string]uuid.UUID{}
	for _, n := range []string{"Visible", "Stale", "Off", "BlockedByMe", "BlockedMe", "Suspended", "Paused", "Incomplete"} {
		ids[n] = f.traveller(t, person{name: n, km: 1})
	}
	_, err := f.db.Exec(`UPDATE user_locations SET updated_at = $2 WHERE user_id = $1`, ids["Stale"], f.clk.Now().Add(-25*time.Hour))
	require.NoError(t, err)
	_, err = f.svc.UpdateSettings(ctx, ids["Off"], SettingsUpdate{Discoverable: patch.Of(false)})
	require.NoError(t, err)
	sf := f.safety()
	_, _, err = sf.Block(ctx, me, ids["BlockedByMe"], nil)
	require.NoError(t, err)
	_, _, err = sf.Block(ctx, ids["BlockedMe"], me, nil)
	require.NoError(t, err)
	_, err = f.db.Exec(`UPDATE users SET status = 'suspended' WHERE id = $1`, ids["Suspended"])
	require.NoError(t, err)
	for i := 0; i < 3; i++ {
		_, _, err := sf.Report(ctx, f.user(t, "Reporter"), safety.ReportInput{TargetType: safety.TargetTypeUser, TargetID: ids["Paused"], Reason: "spam"})
		require.NoError(t, err)
	}
	_, err = f.db.Exec(`UPDATE user_profiles SET display_name = '' WHERE user_id = $1`, ids["Incomplete"])
	require.NoError(t, err)

	page := f.list(t, me, Query{RadiusKm: 20})
	require.Equal(t, []string{"Visible"}, itemNames(page.Items))
	require.Equal(t, 1, page.Total)
	view, err := f.svc.Map(ctx, me, 20)
	require.NoError(t, err)
	require.Equal(t, 1, view.Total)

	_, err = f.svc.UpdateSettings(ctx, ids["BlockedMe"], SettingsUpdate{})
	require.NoError(t, err)
	require.NotContains(t, itemNames(f.list(t, ids["BlockedMe"], Query{RadiusKm: 20}).Items), "Me", "blocks hide both ways")
}

func TestNearbyInterestsAndTrips(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	me := f.traveller(t, person{name: "Me", km: 0, interests: []string{"trekking", "camping"}})
	f.planOn(t, me, "kk", "kk-dec12", true)

	camper := f.traveller(t, person{name: "Camper", km: 1, interests: []string{"camping"}})
	f.traveller(t, person{name: "SecretCamper", km: 1, interests: []string{"camping"}, hideInts: true})
	f.planOn(t, camper, "kk", "kk-dec12", true)
	beach := f.traveller(t, person{name: "Beach", km: 1, interests: []string{"beaches"}})
	f.planOn(t, beach, "gokarna", "gk-jan", true)
	quiet := f.traveller(t, person{name: "QuietTrips", km: 1, interests: []string{"beaches"}, hideTrips: true})
	f.planOn(t, quiet, "kk", "kk-dec12", true)
	private := f.traveller(t, person{name: "PrivatePlan", km: 1, interests: []string{"beaches"}})
	f.planOn(t, private, "kk", "kk-dec12", false)

	byName := func(p Page) map[string]Item {
		out := map[string]Item{}
		for _, it := range p.Items {
			out[it.Traveller.DisplayName] = it
		}
		return out
	}
	all := byName(f.list(t, me, Query{}))
	require.Len(t, all, 5)
	require.Equal(t, []string{"camping"}, all["Camper"].Traveller.Interests)
	require.Empty(t, all["SecretCamper"].Traveller.Interests, "hidden interests are omitted")
	require.Empty(t, all["SecretCamper"].Compatibility.SharedInterests, "and do not leak through compatibility")
	require.Equal(t, []string{"camping"}, all["Camper"].Compatibility.SharedInterests)
	require.Len(t, all["Camper"].CommonTrips, 1)
	require.Equal(t, "Kedarkantha", all["Camper"].CommonTrips[0].Destination)
	require.Empty(t, all["QuietTrips"].CommonTrips, "hidden common trips")
	require.Empty(t, all["Beach"].CommonTrips, "no shared trip")
	require.Empty(t, all["PrivatePlan"].CommonTrips, "invisible plans are not common trips")

	require.Equal(t, []string{"Camper"}, itemNames(f.list(t, me, Query{Interest: "camping"}).Items), "interest filter skips hidden interests")
	_, err := f.svc.List(ctx, me, Query{Interest: "skydiving"})
	require.Contains(t, apperrors.Details(err), "interest")

	kk := tripfixture.Trip(t, f.db, "kk")
	onTrip := f.list(t, me, Query{TripID: &kk, RadiusKm: 20})
	require.Equal(t, []string{"Camper"}, itemNames(onTrip.Items), "visible plan on the trip and sharing trips")
	require.Equal(t, 1, onTrip.Total)
	require.Equal(t, []string{"Camper"}, itemNames(f.list(t, me, Query{Filter: FilterSameTrips}).Items))
	gk := tripfixture.Trip(t, f.db, "gokarna")
	require.Equal(t, []string{"Beach"}, itemNames(f.list(t, me, Query{TripID: &gk}).Items), "trip filter needs no plan of the caller")

	_, err = f.svc.List(ctx, me, Query{Filter: "friends"})
	require.Contains(t, apperrors.Details(err), "filter")
}

func TestNearbyCursor(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	me := f.traveller(t, person{name: "Me", km: 0})
	for _, n := range []string{"A", "B", "C", "D", "E"} {
		f.traveller(t, person{name: n, km: 1})
	}

	first, err := f.svc.List(ctx, me, Query{Limit: 2})
	require.NoError(t, err)
	require.Len(t, first.Items, 2)
	require.Equal(t, 5, first.Total)
	require.NotEmpty(t, first.NextCursor)
	second, err := f.svc.List(ctx, me, Query{Limit: 2, Cursor: first.NextCursor})
	require.NoError(t, err)
	third, err := f.svc.List(ctx, me, Query{Limit: 2, Cursor: second.NextCursor})
	require.NoError(t, err)
	require.Empty(t, third.NextCursor)
	seen := append(append(itemNames(first.Items), itemNames(second.Items)...), itemNames(third.Items)...)
	require.ElementsMatch(t, []string{"A", "B", "C", "D", "E"}, seen)

	_, err = f.svc.List(ctx, me, Query{Limit: 2, RadiusKm: 10, Cursor: first.NextCursor})
	require.Contains(t, apperrors.Details(err), "cursor", "cursor from another radius")

	require.NoError(t, f.svc.UpdateLocation(ctx, me, ptr(kmNorth(3)), ptr(sankriLng)))
	_, err = f.svc.List(ctx, me, Query{Limit: 2, Cursor: first.NextCursor})
	require.Equal(t, apperrors.CodeConflict, apperrors.CodeOf(err), "caller moved")
	require.Equal(t, ReasonLocationChanged, apperrors.Details(err)["reason"])
}

func TestNearbyMapPins(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	me := f.traveller(t, person{name: "Me", km: 0})
	shown := f.traveller(t, person{name: "Shown", km: 1, visibility: VisibilityWithin5km})
	f.traveller(t, person{name: "Hidden", km: 1, visibility: VisibilityHidden})

	view, err := f.svc.Map(ctx, me, 5)
	require.NoError(t, err)
	require.Equal(t, 1, view.Total, "hidden users are not on the map")
	require.Len(t, view.Pins, 1)
	pin := view.Pins[0]
	require.Equal(t, shown, pin.UserID)
	require.NotEqual(t, kmNorth(1), pin.Latitude, "never the reported point")

	cell, err := toCell(kmNorth(1), sankriLng)
	require.NoError(t, err)
	center, err := cellCenter(cell)
	require.NoError(t, err)
	d := h3.GreatCircleDistanceKm(center, h3.NewLatLng(pin.Latitude, pin.Longitude))
	require.LessOrEqual(t, d, 0.501)
	require.GreaterOrEqual(t, d, 0.099)

	f.clk.Advance(time.Hour)
	again, err := f.svc.Map(ctx, me, 5)
	require.NoError(t, err)
	require.Equal(t, pin, again.Pins[0], "stable within the day")

	_, err = f.svc.Map(ctx, me, 7)
	require.Contains(t, apperrors.Details(err), "radius_km")
}

func TestHTTPNearby(t *testing.T) {
	f, r, logs := newHTTPFixture(t, Limiters{Search: ratelimit.New(3, time.Hour)})
	me := f.traveller(t, person{name: "Me", km: 0})
	other := f.traveller(t, person{name: "Other", km: 1, visibility: VisibilityWithin5km})
	stranger := f.user(t, "Stranger")

	rec, out := do(t, r, http.MethodGet, "/api/v1/nearby?radius_km=5", "", me)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, float64(1), out["total"])
	require.Nil(t, out["next_cursor"])
	items := out["travellers"].([]any)
	require.Len(t, items, 1)
	item := items[0].(map[string]any)
	require.Equal(t, other.String(), item["traveller"].(map[string]any)["id"])
	require.Equal(t, float64(shownKm(t, 0, 1)), item["distance_km"])
	require.Contains(t, item, "compatibility")
	require.Equal(t, []any{}, item["common_trips"])
	require.ElementsMatch(t, []any{"trekking", "mountains"}, item["interests"])
	for _, leak := range []string{"h3_cell", "latitude", "phone", "date_of_birth"} {
		require.NotContains(t, rec.Body.String(), leak)
	}

	rec, out = do(t, r, http.MethodGet, "/api/v1/nearby/map?radius_km=5", "", me)
	require.Equal(t, http.StatusOK, rec.Code)
	pins := out["pins"].([]any)
	require.Len(t, pins, 1)
	require.Equal(t, other.String(), pins[0].(map[string]any)["user_id"])
	require.Contains(t, pins[0], "latitude")

	rec, out = do(t, r, http.MethodGet, "/api/v1/nearby?radius_km=3", "", me)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, errorDetails(out), "radius_km")
	rec, out = do(t, r, http.MethodGet, "/api/v1/nearby?trip_id=kk", "", me)
	require.Equal(t, http.StatusBadRequest, rec.Code, "parse errors do not use the quota")
	require.Contains(t, errorDetails(out), "trip_id")

	rec, _ = do(t, r, http.MethodGet, "/api/v1/nearby", "", me)
	require.Equal(t, http.StatusOK, rec.Code)
	rec, out = do(t, r, http.MethodGet, "/api/v1/nearby/map", "", me)
	require.Equal(t, http.StatusTooManyRequests, rec.Code, "list and map share 60/hour")
	require.Equal(t, "too_many_requests", out["error"].(map[string]any)["code"])

	rec, _ = do(t, r, http.MethodGet, "/api/v1/nearby", "", stranger)
	require.Equal(t, http.StatusForbidden, rec.Code)
	rec, _ = do(t, r, http.MethodGet, "/api/v1/nearby", "", uuid.Nil)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
	require.NotContains(t, logs.String(), "31.07")
}

func TestHTTPNearbyLocationRequired(t *testing.T) {
	f, r, _ := newHTTPFixture(t, Limiters{})
	me := f.user(t, "Me")
	_, err := f.svc.UpdateSettings(context.Background(), me, SettingsUpdate{Discoverable: patch.Of(true)})
	require.NoError(t, err)

	rec, out := do(t, r, http.MethodGet, "/api/v1/nearby", "", me)
	require.Equal(t, http.StatusConflict, rec.Code)
	require.Equal(t, ReasonLocationRequired, errorDetails(out)["reason"])
}
