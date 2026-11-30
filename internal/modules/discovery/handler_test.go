package discovery

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/adi6859/travel-swipe-backend/internal/modules/catalog"
	"github.com/adi6859/travel-swipe-backend/internal/modules/travelprofile"
	"github.com/adi6859/travel-swipe-backend/internal/platform/httpx"
	"github.com/adi6859/travel-swipe-backend/internal/platform/ratelimit"
	"github.com/adi6859/travel-swipe-backend/pkg/ctxutil"
	apperrors "github.com/adi6859/travel-swipe-backend/pkg/errors"
)

func init() {
	gin.SetMode(gin.TestMode)
}

// fakeAuth mimics auth.RequireAuth: "Bearer <user-id>" authenticates that user.
func fakeAuth(responder *httpx.Responder) gin.HandlerFunc {
	return func(c *gin.Context) {
		id := strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer ")
		if _, err := uuid.Parse(id); err != nil {
			responder.Abort(c, apperrors.AccessTokenInvalid("missing or malformed bearer token"))
			return
		}
		c.Request = c.Request.WithContext(ctxutil.WithUserID(c.Request.Context(), id))
		c.Next()
	}
}

func newHTTPFixture(t *testing.T, limiter *ratelimit.Limiter) (*fixture, *gin.Engine) {
	t.Helper()
	f := newFixture(t)
	responder := httpx.NewResponder(slog.New(slog.NewJSONHandler(io.Discard, nil)))
	r := gin.New()
	api := r.Group("/api/v1")
	NewHandler(f.svc, responder, fakeAuth(responder), limiter).RegisterRoutes(api)
	catalog.NewHandler(f.catalog, responder, fakeAuth(responder)).RegisterRoutes(api)
	return f, r
}

func call(t *testing.T, r http.Handler, method, path, body string, userID uuid.UUID) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rdr)
	req.Header.Set("Content-Type", "application/json")
	if userID != uuid.Nil {
		req.Header.Set("Authorization", "Bearer "+userID.String())
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	out := map[string]any{}
	if rec.Body.Len() > 0 {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out), rec.Body.String())
	}
	return rec, out
}

func errorDetails(body map[string]any) map[string]any {
	e, _ := body["error"].(map[string]any)
	d, _ := e["details"].(map[string]any)
	return d
}

func TestHTTPDiscoveryRequiresAuth(t *testing.T) {
	_, r := newHTTPFixture(t, nil)
	for _, rt := range [][2]string{
		{http.MethodGet, "/api/v1/feed"},
		{http.MethodPost, "/api/v1/trips/" + uuid.NewString() + "/swipe"},
		{http.MethodGet, "/api/v1/users/me/saved-trips"},
		{http.MethodPut, "/api/v1/users/me/saved-trips/" + uuid.NewString()},
		{http.MethodDelete, "/api/v1/users/me/saved-trips/" + uuid.NewString()},
		{http.MethodGet, "/api/v1/users/me/travel-dna"},
	} {
		rec, _ := call(t, r, rt[0], rt[1], "", uuid.Nil)
		require.Equal(t, http.StatusUnauthorized, rec.Code, rt[1])
	}
}

func TestHTTPFeed(t *testing.T) {
	f, r := newHTTPFixture(t, nil)
	u := f.user(t)
	f.setProfile(t, u, travelprofile.Profile{
		Interests: []string{"trekking", "mountains"}, TravelStyles: []string{"adventure"}, BudgetBand: sp("mid_range"),
	})

	rec, body := call(t, r, http.MethodGet, "/api/v1/feed?limit=1", "", u)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "personalized", body["mode"])
	card := body["trips"].([]any)[0].(map[string]any)
	require.Equal(t, "Kedarkantha", card["destination"])
	require.Equal(t, float64(0), card["interested_count"])
	match := card["match"].(map[string]any)
	require.Equal(t, float64(100), match["match_percent"], "shares both trip interests, within budget, adventure style")
	require.Equal(t, []any{"shared_interests", "within_budget", "travel_style"}, match["reasons"].([]any)[:3])
	require.Equal(t, []any{"mountains", "trekking"}, match["shared_interests"])

	cursor := body["next_cursor"].(string)
	rec, body = call(t, r, http.MethodGet, "/api/v1/feed?limit=30&cursor="+url.QueryEscape(cursor), "", u)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Len(t, body["trips"], 3)
	require.Nil(t, body["next_cursor"])

	for _, q := range []string{"limit=0", "limit=31", "limit=x", "cursor=garbage"} {
		rec, body = call(t, r, http.MethodGet, "/api/v1/feed?"+q, "", u)
		require.Equal(t, http.StatusBadRequest, rec.Code, q)
		require.NotEmpty(t, errorDetails(body), q)
	}

	f.clk.Advance(time.Minute)
	f.setProfile(t, u, travelprofile.Profile{Interests: []string{"beaches"}})
	rec, _ = call(t, r, http.MethodGet, "/api/v1/feed?cursor="+url.QueryEscape(cursor), "", u)
	require.Equal(t, http.StatusConflict, rec.Code)

	newcomer := f.user(t)
	rec, body = call(t, r, http.MethodGet, "/api/v1/feed", "", newcomer)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "popular", body["mode"])
	first := body["trips"].([]any)[0].(map[string]any)
	require.Contains(t, first["match"].(map[string]any), "match_percent")
	require.Nil(t, first["match"].(map[string]any)["match_percent"])
}

func TestHTTPSwipeAndDetailFlags(t *testing.T) {
	f, r := newHTTPFixture(t, nil)
	u, other := f.user(t), f.user(t)
	kk := f.trip(t, "kk").String()

	rec, body := call(t, r, http.MethodPost, "/api/v1/trips/"+kk+"/swipe", `{"action":"interested"}`, u)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, map[string]any{"action": "interested", "saved": true, "interested": true}, body)

	rec, body = call(t, r, http.MethodGet, "/api/v1/trips/"+kk, "", u)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, true, body["saved"])
	require.Equal(t, true, body["interested"])
	require.Equal(t, float64(1), body["interested_count"])
	_, body = call(t, r, http.MethodGet, "/api/v1/trips/"+kk, "", other)
	require.Equal(t, false, body["saved"])
	require.Equal(t, false, body["interested"])
	require.Equal(t, float64(1), body["interested_count"])

	rec, body = call(t, r, http.MethodPost, "/api/v1/trips/"+kk+"/swipe", `{"action":"like"}`, u)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, errorDetails(body), "action")
	rec, _ = call(t, r, http.MethodPost, "/api/v1/trips/"+kk+"/swipe", `{"action":"skip","weight":2}`, u)
	require.Equal(t, http.StatusBadRequest, rec.Code, "unknown keys are rejected")
	rec, _ = call(t, r, http.MethodPost, "/api/v1/trips/not-a-uuid/swipe", `{"action":"skip"}`, u)
	require.Equal(t, http.StatusNotFound, rec.Code)
	rec, _ = call(t, r, http.MethodPost, "/api/v1/trips/"+uuid.NewString()+"/swipe", `{"action":"skip"}`, u)
	require.Equal(t, http.StatusNotFound, rec.Code)

	_, err := f.db.Exec(`UPDATE trips SET status = 'expired' WHERE id = $1`, f.trip(t, "triund"))
	require.NoError(t, err)
	rec, _ = call(t, r, http.MethodPost, "/api/v1/trips/"+f.trip(t, "triund").String()+"/swipe", `{"action":"maybe"}`, u)
	require.Equal(t, http.StatusConflict, rec.Code)
}

func TestHTTPSwipeRateLimit(t *testing.T) {
	f, r := newHTTPFixture(t, ratelimit.New(2, time.Hour))
	u := f.user(t)
	path := "/api/v1/trips/" + f.trip(t, "kk").String() + "/swipe"
	for range 2 {
		rec, _ := call(t, r, http.MethodPost, path, `{"action":"skip"}`, u)
		require.Equal(t, http.StatusOK, rec.Code)
	}
	rec, body := call(t, r, http.MethodPost, path, `{"action":"skip"}`, u)
	require.Equal(t, http.StatusTooManyRequests, rec.Code)
	require.NotEmpty(t, rec.Header().Get("Retry-After"))
	require.Equal(t, true, body["error"].(map[string]any)["retryable"])

	rec, _ = call(t, r, http.MethodPost, path, `{"action":"skip"}`, f.user(t))
	require.Equal(t, http.StatusOK, rec.Code, "limit is per user")
}

func TestHTTPSavedTrips(t *testing.T) {
	f, r := newHTTPFixture(t, nil)
	u := f.user(t)
	base := "/api/v1/users/me/saved-trips/"

	rec, _ := call(t, r, http.MethodPut, base+f.trip(t, "kk").String(), "", u)
	require.Equal(t, http.StatusNoContent, rec.Code)
	rec, _ = call(t, r, http.MethodPut, base+f.trip(t, "kk").String(), "", u)
	require.Equal(t, http.StatusNoContent, rec.Code, "idempotent")
	f.clk.Advance(time.Minute)
	rec, _ = call(t, r, http.MethodPut, base+f.trip(t, "gokarna").String(), "", u)
	require.Equal(t, http.StatusNoContent, rec.Code)
	rec, _ = call(t, r, http.MethodPut, base+"not-a-uuid", "", u)
	require.Equal(t, http.StatusNotFound, rec.Code)
	rec, _ = call(t, r, http.MethodPut, base+uuid.NewString(), "", u)
	require.Equal(t, http.StatusNotFound, rec.Code)

	_, err := f.db.Exec(`UPDATE trips SET status = 'expired' WHERE id = $1`, f.trip(t, "kk"))
	require.NoError(t, err)
	rec, body := call(t, r, http.MethodGet, "/api/v1/users/me/saved-trips?limit=1", "", u)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	first := body["trips"].([]any)[0].(map[string]any)
	require.Equal(t, "Gokarna", first["destination"])
	require.Equal(t, true, first["bookable"])
	require.Equal(t, false, first["interested"])
	require.Equal(t, "2026-10-01T10:01:00Z", first["saved_at"])
	cursor := body["next_cursor"].(string)

	rec, body = call(t, r, http.MethodGet, "/api/v1/users/me/saved-trips?cursor="+url.QueryEscape(cursor), "", u)
	require.Equal(t, http.StatusOK, rec.Code)
	expired := body["trips"].([]any)[0].(map[string]any)
	require.Equal(t, "Kedarkantha", expired["destination"])
	require.Equal(t, false, expired["bookable"])
	require.Nil(t, body["next_cursor"])

	rec, _ = call(t, r, http.MethodGet, "/api/v1/users/me/saved-trips?limit=51", "", u)
	require.Equal(t, http.StatusBadRequest, rec.Code)

	for _, path := range []string{base + f.trip(t, "kk").String(), base + f.trip(t, "kk").String(), base + "not-a-uuid"} {
		rec, _ = call(t, r, http.MethodDelete, path, "", u)
		require.Equal(t, http.StatusNoContent, rec.Code, path)
	}
}

func TestHTTPTravelDNA(t *testing.T) {
	f, r := newHTTPFixture(t, nil)
	u := f.user(t)
	f.setProfile(t, u, travelprofile.Profile{Interests: []string{"street_food", "cafes"}})

	rec, body := call(t, r, http.MethodGet, "/api/v1/users/me/travel-dna", "", u)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, float64(0), body["based_on_swipes"])
	dims := body["dimensions"].([]any)
	require.Len(t, dims, 7)
	require.Equal(t, map[string]any{"key": "food", "score": float64(100)}, dims[0])
}
