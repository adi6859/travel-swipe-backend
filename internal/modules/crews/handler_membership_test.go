package crews

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestHTTPMembershipFlow(t *testing.T) {
	f, r := newHTTPFixture(t)
	owner, asha, friend := f.woman(t, "Owner"), f.woman(t, "Asha"), f.woman(t, "Friend")
	crew := f.create(t, owner, depInput(t, f, "kk-dec12")).Crew.ID
	base := "/api/v1/crews/" + crew.String()

	rec, out := do(t, r, http.MethodPost, base+"/join-requests", `{"message":"  Hi, I trek every winter  "}`, asha)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	require.Equal(t, "pending", out["status"])
	require.Equal(t, "Hi, I trek every winter", out["message"])
	rid := out["id"].(string)
	rec, _ = do(t, r, http.MethodPost, base+"/join-requests", "", asha)
	require.Equal(t, http.StatusOK, rec.Code, "a repeat request returns the pending one")
	rec, _ = do(t, r, http.MethodPost, base+"/join-requests", `{"message":"`+strings.Repeat("a", 281)+`"}`, friend)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	rec, _ = do(t, r, http.MethodPost, base+"/join-requests", `{"note":"hi"}`, friend)
	require.Equal(t, http.StatusBadRequest, rec.Code, "unknown fields are rejected")
	rec, _ = do(t, r, http.MethodPost, "/api/v1/crews/not-a-uuid/join-requests", "", asha)
	require.Equal(t, http.StatusNotFound, rec.Code)
	rec, _ = do(t, r, http.MethodPost, base+"/join-requests", "", uuid.Nil)
	require.Equal(t, http.StatusUnauthorized, rec.Code)

	rec, _ = do(t, r, http.MethodGet, base+"/join-requests", "", asha)
	require.Equal(t, http.StatusForbidden, rec.Code, "applicants cannot review requests")
	rec, out = do(t, r, http.MethodGet, base+"/join-requests", "", owner)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Len(t, out["requests"], 1)
	listed := out["requests"].([]any)[0].(map[string]any)
	require.Equal(t, asha.String(), listed["traveller"].(map[string]any)["id"])
	require.NotContains(t, rec.Body.String(), "date_of_birth")

	rec, _ = do(t, r, http.MethodPost, base+"/join-requests/not-a-uuid/approve", "", owner)
	require.Equal(t, http.StatusNotFound, rec.Code)
	rec, out = do(t, r, http.MethodPost, base+"/join-requests/"+rid+"/approve", "", owner)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.EqualValues(t, 2, out["member_count"])
	require.Len(t, out["members"], 2)
	rec, _ = do(t, r, http.MethodPost, base+"/join-requests/"+rid+"/decline", "", owner)
	require.Equal(t, http.StatusConflict, rec.Code, "a decided request cannot be declined")

	rec, _ = do(t, r, http.MethodPost, base+"/invites", `{"user_id":"`+friend.String()+`"}`, owner)
	require.Equal(t, http.StatusForbidden, rec.Code, "only connections can be invited")
	f.connect(t, owner, friend)
	rec, out = do(t, r, http.MethodPost, base+"/invites", `{"user_id":"x"}`, owner)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Contains(t, errorDetails(out), "user_id")
	rec, out = do(t, r, http.MethodPost, base+"/invites", `{"user_id":"`+friend.String()+`"}`, owner)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	inviteID := out["id"].(string)

	rec, out = do(t, r, http.MethodGet, "/api/v1/users/me/crew-invites", "", friend)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Len(t, out["invites"], 1)
	require.Nil(t, out["next_cursor"])
	inv := out["invites"].([]any)[0].(map[string]any)
	require.Equal(t, "pending", inv["status"])
	require.Equal(t, crew.String(), inv["crew"].(map[string]any)["id"])
	require.Equal(t, owner.String(), inv["inviter"].(map[string]any)["id"])
	rec, _ = do(t, r, http.MethodGet, "/api/v1/users/me/crew-invites?limit=0", "", friend)
	require.Equal(t, http.StatusBadRequest, rec.Code)

	rec, _ = do(t, r, http.MethodPost, "/api/v1/crew-invites/"+inviteID+"/accept", "", asha)
	require.Equal(t, http.StatusNotFound, rec.Code, "someone else's invite is not found")
	rec, out = do(t, r, http.MethodPost, "/api/v1/crew-invites/"+inviteID+"/accept", "", friend)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "member", out["my_role"])

	memberPath := base + "/members/" + asha.String()
	rec, _ = do(t, r, http.MethodPatch, memberPath, `{"role":"owner"}`, owner)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	rec, out = do(t, r, http.MethodPatch, memberPath, `{"role":"admin"}`, owner)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "admin", roleIn(out, asha))
	rec, _ = do(t, r, http.MethodPatch, base+"/members/"+friend.String(), `{"role":"admin"}`, asha)
	require.Equal(t, http.StatusForbidden, rec.Code, "admins cannot change roles")

	rec, _ = do(t, r, http.MethodPost, base+"/transfer", `{"user_id":"`+uuid.Must(uuid.NewV7()).String()+`"}`, owner)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	rec, out = do(t, r, http.MethodPost, base+"/transfer", `{"user_id":"`+asha.String()+`"}`, owner)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "admin", out["my_role"])
	require.Equal(t, asha.String(), out["owner"].(map[string]any)["id"])

	rec, _ = do(t, r, http.MethodDelete, base+"/members/"+friend.String(), "", owner)
	require.Equal(t, http.StatusNoContent, rec.Code, "admins remove plain members")
	rec, _ = do(t, r, http.MethodDelete, base+"/members/"+friend.String(), "", owner)
	require.Equal(t, http.StatusNotFound, rec.Code)
	rec, _ = do(t, r, http.MethodDelete, base+"/members/me", "", owner)
	require.Equal(t, http.StatusNoContent, rec.Code)
	rec, _ = do(t, r, http.MethodDelete, base+"/members/me", "", owner)
	require.Equal(t, http.StatusNotFound, rec.Code, "leaving twice")

	other := f.create(t, owner, monthInput(f, "2027-01")).Crew.ID
	otherBase := "/api/v1/crews/" + other.String()
	rec, _ = do(t, r, http.MethodPost, otherBase+"/join-requests", "", friend)
	require.Equal(t, http.StatusCreated, rec.Code)
	rec, _ = do(t, r, http.MethodDelete, otherBase+"/join-requests/mine", "", friend)
	require.Equal(t, http.StatusNoContent, rec.Code)
	rec, _ = do(t, r, http.MethodDelete, otherBase+"/join-requests/mine", "", friend)
	require.Equal(t, http.StatusNoContent, rec.Code, "cancelling is idempotent")
	rec, out = do(t, r, http.MethodPost, otherBase+"/invites", `{"user_id":"`+friend.String()+`"}`, owner)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	rec, _ = do(t, r, http.MethodPost, "/api/v1/crew-invites/"+out["id"].(string)+"/decline", "", friend)
	require.Equal(t, http.StatusNoContent, rec.Code)
	rec, out = do(t, r, http.MethodGet, "/api/v1/users/me/crew-invites", "", friend)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Empty(t, out["invites"])
}

func roleIn(crew map[string]any, user uuid.UUID) string {
	for _, m := range crew["members"].([]any) {
		m := m.(map[string]any)
		if m["traveller"].(map[string]any)["id"] == user.String() {
			role, _ := m["role"].(string)
			return role
		}
	}
	return ""
}
