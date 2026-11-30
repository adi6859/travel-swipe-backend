package matching

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/adi6859/travel-swipe-backend/internal/modules/users"
	"github.com/adi6859/travel-swipe-backend/internal/platform/httpx"
	"github.com/adi6859/travel-swipe-backend/internal/testutil/tripfixture"
	"github.com/adi6859/travel-swipe-backend/pkg/ctxutil"
	apperrors "github.com/adi6859/travel-swipe-backend/pkg/errors"
)

func init() {
	gin.SetMode(gin.TestMode)
}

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

func newHTTPFixture(t *testing.T) (*fixture, *gin.Engine) {
	t.Helper()
	f := newFixture(t)
	responder := httpx.NewResponder(slog.New(slog.NewJSONHandler(io.Discard, nil)))
	r := gin.New()
	api := r.Group("/api/v1")
	users.NewHandler(users.NewService(users.NewRepository(f.db), f.clk), responder, fakeAuth(responder)).RegisterRoutes(api)
	NewHandler(f.svc, responder, fakeAuth(responder), f.clk).RegisterRoutes(api)
	return f, r
}

func call(t *testing.T, r http.Handler, path string, userID uuid.UUID) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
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

func TestHTTPProfileAndRouting(t *testing.T) {
	f, r := newHTTPFixture(t)
	me := f.traveller(t, "Me", "female", hiker)
	other := f.traveller(t, "Other", "prefer_not_to_say", hiker)

	rec, out := call(t, r, "/api/v1/users/me", me)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, out, "phone", "/users/me still reaches the account endpoint")

	rec, out = call(t, r, "/api/v1/users/"+other.String(), me)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "Other", out["display_name"])
	require.Equal(t, float64(30), out["age"])
	require.Nil(t, out["gender"], "prefer_not_to_say is masked")
	require.Equal(t, []any{"mountains", "trekking"}, out["interests"])
	require.Equal(t, "nature", out["travel_dna"].(map[string]any)["dimensions"].([]any)[0].(map[string]any)["key"])
	viewer := out["viewer"].(map[string]any)
	require.Equal(t, false, viewer["is_self"])
	require.Equal(t, false, viewer["blocked_by_me"])
	require.Equal(t, "wave_sent", viewer["connection_status"])
	require.Equal(t, float64(2), viewer["mutual_connections"])
	require.Equal(t, []any{}, viewer["shared_plans"])
	require.Equal(t, float64(75), viewer["compatibility"].(map[string]any)["match_percent"])
	raw := rec.Body.String()
	for _, secret := range []string{"phone", "date_of_birth", "1996-06-15", "+9195", `"status"`, "active", "session"} {
		require.NotContains(t, raw, secret)
	}

	rec, out = call(t, r, "/api/v1/users/"+me.String(), me)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, true, out["viewer"].(map[string]any)["is_self"])
	require.Nil(t, out["viewer"].(map[string]any)["compatibility"])
	require.Equal(t, "none", out["viewer"].(map[string]any)["connection_status"])

	rec, _ = call(t, r, "/api/v1/users/not-a-uuid", me)
	require.Equal(t, http.StatusNotFound, rec.Code)
	rec, _ = call(t, r, "/api/v1/users/"+uuid.NewString(), me)
	require.Equal(t, http.StatusNotFound, rec.Code)
	rec, _ = call(t, r, "/api/v1/users/"+other.String(), uuid.Nil)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestHTTPCoTravellersAndMatches(t *testing.T) {
	f, r := newHTTPFixture(t)
	me := f.traveller(t, "Me", "female", hiker)
	man := f.traveller(t, "Man", "male", hiker)
	kk := tripfixture.Trip(t, f.db, "kk").String()
	path := "/api/v1/trips/" + kk + "/co-travellers"

	rec, _ := call(t, r, path, me)
	require.Equal(t, http.StatusForbidden, rec.Code)
	f.planDep(t, me, "kk", "kk-dec12", true)
	f.planMonth(t, man, "kk", "2026-12", true)

	rec, out := call(t, r, path, me)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, float64(1), out["total"])
	item := out["co_travellers"].([]any)[0].(map[string]any)
	require.Equal(t, "Man", item["traveller"].(map[string]any)["display_name"])
	require.NotContains(t, item["traveller"], "date_of_birth")
	require.Equal(t, "2026-12", item["plan"].(map[string]any)["month"])
	require.Equal(t, float64(75), item["compatibility"].(map[string]any)["match_percent"])
	require.Nil(t, out["next_cursor"])

	for _, q := range []string{"?min_age=40&max_age=30", "?min_age=x", "?women_only=yes", "?limit=51", "?cursor=bad"} {
		rec, _ = call(t, r, path+q, me)
		require.Equal(t, http.StatusBadRequest, rec.Code, q)
	}
	rec, out = call(t, r, path+"?women_only=true", me)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, float64(0), out["total"])
	rec, _ = call(t, r, path+"?women_only=true", man)
	require.Equal(t, http.StatusForbidden, rec.Code)

	rec, out = call(t, r, "/api/v1/users/me/matches", me)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Nil(t, out["reason"])
	m := out["matches"].([]any)[0].(map[string]any)
	require.Equal(t, "Kedarkantha", m["shared_plans"].([]any)[0].(map[string]any)["destination"])

	loner := f.traveller(t, "Loner", "male", hiker)
	rec, out = call(t, r, "/api/v1/users/me/matches", loner)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "no_visible_plans", out["reason"])
	require.Equal(t, []any{}, out["matches"])
}
