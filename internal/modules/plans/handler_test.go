package plans

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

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

func TestHTTPPlans(t *testing.T) {
	f := newFixture(t)
	responder := httpx.NewResponder(slog.New(slog.NewJSONHandler(io.Discard, nil)))
	r := gin.New()
	NewHandler(f.svc, responder, fakeAuth(responder)).RegisterRoutes(r.Group("/api/v1"))
	u := tripfixture.User(t, f.db, complete)
	kk := f.trip(t, "kk").String()
	dep := f.dep(t, "kk-dec12").String()

	rec, out := call(t, r, http.MethodPut, "/api/v1/trips/"+kk+"/plan", `{"departure_id":"`+dep+`","stage":"interested"}`, u)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, false, out["visible_to_co_travellers"])
	require.Equal(t, "2026-12-12", out["start_date"])
	require.Equal(t, dep, out["departure_id"])
	require.Nil(t, out["month"])

	rec, out = call(t, r, http.MethodPut, "/api/v1/trips/"+kk+"/plan", `{"month":"2027-01","stage":"booked","visible_to_co_travellers":true}`, u)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "2027-01", out["month"])
	require.Equal(t, true, out["visible_to_co_travellers"])

	for body, field := range map[string]string{
		`{"stage":"booked"}`:                                                "departure_id",
		`{"month":"Jan 2027","stage":"booked"}`:                             "month",
		`{"departure_id":"x","stage":"booked"}`:                             "departure_id",
		`{"month":"2027-01","stage":"booked","departure_id":"` + dep + `"}`: "departure_id",
	} {
		rec, out = call(t, r, http.MethodPut, "/api/v1/trips/"+kk+"/plan", body, u)
		require.Equal(t, http.StatusBadRequest, rec.Code, body)
		require.Contains(t, errorDetails(out), field, body)
	}
	rec, _ = call(t, r, http.MethodPut, "/api/v1/trips/"+kk+"/plan", `{"month":"2027-01","stage":"booked","public":true}`, u)
	require.Equal(t, http.StatusBadRequest, rec.Code, "unknown keys are rejected")
	rec, _ = call(t, r, http.MethodPut, "/api/v1/trips/nope/plan", `{"month":"2027-01","stage":"booked"}`, u)
	require.Equal(t, http.StatusNotFound, rec.Code)

	incomplete := tripfixture.User(t, f.db, tripfixture.Person{})
	rec, _ = call(t, r, http.MethodPut, "/api/v1/trips/"+kk+"/plan", `{"month":"2027-01","stage":"booked","visible_to_co_travellers":true}`, incomplete)
	require.Equal(t, http.StatusConflict, rec.Code)

	rec, out = call(t, r, http.MethodGet, "/api/v1/users/me/plans?limit=1", "", u)
	require.Equal(t, http.StatusOK, rec.Code)
	plan := out["plans"].([]any)[0].(map[string]any)
	require.Equal(t, "Kedarkantha", plan["trip"].(map[string]any)["destination"])
	require.Nil(t, out["next_cursor"])
	rec, _ = call(t, r, http.MethodGet, "/api/v1/users/me/plans?when=later", "", u)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	rec, _ = call(t, r, http.MethodGet, "/api/v1/users/me/plans?cursor="+url.QueryEscape("bad"), "", u)
	require.Equal(t, http.StatusBadRequest, rec.Code)

	for range 2 {
		rec, _ = call(t, r, http.MethodDelete, "/api/v1/trips/"+kk+"/plan", "", u)
		require.Equal(t, http.StatusNoContent, rec.Code)
	}
}
