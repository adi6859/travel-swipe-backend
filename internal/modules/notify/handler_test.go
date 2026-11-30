package notify

import (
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
	NewHandler(NewService(NewRepository(f.db), f.clk), responder, fakeAuth(responder), f.clk).RegisterRoutes(r.Group("/api/v1"))
	return f, r
}

func do(t *testing.T, r http.Handler, method, path, body string, userID uuid.UUID) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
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

func unread(t *testing.T, r http.Handler, user uuid.UUID) int {
	t.Helper()
	rec, out := do(t, r, http.MethodGet, "/api/v1/notifications/unread-count", "", user)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	return int(out["unread"].(float64))
}

func listIDs(t *testing.T, r http.Handler, user uuid.UUID, query string) ([]string, string) {
	t.Helper()
	rec, out := do(t, r, http.MethodGet, "/api/v1/notifications"+query, "", user)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var ids []string
	for _, n := range out["notifications"].([]any) {
		ids = append(ids, n.(map[string]any)["id"].(string))
	}
	next, _ := out["next_cursor"].(string)
	return ids, next
}

func TestInboxListPaginatesNewestFirst(t *testing.T) {
	f, r := newHTTPFixture(t)
	a, b := f.user(t, "Asha"), f.user(t, "Bela")
	for range 30 {
		f.append(t, f.wave(a, b))
		f.clk.Advance(time.Minute)
	}
	f.process(t)

	first, next := listIDs(t, r, b, "")
	require.Len(t, first, 20)
	require.NotEmpty(t, next)
	second, next := listIDs(t, r, b, "?limit=20&cursor="+next)
	require.Len(t, second, 10)
	require.Empty(t, next)
	seen := map[string]bool{}
	for _, id := range append(first, second...) {
		require.False(t, seen[id], "no duplicates across pages")
		seen[id] = true
	}

	rec, out := do(t, r, http.MethodGet, "/api/v1/notifications?limit=1", "", b)
	require.Equal(t, http.StatusOK, rec.Code)
	n := out["notifications"].([]any)[0].(map[string]any)
	require.Equal(t, TypeWaveReceived, n["type"])
	require.Equal(t, "Asha", n["actor"].(map[string]any)["display_name"])
	require.Equal(t, SubjectWave, n["subject"].(map[string]any)["type"])
	require.Equal(t, map[string]any{}, n["data"])
	require.Nil(t, n["read_at"])
	at, err := time.Parse(time.RFC3339Nano, n["created_at"].(string))
	require.NoError(t, err)
	require.True(t, at.Equal(tripfixture.Now.Add(29*time.Minute)), "newest first")

	_, cursor := listIDs(t, r, b, "?limit=5")
	rec, _ = do(t, r, http.MethodGet, "/api/v1/notifications?cursor="+cursor, "", a)
	require.Equal(t, http.StatusBadRequest, rec.Code, "cursors are bound to the caller")
	for _, q := range []string{"?limit=0", "?limit=51", "?limit=x", "?cursor=junk"} {
		rec, _ = do(t, r, http.MethodGet, "/api/v1/notifications"+q, "", b)
		require.Equal(t, http.StatusBadRequest, rec.Code, q)
	}
	rec, _ = do(t, r, http.MethodGet, "/api/v1/notifications", "", uuid.Nil)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
}

func TestInboxMarkRead(t *testing.T) {
	f, r := newHTTPFixture(t)
	a, b, c := f.user(t, "Asha"), f.user(t, "Bela"), f.user(t, "Chitra")
	for range 3 {
		f.append(t, f.wave(a, b, c))
		f.clk.Advance(time.Minute)
	}
	f.process(t)
	require.Equal(t, 3, unread(t, r, b))

	mine, _ := listIDs(t, r, b, "")
	theirs, _ := listIDs(t, r, c, "")
	body := `{"ids":["` + mine[0] + `","` + theirs[1] + `"]}`
	rec, _ := do(t, r, http.MethodPost, "/api/v1/notifications/read", body, b)
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
	require.Equal(t, 2, unread(t, r, b))
	require.Equal(t, 3, unread(t, r, c), "other users' IDs are ignored")

	for _, bad := range []string{`{}`, `{"ids":[]}`, `{"ids":["` + mine[1] + `"],"all":true}`, `{"ids":["nope"]}`, `{"all":false}`, `{"extra":1}`} {
		rec, _ = do(t, r, http.MethodPost, "/api/v1/notifications/read", bad, b)
		require.Equal(t, http.StatusBadRequest, rec.Code, bad)
	}
	many := make([]string, maxReadIDs+1)
	for i := range many {
		many[i] = `"` + uuid.Must(uuid.NewV7()).String() + `"`
	}
	rec, _ = do(t, r, http.MethodPost, "/api/v1/notifications/read", `{"ids":[`+strings.Join(many, ",")+`]}`, b)
	require.Equal(t, http.StatusBadRequest, rec.Code)

	rec, _ = do(t, r, http.MethodPost, "/api/v1/notifications/read", `{"all":true}`, b)
	require.Equal(t, http.StatusNoContent, rec.Code)
	require.Zero(t, unread(t, r, b))
	require.Equal(t, 3, unread(t, r, c))
}

func TestInboxHidesBlockedAndSuspendedActors(t *testing.T) {
	f, r := newHTTPFixture(t)
	a, b, c, d := f.user(t, "Asha"), f.user(t, "Bela"), f.user(t, "Chitra"), f.user(t, "Diya")
	f.append(t, f.wave(a, b))
	f.append(t, f.wave(c, b))
	f.append(t, f.wave(d, b))
	f.process(t)
	require.Equal(t, 3, unread(t, r, b))

	_, err := f.db.Exec(`INSERT INTO user_blocks (blocker_id, blocked_id, created_at) VALUES ($1, $2, $3)`, b, a, f.clk.Now())
	require.NoError(t, err)
	_, err = f.db.Exec(`UPDATE users SET status = 'suspended' WHERE id = $1`, c)
	require.NoError(t, err)
	require.Equal(t, 1, unread(t, r, b))
	ids, _ := listIDs(t, r, b, "")
	require.Len(t, ids, 1)

	_, err = f.db.Exec(`UPDATE users SET status = 'active' WHERE id = $1`, c)
	require.NoError(t, err)
	require.Equal(t, 2, unread(t, r, b), "the notification returns when the actor is reinstated")
}
