package crews

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/adi6859/travel-swipe-backend/internal/modules/matching"
	"github.com/adi6859/travel-swipe-backend/internal/platform/httpx"
	apperrors "github.com/adi6859/travel-swipe-backend/pkg/errors"
)

func (h *Handler) registerMembershipRoutes(authed *gin.RouterGroup) {
	authed.POST("/crews/:id/join-requests", h.responder.Handle(h.requestJoin))
	authed.GET("/crews/:id/join-requests", h.responder.Handle(h.listRequests))
	authed.POST("/crews/:id/join-requests/:rid/approve", h.responder.Handle(h.approve))
	authed.POST("/crews/:id/join-requests/:rid/decline", h.responder.Handle(h.decline))
	authed.DELETE("/crews/:id/join-requests/mine", h.responder.Handle(h.cancelRequest))
	authed.POST("/crews/:id/invites", h.responder.Handle(h.invite))
	authed.GET("/users/me/crew-invites", h.responder.Handle(h.listInvites))
	authed.POST("/crew-invites/:id/accept", h.responder.Handle(h.acceptInvite))
	authed.POST("/crew-invites/:id/decline", h.responder.Handle(h.declineInvite))
	authed.PATCH("/crews/:id/members/:user_id", h.responder.Handle(h.setRole))
	authed.DELETE("/crews/:id/members/:user_id", h.responder.Handle(h.removeMember))
	authed.POST("/crews/:id/transfer", h.responder.Handle(h.transfer))
}

type requestResponse struct {
	ID        uuid.UUID `json:"id"`
	CrewID    uuid.UUID `json:"crew_id"`
	Status    string    `json:"status"`
	Message   *string   `json:"message"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

func (h *Handler) toRequest(r Request) requestResponse {
	return requestResponse{
		ID: r.ID, CrewID: r.CrewID, Status: shownStatus(r.Status, r.ExpiresAt, h.clock.Now()),
		Message: r.Message, CreatedAt: r.CreatedAt, ExpiresAt: r.ExpiresAt,
	}
}

type inviteResponse struct {
	ID        uuid.UUID `json:"id"`
	CrewID    uuid.UUID `json:"crew_id"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

func (h *Handler) toInvite(i Invite) inviteResponse {
	return inviteResponse{
		ID: i.ID, CrewID: i.CrewID, Status: shownStatus(i.Status, i.ExpiresAt, h.clock.Now()),
		CreatedAt: i.CreatedAt, ExpiresAt: i.ExpiresAt,
	}
}

// pathID parses a path parameter, treating malformed IDs as missing.
func pathID(c *gin.Context, name string, missing error) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Param(name))
	if err != nil {
		return uuid.Nil, missing
	}
	return id, nil
}

type requestJoinRequest struct {
	Message *string `json:"message"`
}

func (h *Handler) requestJoin(c *gin.Context) error {
	caller, err := callerID(c)
	if err != nil {
		return err
	}
	id, err := crewID(c)
	if err != nil {
		return err
	}
	var req requestJoinRequest
	if c.Request.ContentLength != 0 {
		if err := httpx.DecodeStrictJSON(c, &req); err != nil {
			return err
		}
	}
	r, created, err := h.svc.RequestJoin(c.Request.Context(), caller, id, req.Message)
	if err != nil {
		return err
	}
	code := http.StatusOK
	if created {
		code = http.StatusCreated
	}
	c.JSON(code, h.toRequest(r))
	return nil
}

type listedRequestResponse struct {
	requestResponse
	Traveller matching.CardResponse `json:"traveller"`
}

func (h *Handler) listRequests(c *gin.Context) error {
	caller, err := callerID(c)
	if err != nil {
		return err
	}
	id, err := crewID(c)
	if err != nil {
		return err
	}
	items, err := h.svc.Requests(c.Request.Context(), caller, id)
	if err != nil {
		return err
	}
	now := h.clock.Now()
	out := make([]listedRequestResponse, len(items))
	for i, it := range items {
		out[i] = listedRequestResponse{requestResponse: h.toRequest(it.Request), Traveller: matching.Card(it.Requester, now)}
	}
	c.JSON(http.StatusOK, gin.H{"requests": out})
	return nil
}

func (h *Handler) requestIDs(c *gin.Context) (uuid.UUID, uuid.UUID, uuid.UUID, error) {
	caller, err := callerID(c)
	if err != nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, err
	}
	crew, err := crewID(c)
	if err != nil {
		return uuid.Nil, uuid.Nil, uuid.Nil, err
	}
	rid, err := pathID(c, "rid", apperrors.NotFound("join request not found"))
	return caller, crew, rid, err
}

func (h *Handler) approve(c *gin.Context) error {
	caller, crew, rid, err := h.requestIDs(c)
	if err != nil {
		return err
	}
	v, err := h.svc.Approve(c.Request.Context(), caller, crew, rid)
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, h.toCrew(v))
	return nil
}

func (h *Handler) decline(c *gin.Context) error {
	caller, crew, rid, err := h.requestIDs(c)
	if err != nil {
		return err
	}
	if err := h.svc.Decline(c.Request.Context(), caller, crew, rid); err != nil {
		return err
	}
	c.Status(http.StatusNoContent)
	return nil
}

func (h *Handler) cancelRequest(c *gin.Context) error {
	caller, err := callerID(c)
	if err != nil {
		return err
	}
	if id, err := uuid.Parse(c.Param("id")); err == nil {
		if err := h.svc.CancelRequest(c.Request.Context(), caller, id); err != nil {
			return err
		}
	}
	c.Status(http.StatusNoContent)
	return nil
}

type userIDRequest struct {
	UserID string `json:"user_id"`
}

// bodyUserID decodes {user_id}; a malformed ID is reported as invalid.
func bodyUserID(c *gin.Context) (uuid.UUID, error) {
	var req userIDRequest
	if err := httpx.DecodeStrictJSON(c, &req); err != nil {
		return uuid.Nil, err
	}
	id, err := uuid.Parse(req.UserID)
	if err != nil {
		return uuid.Nil, invalidField("user_id", "must be a user ID")
	}
	return id, nil
}

func (h *Handler) invite(c *gin.Context) error {
	caller, err := callerID(c)
	if err != nil {
		return err
	}
	id, err := crewID(c)
	if err != nil {
		return err
	}
	invitee, err := bodyUserID(c)
	if err != nil {
		return err
	}
	inv, created, err := h.svc.Invite(c.Request.Context(), caller, id, invitee)
	if err != nil {
		return err
	}
	code := http.StatusOK
	if created {
		code = http.StatusCreated
	}
	c.JSON(code, h.toInvite(inv))
	return nil
}

type listedInviteResponse struct {
	inviteResponse
	Crew    crewResponse           `json:"crew"`
	Inviter *matching.CardResponse `json:"inviter"`
}

func (h *Handler) listInvites(c *gin.Context) error {
	caller, err := callerID(c)
	if err != nil {
		return err
	}
	limit, err := queryLimit(c)
	if err != nil {
		return err
	}
	page, err := h.svc.Invites(c.Request.Context(), caller, limit, c.Query("cursor"))
	if err != nil {
		return err
	}
	now := h.clock.Now()
	out := make([]listedInviteResponse, len(page.Items))
	for i, it := range page.Items {
		out[i] = listedInviteResponse{inviteResponse: h.toInvite(it.Invite), Crew: h.toCrew(it.Crew)}
		if it.Inviter != nil {
			card := matching.Card(*it.Inviter, now)
			out[i].Inviter = &card
		}
	}
	c.JSON(http.StatusOK, gin.H{"invites": out, "next_cursor": nextCursor(page.NextCursor)})
	return nil
}

func (h *Handler) inviteIDs(c *gin.Context) (uuid.UUID, uuid.UUID, error) {
	caller, err := callerID(c)
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}
	id, err := pathID(c, "id", apperrors.NotFound("invite not found"))
	return caller, id, err
}

func (h *Handler) acceptInvite(c *gin.Context) error {
	caller, id, err := h.inviteIDs(c)
	if err != nil {
		return err
	}
	v, err := h.svc.AcceptInvite(c.Request.Context(), caller, id)
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, h.toCrew(v))
	return nil
}

func (h *Handler) declineInvite(c *gin.Context) error {
	caller, id, err := h.inviteIDs(c)
	if err != nil {
		return err
	}
	if err := h.svc.DeclineInvite(c.Request.Context(), caller, id); err != nil {
		return err
	}
	c.Status(http.StatusNoContent)
	return nil
}

type roleRequest struct {
	Role string `json:"role"`
}

func (h *Handler) setRole(c *gin.Context) error {
	caller, err := callerID(c)
	if err != nil {
		return err
	}
	crew, err := crewID(c)
	if err != nil {
		return err
	}
	target, err := pathID(c, "user_id", errMemberMissing)
	if err != nil {
		return err
	}
	var req roleRequest
	if err := httpx.DecodeStrictJSON(c, &req); err != nil {
		return err
	}
	v, err := h.svc.SetRole(c.Request.Context(), caller, crew, target, req.Role)
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, h.toCrew(v))
	return nil
}

// removeMember leaves the crew for members/me and removes someone otherwise.
func (h *Handler) removeMember(c *gin.Context) error {
	caller, err := callerID(c)
	if err != nil {
		return err
	}
	crew, err := crewID(c)
	if err != nil {
		return err
	}
	if c.Param("user_id") == "me" {
		err = h.svc.Leave(c.Request.Context(), caller, crew)
	} else {
		var target uuid.UUID
		if target, err = pathID(c, "user_id", errMemberMissing); err == nil {
			err = h.svc.Remove(c.Request.Context(), caller, crew, target)
		}
	}
	if err != nil {
		return err
	}
	c.Status(http.StatusNoContent)
	return nil
}

func (h *Handler) transfer(c *gin.Context) error {
	caller, err := callerID(c)
	if err != nil {
		return err
	}
	crew, err := crewID(c)
	if err != nil {
		return err
	}
	target, err := bodyUserID(c)
	if err != nil {
		return err
	}
	v, err := h.svc.Transfer(c.Request.Context(), caller, crew, target)
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, h.toCrew(v))
	return nil
}
