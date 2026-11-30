package nearby

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/adi6859/travel-swipe-backend/internal/platform/httpx"
	"github.com/adi6859/travel-swipe-backend/internal/platform/ratelimit"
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

func newHTTPFixture(t *testing.T, limits Limiters) (*fixture, *gin.Engine, *bytes.Buffer) {
	t.Helper()
	f := newFixture(t)
	logs := &bytes.Buffer{}
	responder := httpx.NewResponder(slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	r := gin.New()
	NewHandler(f.svc, responder, fakeAuth(responder), limits, f.clk).RegisterRoutes(r.Group("/api/v1"))
	return f, r, logs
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
	e, _ := out["error"].(map[string]any)
	d, _ := e["details"].(map[string]any)
	return d
}

func TestHTTPLocation(t *testing.T) {
	f, r, logs := newHTTPFixture(t, Limiters{})
	u := f.user(t, "Asha")
	const path = "/api/v1/users/me/location"

	rec, _ := do(t, r, http.MethodPut, path, `{"latitude":31.076123,"longitude":78.184789}`, u)
	require.Equal(t, http.StatusNoContent, rec.Code)
	require.Zero(t, rec.Body.Len())
	require.NotNil(t, f.location(t, u))

	rec, out := do(t, r, http.MethodPut, path, `{"latitude":91.654321,"longitude":78.184789}`, u)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, errorDetails(out), "latitude")

	rec, out = do(t, r, http.MethodPut, path, `{"latitude":"31.1","longitude":78.1}`, u)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, errorDetails(out), "latitude")

	rec, out = do(t, r, http.MethodPut, path, `{"latitude":31.1,"longitude":78.1,"accuracy":5}`, u)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, errorDetails(out), "accuracy")

	rec, _ = do(t, r, http.MethodPut, path, `{"latitude":31.1,"longitude":78.1}`, uuid.Nil)
	require.Equal(t, http.StatusUnauthorized, rec.Code)

	for _, secret := range []string{"31.076123", "78.184789", "91.654321"} {
		require.NotContains(t, logs.String(), secret, "coordinates never reach the logs")
	}

	rec, _ = do(t, r, http.MethodDelete, path, "", u)
	require.Equal(t, http.StatusNoContent, rec.Code)
	require.Nil(t, f.location(t, u))
	rec, _ = do(t, r, http.MethodDelete, path, "", u)
	require.Equal(t, http.StatusNoContent, rec.Code, "clearing twice is 204")
}

func TestHTTPLocationRateLimit(t *testing.T) {
	f, r, _ := newHTTPFixture(t, Limiters{Location: ratelimit.New(1, time.Minute)})
	u, other := f.user(t, "Asha"), f.user(t, "Bela")
	const path = "/api/v1/users/me/location"
	body := `{"latitude":31.0761,"longitude":78.1847}`

	rec, _ := do(t, r, http.MethodPut, path, `{"latitude":`, u)
	require.Equal(t, http.StatusBadRequest, rec.Code, "malformed bodies do not use the quota")
	rec, _ = do(t, r, http.MethodPut, path, body, u)
	require.Equal(t, http.StatusNoContent, rec.Code)
	rec, out := do(t, r, http.MethodPut, path, body, u)
	require.Equal(t, http.StatusTooManyRequests, rec.Code)
	require.Equal(t, "too_many_requests", out["error"].(map[string]any)["code"])
	require.NotEmpty(t, rec.Header().Get("Retry-After"))

	rec, _ = do(t, r, http.MethodPut, path, body, other)
	require.Equal(t, http.StatusNoContent, rec.Code, "limits are per user")
}

func TestHTTPNearbySettings(t *testing.T) {
	f, r, _ := newHTTPFixture(t, Limiters{})
	u, incomplete := f.user(t, "Asha"), f.user(t, "")
	const path = "/api/v1/users/me/nearby-settings"

	rec, out := do(t, r, http.MethodGet, path, "", u)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, map[string]any{
		"discoverable": false, "distance_visibility": "nearby_only", "show_interests": true, "show_common_trips": true,
	}, out)

	rec, out = do(t, r, http.MethodPatch, path, `{"discoverable":true,"distance_visibility":"within_5km"}`, u)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, true, out["discoverable"])
	require.Equal(t, "within_5km", out["distance_visibility"])
	require.Equal(t, true, out["show_interests"])

	rec, out = do(t, r, http.MethodPatch, path, `{"show_common_trips":false}`, u)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, false, out["show_common_trips"])
	require.Equal(t, "within_5km", out["distance_visibility"], "absent fields are unchanged")

	for body, field := range map[string]string{
		`{"radius":5}`:                  "radius",
		`{"distance_visibility":"far"}`: "distance_visibility",
		`{"discoverable":"yes"}`:        "discoverable",
		`{"show_interests":null}`:       "show_interests",
	} {
		rec, out = do(t, r, http.MethodPatch, path, body, u)
		require.Equal(t, http.StatusBadRequest, rec.Code, body)
		require.Contains(t, errorDetails(out), field, body)
	}

	rec, out = do(t, r, http.MethodPatch, path, `{"discoverable":true}`, incomplete)
	require.Equal(t, http.StatusConflict, rec.Code)
	require.Equal(t, "profile_incomplete", errorDetails(out)["reason"])
	_, out = do(t, r, http.MethodGet, path, "", incomplete)
	require.Equal(t, false, out["discoverable"])

	rec, _ = do(t, r, http.MethodGet, path, "", uuid.Nil)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
}
