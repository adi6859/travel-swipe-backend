package crews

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
	NewHandler(f.svc, responder, fakeAuth(responder), f.clk).RegisterRoutes(r.Group("/api/v1"))
	return f, r
}

func do(t *testing.T, r http.Handler, method, path, body string, userID uuid.UUID) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rd)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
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

func errorDetails(out map[string]any) map[string]any {
	d, _ := out["error"].(map[string]any)["details"].(map[string]any)
	return d
}

func TestHTTPCrewLifecycle(t *testing.T) {
	f, r := newHTTPFixture(t)
	owner, admin, member, man := f.woman(t, "Asha"), f.woman(t, "Bela"), f.woman(t, "Chitra"), f.man(t, "Ravi")
	dep := tripfixture.Departure(t, f.db, "kk-dec12")
	body := `{"trip_id":"` + f.kk.String() + `","departure_id":"` + dep.String() + `","name":"Snow crew","capacity":6,"join_policy":"request","women_only":true,"min_age":21}`

	rec, out := do(t, r, http.MethodPost, "/api/v1/crews", body, owner)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	require.Equal(t, "open", out["status"])
	require.EqualValues(t, 1, out["member_count"])
	require.EqualValues(t, 5, out["spots_left"])
	require.Equal(t, "owner", out["my_role"])
	require.Equal(t, "2026-12-12", out["start_date"])
	require.Nil(t, out["month"])
	require.Equal(t, "Kedarkantha Trip", out["trip"].(map[string]any)["title"])
	require.Len(t, out["members"], 1)
	require.Equal(t, owner.String(), out["owner"].(map[string]any)["id"])
	require.NotContains(t, rec.Body.String(), "1996-06-15", "cards carry an age, never the birth date")
	crew := uuid.MustParse(out["id"].(string))
	path := "/api/v1/crews/" + crew.String()
	f.join(t, crew, admin, RoleAdmin)
	f.join(t, crew, member, RoleMember)

	rec, out = do(t, r, http.MethodPost, "/api/v1/crews", strings.Replace(body, `"capacity":6`, `"capacity":1,"month":"2026-12"`, 1), owner)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, errorDetails(out), "capacity")
	require.Contains(t, errorDetails(out), "departure_id")
	rec, out = do(t, r, http.MethodPost, "/api/v1/crews", strings.Replace(body, `"capacity":6`, `"capacity":"six"`, 1), owner)
	require.Equal(t, http.StatusBadRequest, rec.Code, "wrong types are rejected")
	rec, _ = do(t, r, http.MethodPost, "/api/v1/crews", strings.Replace(body, `"capacity":6`, `"capacity":6,"colour":"red"`, 1), owner)
	require.Equal(t, http.StatusBadRequest, rec.Code, "unknown fields are rejected")
	rec, out = do(t, r, http.MethodPost, "/api/v1/crews", body, man)
	require.Equal(t, http.StatusForbidden, rec.Code)
	require.Equal(t, ReasonWomenOnly, errorDetails(out)["reason"])
	incomplete := tripfixture.User(t, f.db, tripfixture.Person{Name: "Nia"})
	rec, out = do(t, r, http.MethodPost, "/api/v1/crews", body, incomplete)
	require.Equal(t, http.StatusConflict, rec.Code)
	require.Equal(t, ReasonProfileIncomplete, errorDetails(out)["reason"])
	rec, _ = do(t, r, http.MethodPost, "/api/v1/crews", body, uuid.Nil)
	require.Equal(t, http.StatusUnauthorized, rec.Code)

	stranger := f.woman(t, "Deepa")
	rec, out = do(t, r, http.MethodGet, path, "", stranger)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Nil(t, out["members"], "non-members get no member list")
	require.Nil(t, out["my_role"])
	require.EqualValues(t, 3, out["member_count"])
	require.NotNil(t, out["owner"])
	rec, _ = do(t, r, http.MethodGet, path, "", man)
	require.Equal(t, http.StatusNotFound, rec.Code, "ineligible non-members cannot see it")
	rec, _ = do(t, r, http.MethodGet, "/api/v1/crews/not-a-uuid", "", owner)
	require.Equal(t, http.StatusNotFound, rec.Code)

	rec, out = do(t, r, http.MethodGet, "/api/v1/trips/"+f.kk.String()+"/crews", "", stranger)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Len(t, out["crews"], 1)
	require.Nil(t, out["next_cursor"])
	rec, out = do(t, r, http.MethodGet, "/api/v1/trips/"+f.kk.String()+"/crews", "", man)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Empty(t, out["crews"])
	rec, _ = do(t, r, http.MethodGet, "/api/v1/trips/"+f.kk.String()+"/crews?departure_id=x", "", stranger)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	rec, _ = do(t, r, http.MethodGet, "/api/v1/trips/"+f.kk.String()+"/crews?limit=51", "", stranger)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	rec, _ = do(t, r, http.MethodGet, "/api/v1/trips/"+uuid.Must(uuid.NewV7()).String()+"/crews", "", stranger)
	require.Equal(t, http.StatusNotFound, rec.Code)

	rec, out = do(t, r, http.MethodPatch, path, `{"name":"Dawn patrol","capacity":3}`, admin)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "Dawn patrol", out["name"])
	require.Equal(t, "full", out["status"])
	rec, out = do(t, r, http.MethodPatch, path, `{"women_only":false,"month":"2027-01"}`, owner)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, errorDetails(out), "women_only")
	require.Contains(t, errorDetails(out), "month")
	rec, _ = do(t, r, http.MethodPatch, path, `{"capacity":2}`, owner)
	require.Equal(t, http.StatusConflict, rec.Code)
	rec, _ = do(t, r, http.MethodPatch, path, `{"name":null}`, owner)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	rec, _ = do(t, r, http.MethodPatch, path, `{"name":"Members crew"}`, member)
	require.Equal(t, http.StatusForbidden, rec.Code)

	rec, out = do(t, r, http.MethodGet, "/api/v1/users/me/crews", "", member)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Len(t, out["crews"], 1)
	require.Equal(t, "member", out["crews"].([]any)[0].(map[string]any)["my_role"])
	rec, _ = do(t, r, http.MethodGet, "/api/v1/users/me/crews?when=soon", "", member)
	require.Equal(t, http.StatusBadRequest, rec.Code)

	rec, _ = do(t, r, http.MethodDelete, path, "", admin)
	require.Equal(t, http.StatusForbidden, rec.Code)
	rec, _ = do(t, r, http.MethodDelete, path, "", owner)
	require.Equal(t, http.StatusNoContent, rec.Code)
	rec, _ = do(t, r, http.MethodGet, path, "", stranger)
	require.Equal(t, http.StatusNotFound, rec.Code)
	rec, out = do(t, r, http.MethodGet, "/api/v1/users/me/crews?when=past", "", member)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "disbanded", out["crews"].([]any)[0].(map[string]any)["status"])
}
