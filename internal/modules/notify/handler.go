package notify

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/adi6859/travel-swipe-backend/internal/modules/matching"
	"github.com/adi6859/travel-swipe-backend/internal/platform/httpx"
	"github.com/adi6859/travel-swipe-backend/pkg/clock"
	"github.com/adi6859/travel-swipe-backend/pkg/ctxutil"
	apperrors "github.com/adi6859/travel-swipe-backend/pkg/errors"
)

type Handler struct {
	svc         *Service
	responder   *httpx.Responder
	requireAuth gin.HandlerFunc
	clock       clock.Clock
}

// NewHandler takes the auth middleware, which must place the caller's user
// and session IDs in the request context.
func NewHandler(svc *Service, responder *httpx.Responder, requireAuth gin.HandlerFunc, clk clock.Clock) *Handler {
	return &Handler{svc: svc, responder: responder, requireAuth: requireAuth, clock: clk}
}

func (h *Handler) RegisterRoutes(api *gin.RouterGroup) {
	authed := api.Group("", h.requireAuth)
	authed.GET("/notifications", h.responder.Handle(h.list))
	authed.GET("/notifications/unread-count", h.responder.Handle(h.unread))
	authed.POST("/notifications/read", h.responder.Handle(h.markRead))
}

func callerID(c *gin.Context) (uuid.UUID, error) {
	id, err := uuid.Parse(ctxutil.UserID(c.Request.Context()))
	if err != nil {
		return uuid.Nil, apperrors.Unauthorized("authentication required")
	}
	return id, nil
}

type notificationResponse struct {
	ID        uuid.UUID              `json:"id"`
	Type      string                 `json:"type"`
	Actor     *matching.CardResponse `json:"actor"`
	Subject   Subject                `json:"subject"`
	Data      json.RawMessage        `json:"data"`
	CreatedAt time.Time              `json:"created_at"`
	ReadAt    *time.Time             `json:"read_at"`
}

func (h *Handler) list(c *gin.Context) error {
	caller, err := callerID(c)
	if err != nil {
		return err
	}
	limit := 0
	if raw, ok := c.GetQuery("limit"); ok {
		if limit, err = strconv.Atoi(raw); err != nil || limit == 0 {
			return invalidField("limit", "must be between 1 and "+strconv.Itoa(maxListLimit))
		}
	}
	page, err := h.svc.List(c.Request.Context(), caller, limit, c.Query("cursor"))
	if err != nil {
		return err
	}
	now := h.clock.Now()
	out := make([]notificationResponse, len(page.Items))
	for i, it := range page.Items {
		out[i] = notificationResponse{
			ID: it.ID, Type: it.Type, Subject: Subject{Type: it.SubjectType, ID: it.SubjectID},
			Data: it.Data, CreatedAt: it.CreatedAt, ReadAt: it.ReadAt,
		}
		if it.Actor != nil {
			card := matching.Card(*it.Actor, now)
			out[i].Actor = &card
		}
	}
	var next *string
	if page.NextCursor != "" {
		next = &page.NextCursor
	}
	c.JSON(http.StatusOK, gin.H{"notifications": out, "next_cursor": next})
	return nil
}

func (h *Handler) unread(c *gin.Context) error {
	caller, err := callerID(c)
	if err != nil {
		return err
	}
	n, err := h.svc.Unread(c.Request.Context(), caller)
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, gin.H{"unread": n})
	return nil
}

type markReadRequest struct {
	IDs []string `json:"ids"`
	All bool     `json:"all"`
}

func (h *Handler) markRead(c *gin.Context) error {
	caller, err := callerID(c)
	if err != nil {
		return err
	}
	var req markReadRequest
	if err := httpx.DecodeStrictJSON(c, &req); err != nil {
		return err
	}
	ids := make([]uuid.UUID, 0, len(req.IDs))
	for _, raw := range req.IDs {
		id, err := uuid.Parse(raw)
		if err != nil {
			return invalidField("ids", "must be notification IDs")
		}
		ids = append(ids, id)
	}
	if err := h.svc.MarkRead(c.Request.Context(), caller, ids, req.All); err != nil {
		return err
	}
	c.Status(http.StatusNoContent)
	return nil
}
