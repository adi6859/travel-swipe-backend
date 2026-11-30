package safety

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/adi6859/travel-swipe-backend/internal/platform/httpx"
	apperrors "github.com/adi6859/travel-swipe-backend/pkg/errors"
)

// AdminHandler serves the moderation endpoints. It is mounted behind the
// admin token middleware.
type AdminHandler struct {
	svc       *Service
	responder *httpx.Responder
}

func NewAdminHandler(svc *Service, responder *httpx.Responder) *AdminHandler {
	return &AdminHandler{svc: svc, responder: responder}
}

func (h *AdminHandler) RegisterRoutes(admin *gin.RouterGroup) {
	admin.GET("/reports", h.responder.Handle(h.list))
	admin.POST("/reports/:id/resolve", h.responder.Handle(h.resolve))
	admin.POST("/users/:id/suspend", h.responder.Handle(h.suspend))
	admin.POST("/users/:id/unsuspend", h.responder.Handle(h.unsuspend))
}

type reportResponse struct {
	ID                uuid.UUID  `json:"id"`
	ReporterID        uuid.UUID  `json:"reporter_id"`
	TargetType        string     `json:"target_type"`
	TargetID          uuid.UUID  `json:"target_id"`
	TargetUserID      uuid.UUID  `json:"target_user_id"`
	Reason            string     `json:"reason"`
	Details           *string    `json:"details"`
	Status            string     `json:"status"`
	ResolutionAction  *string    `json:"resolution_action"`
	ResolutionNote    *string    `json:"resolution_note"`
	ResolvedAt        *time.Time `json:"resolved_at"`
	CreatedAt         time.Time  `json:"created_at"`
	TargetOpenReports int        `json:"target_open_reports"`
}

func toReportResponse(r Report) reportResponse {
	out := reportResponse{
		ID: r.ID, ReporterID: r.ReporterID, TargetType: r.TargetType, TargetID: r.TargetID, TargetUserID: r.TargetUserID,
		Reason: r.Reason, Details: r.Details, Status: r.Status, ResolutionAction: r.ResolutionAction,
		ResolutionNote: r.ResolutionNote, CreatedAt: r.CreatedAt.UTC(), TargetOpenReports: r.TargetOpenReports,
	}
	if r.ResolvedAt != nil {
		at := r.ResolvedAt.UTC()
		out.ResolvedAt = &at
	}
	return out
}

func pathID(c *gin.Context, what string) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return uuid.Nil, apperrors.NotFound(what + " not found")
	}
	return id, nil
}

func (h *AdminHandler) list(c *gin.Context) error {
	limit, err := limitParam(c)
	if err != nil {
		return err
	}
	page, err := h.svc.Reports(c.Request.Context(), c.Query("status"), limit, c.Query("cursor"))
	if err != nil {
		return err
	}
	out := make([]reportResponse, len(page.Items))
	for i, r := range page.Items {
		out[i] = toReportResponse(r)
	}
	c.JSON(http.StatusOK, gin.H{"reports": out, "next_cursor": nextCursor(page.NextCursor)})
	return nil
}

type resolveRequest struct {
	Action string  `json:"action"`
	Note   *string `json:"note"`
}

func (h *AdminHandler) resolve(c *gin.Context) error {
	id, err := pathID(c, "report")
	if err != nil {
		return err
	}
	var req resolveRequest
	if err := httpx.DecodeStrictJSON(c, &req); err != nil {
		return err
	}
	rep, err := h.svc.Resolve(c.Request.Context(), id, req.Action, req.Note)
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, toReportResponse(rep))
	return nil
}

type suspendRequest struct {
	Reason string `json:"reason"`
}

func (h *AdminHandler) suspend(c *gin.Context) error {
	id, err := pathID(c, "user")
	if err != nil {
		return err
	}
	var req suspendRequest
	if err := httpx.DecodeStrictJSON(c, &req); err != nil {
		return err
	}
	state, err := h.svc.Suspend(c.Request.Context(), id, req.Reason)
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, state)
	return nil
}

func (h *AdminHandler) unsuspend(c *gin.Context) error {
	id, err := pathID(c, "user")
	if err != nil {
		return err
	}
	state, err := h.svc.Unsuspend(c.Request.Context(), id)
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, state)
	return nil
}
