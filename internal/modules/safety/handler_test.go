package safety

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
	NewHandler(f.svc, responder, fakeAuth(responder)).RegisterRoutes(r.Group("/api/v1"))
	NewAdminHandler(f.svc, responder).RegisterRoutes(r.Group("/admin/v1"))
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

func TestHTTPBlocks(t *testing.T) {
	f, r := newHTTPFixture(t)
	me, other := f.user(t, "Me"), f.user(t, "Other")
	body := `{"user_id":"` + other.String() + `","reason":"spam"}`

	rec, out := call(t, r, http.MethodPost, "/api/v1/users/me/blocks", body, me)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	require.Equal(t, other.String(), out["user_id"])
	require.Equal(t, "spam", out["reason"])
	rec, _ = call(t, r, http.MethodPost, "/api/v1/users/me/blocks", body, me)
	require.Equal(t, http.StatusOK, rec.Code)

	rec, out = call(t, r, http.MethodPost, "/api/v1/users/me/blocks", `{"user_id":"`+me.String()+`"}`, me)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, errorDetails(out), "user_id")
	rec, out = call(t, r, http.MethodPost, "/api/v1/users/me/blocks", `{"user_id":"nope"}`, me)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, errorDetails(out), "user_id")
	rec, _ = call(t, r, http.MethodPost, "/api/v1/users/me/blocks", `{"user_id":"`+uuid.NewString()+`"}`, me)
	require.Equal(t, http.StatusNotFound, rec.Code)
	rec, _ = call(t, r, http.MethodPost, "/api/v1/users/me/blocks", `{"user_id":"`+other.String()+`","silent":true}`, me)
	require.Equal(t, http.StatusBadRequest, rec.Code, "unknown keys are rejected")

	rec, out = call(t, r, http.MethodGet, "/api/v1/users/me/blocks", "", me)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Len(t, out["blocks"], 1)
	require.Equal(t, "Other", out["blocks"].([]any)[0].(map[string]any)["profile"].(map[string]any)["display_name"])
	require.Nil(t, out["next_cursor"])
	rec, _ = call(t, r, http.MethodGet, "/api/v1/users/me/blocks?limit=0", "", me)
	require.Equal(t, http.StatusBadRequest, rec.Code)

	for range 2 {
		rec, _ = call(t, r, http.MethodDelete, "/api/v1/users/me/blocks/"+other.String(), "", me)
		require.Equal(t, http.StatusNoContent, rec.Code)
	}
	rec, _ = call(t, r, http.MethodGet, "/api/v1/users/me/blocks", "", uuid.Nil)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestHTTPReports(t *testing.T) {
	f, r := newHTTPFixture(t)
	me, other := f.user(t, "Me"), f.user(t, "Other")
	body := `{"target_type":"user","target_id":"` + other.String() + `","reason":"harassment","details":"rude messages"}`

	rec, out := call(t, r, http.MethodPost, "/api/v1/reports", body, me)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	require.Equal(t, "open", out["status"])
	id := out["id"]
	rec, out = call(t, r, http.MethodPost, "/api/v1/reports", body, me)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, id, out["id"])

	rec, out = call(t, r, http.MethodPost, "/api/v1/reports", `{"target_type":"user","target_id":"`+me.String()+`","reason":"spam"}`, me)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, errorDetails(out), "target_id")
	rec, _ = call(t, r, http.MethodPost, "/api/v1/reports", `{"target_type":"user","target_id":"`+uuid.NewString()+`","reason":"spam"}`, me)
	require.Equal(t, http.StatusNotFound, rec.Code)
}

func TestHTTPAdminModeration(t *testing.T) {
	f, r := newHTTPFixture(t)
	reporter, target := f.user(t, "R"), f.user(t, "T")
	_, out := call(t, r, http.MethodPost, "/api/v1/reports", `{"target_type":"user","target_id":"`+target.String()+`","reason":"scam"}`, reporter)
	reportID := out["id"].(string)

	rec, out := call(t, r, http.MethodGet, "/admin/v1/reports", "", uuid.Nil)
	require.Equal(t, http.StatusOK, rec.Code)
	first := out["reports"].([]any)[0].(map[string]any)
	require.Equal(t, reportID, first["id"])
	require.Equal(t, reporter.String(), first["reporter_id"])
	require.Equal(t, float64(1), first["target_open_reports"])
	rec, _ = call(t, r, http.MethodGet, "/admin/v1/reports?limit=201", "", uuid.Nil)
	require.Equal(t, http.StatusBadRequest, rec.Code)

	rec, out = call(t, r, http.MethodPost, "/admin/v1/reports/"+reportID+"/resolve", `{"action":"dismiss","note":"ok"}`, uuid.Nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "dismissed", out["status"])
	rec, _ = call(t, r, http.MethodPost, "/admin/v1/reports/"+reportID+"/resolve", `{"action":"dismiss"}`, uuid.Nil)
	require.Equal(t, http.StatusConflict, rec.Code)
	rec, _ = call(t, r, http.MethodPost, "/admin/v1/reports/nope/resolve", `{"action":"dismiss"}`, uuid.Nil)
	require.Equal(t, http.StatusNotFound, rec.Code)

	rec, out = call(t, r, http.MethodPost, "/admin/v1/users/"+target.String()+"/suspend", `{"reason":"fake"}`, uuid.Nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, map[string]any{"id": target.String(), "status": "suspended"}, out)
	rec, out = call(t, r, http.MethodPost, "/admin/v1/users/"+target.String()+"/unsuspend", "", uuid.Nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "active", out["status"])
	rec, _ = call(t, r, http.MethodPost, "/admin/v1/users/"+uuid.NewString()+"/suspend", `{"reason":"x"}`, uuid.Nil)
	require.Equal(t, http.StatusNotFound, rec.Code)
}
