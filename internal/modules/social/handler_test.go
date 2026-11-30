package social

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

func TestHTTPWaveFlow(t *testing.T) {
	f, r := newHTTPFixture(t)
	a, b := f.user(t, "Asha"), f.user(t, "Bela")
	kk := tripfixture.Trip(t, f.db, "kk")
	wavePath := func(id uuid.UUID) string { return "/api/v1/users/" + id.String() + "/waves" }

	rec, out := do(t, r, http.MethodPost, wavePath(b), `{"trip_id":"`+kk.String()+`","note":"Trek together?"}`, a)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	require.Equal(t, "pending", out["status"])
	wave := out["wave"].(map[string]any)
	require.Equal(t, "Trek together?", wave["note"])
	require.Nil(t, out["connection"])
	waveID := wave["id"].(string)

	rec, out = do(t, r, http.MethodPost, wavePath(b), "", a)
	require.Equal(t, http.StatusOK, rec.Code, "an empty body is allowed and a repeat returns the wave")
	require.Equal(t, waveID, out["wave"].(map[string]any)["id"])

	rec, out = do(t, r, http.MethodGet, "/api/v1/waves/received", "", b)
	require.Equal(t, http.StatusOK, rec.Code)
	items := out["waves"].([]any)
	require.Len(t, items, 1)
	item := items[0].(map[string]any)
	require.Equal(t, "Asha", item["traveller"].(map[string]any)["display_name"])
	require.Equal(t, "Kedarkantha", item["trip"].(map[string]any)["destination"])
	require.NotContains(t, rec.Body.String(), "phone")
	require.NotContains(t, rec.Body.String(), "1996-06-15")

	rec, out = do(t, r, http.MethodPost, wavePath(a), `{}`, b)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "matched", out["status"])
	require.Equal(t, "matched", out["wave"].(map[string]any)["status"])
	require.Equal(t, a.String(), out["connection"].(map[string]any)["user_id"])
	require.Contains(t, out["compatibility"].(map[string]any)["shared_interests"], "trekking")

	rec, out = do(t, r, http.MethodGet, "/api/v1/users/me/connections?q=bel", "", a)
	require.Equal(t, http.StatusOK, rec.Code)
	conns := out["connections"].([]any)
	require.Len(t, conns, 1)
	require.Equal(t, b.String(), conns[0].(map[string]any)["traveller"].(map[string]any)["id"])
	require.Equal(t, kk.String(), conns[0].(map[string]any)["trip_id"])

	rec, _ = do(t, r, http.MethodPost, wavePath(b), "", a)
	require.Equal(t, http.StatusConflict, rec.Code, "already connected")

	rec, _ = do(t, r, http.MethodDelete, "/api/v1/users/me/connections/"+b.String(), "", a)
	require.Equal(t, http.StatusNoContent, rec.Code)
	rec, _ = do(t, r, http.MethodDelete, "/api/v1/users/me/connections/not-a-uuid", "", a)
	require.Equal(t, http.StatusNoContent, rec.Code)
}

func TestHTTPAcceptDeclineCancel(t *testing.T) {
	f, r := newHTTPFixture(t)
	a, b, c := f.user(t, "Asha"), f.user(t, "Bela"), f.user(t, "Chitra")
	w1 := f.send(t, a, b).Wave.ID.String()
	w2 := f.send(t, c, b).Wave.ID.String()

	rec, _ := do(t, r, http.MethodPost, "/api/v1/waves/"+w1+"/accept", "", c)
	require.Equal(t, http.StatusNotFound, rec.Code)
	rec, out := do(t, r, http.MethodPost, "/api/v1/waves/"+w1+"/accept", "", b)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, a.String(), out["connection"].(map[string]any)["user_id"])
	rec, _ = do(t, r, http.MethodPost, "/api/v1/waves/"+w1+"/accept", "", b)
	require.Equal(t, http.StatusConflict, rec.Code)

	rec, _ = do(t, r, http.MethodPost, "/api/v1/waves/"+w2+"/decline", "", b)
	require.Equal(t, http.StatusNoContent, rec.Code)
	rec, out = do(t, r, http.MethodGet, "/api/v1/waves/sent", "", c)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "pending", out["waves"].([]any)[0].(map[string]any)["status"], "decline stays private")

	rec, _ = do(t, r, http.MethodDelete, "/api/v1/waves/"+w2, "", b)
	require.Equal(t, http.StatusNotFound, rec.Code, "only the sender cancels")
	rec, _ = do(t, r, http.MethodDelete, "/api/v1/waves/"+w2, "", c)
	require.Equal(t, http.StatusNoContent, rec.Code)
	rec, _ = do(t, r, http.MethodDelete, "/api/v1/waves/not-a-uuid", "", c)
	require.Equal(t, http.StatusNotFound, rec.Code)
}

func TestHTTPWaveErrors(t *testing.T) {
	f, r := newHTTPFixture(t)
	a, b := f.user(t, "Asha"), f.user(t, "Bela")
	path := "/api/v1/users/" + b.String() + "/waves"

	cases := []struct {
		name, path, body string
		want             int
		field            string
	}{
		{"self", "/api/v1/users/" + a.String() + "/waves", "", http.StatusBadRequest, "user_id"},
		{"unknown user", "/api/v1/users/" + uuid.Must(uuid.NewV7()).String() + "/waves", "", http.StatusNotFound, ""},
		{"bad user id", "/api/v1/users/me/waves", "", http.StatusNotFound, ""},
		{"long note", path, `{"note":"` + strings.Repeat("n", 141) + `"}`, http.StatusBadRequest, "note"},
		{"bad trip", path, `{"trip_id":"nope"}`, http.StatusBadRequest, "trip_id"},
		{"unknown field", path, `{"message":"hi"}`, http.StatusBadRequest, "message"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec, out := do(t, r, http.MethodPost, tc.path, tc.body, a)
			require.Equal(t, tc.want, rec.Code, rec.Body.String())
			if tc.field != "" {
				require.Contains(t, out["error"].(map[string]any)["details"], tc.field)
			}
		})
	}

	rec, _ := do(t, r, http.MethodPost, path, "", uuid.Nil)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
	rec, _ = do(t, r, http.MethodGet, "/api/v1/waves/sent?limit=51", "", a)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	rec, _ = do(t, r, http.MethodGet, "/api/v1/waves/received?cursor=bogus", "", a)
	require.Equal(t, http.StatusBadRequest, rec.Code)
}
