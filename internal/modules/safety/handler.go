package safety

import (
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/adi6859/travel-swipe-backend/internal/modules/users"
	"github.com/adi6859/travel-swipe-backend/internal/platform/httpx"
	"github.com/adi6859/travel-swipe-backend/pkg/ctxutil"
	apperrors "github.com/adi6859/travel-swipe-backend/pkg/errors"
)

type Handler struct {
	svc         *Service
	responder   *httpx.Responder
	requireAuth gin.HandlerFunc
}

// NewHandler takes the auth middleware, which must place the caller's user ID
// in the request context (ctxutil.WithUserID).
func NewHandler(svc *Service, responder *httpx.Responder, requireAuth gin.HandlerFunc) *Handler {
	return &Handler{svc: svc, responder: responder, requireAuth: requireAuth}
}

func (h *Handler) RegisterRoutes(api *gin.RouterGroup) {
	me := api.Group("/users/me", h.requireAuth)
	me.POST("/blocks", h.responder.Handle(h.block))
	me.GET("/blocks", h.responder.Handle(h.listBlocks))
	me.DELETE("/blocks/:user_id", h.responder.Handle(h.unblock))
	api.POST("/reports", h.requireAuth, h.responder.Handle(h.report))
}

func callerID(c *gin.Context) (uuid.UUID, error) {
	id, err := uuid.Parse(ctxutil.UserID(c.Request.Context()))
	if err != nil {
		return uuid.Nil, apperrors.Unauthorized("authentication required")
	}
	return id, nil
}

func parseID(field, raw string) (uuid.UUID, error) {
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, invalidField(field, "must be a UUID")
	}
	return id, nil
}

func limitParam(c *gin.Context) (int, error) {
	raw, ok := c.GetQuery("limit")
	if !ok {
		return 0, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return 0, invalidField("limit", "must be a positive integer")
	}
	return n, nil
}

func nextCursor(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// AvatarResponse decodes a stored avatar reference for public responses.
func AvatarResponse(url *string, meta []byte) *users.Avatar {
	if url == nil {
		return nil
	}
	a := users.Avatar{URL: *url}
	if len(meta) > 0 {
		_ = json.Unmarshal(meta, &a)
	}
	return &a
}

type blockRequest struct {
	UserID string  `json:"user_id"`
	Reason *string `json:"reason"`
}

type miniProfileResponse struct {
	DisplayName string        `json:"display_name"`
	Avatar      *users.Avatar `json:"avatar"`
}

type blockResponse struct {
	UserID    uuid.UUID            `json:"user_id"`
	BlockedAt time.Time            `json:"blocked_at"`
	Reason    *string              `json:"reason"`
	Profile   *miniProfileResponse `json:"profile"`
}

func toBlockResponse(b Block) blockResponse {
	out := blockResponse{UserID: b.UserID, BlockedAt: b.BlockedAt.UTC(), Reason: b.Reason}
	if b.Profile != nil {
		out.Profile = &miniProfileResponse{DisplayName: b.Profile.DisplayName, Avatar: AvatarResponse(b.Profile.AvatarURL, b.Profile.AvatarMeta)}
	}
	return out
}

func (h *Handler) block(c *gin.Context) error {
	caller, err := callerID(c)
	if err != nil {
		return err
	}
	var req blockRequest
	if err := httpx.DecodeStrictJSON(c, &req); err != nil {
		return err
	}
	target, err := parseID("user_id", req.UserID)
	if err != nil {
		return err
	}
	b, created, err := h.svc.Block(c.Request.Context(), caller, target, req.Reason)
	if err != nil {
		return err
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	c.JSON(status, gin.H{"user_id": b.UserID, "blocked_at": b.BlockedAt.UTC(), "reason": b.Reason})
	return nil
}

func (h *Handler) unblock(c *gin.Context) error {
	caller, err := callerID(c)
	if err != nil {
		return err
	}
	if target, err := uuid.Parse(c.Param("user_id")); err == nil {
		if err := h.svc.Unblock(c.Request.Context(), caller, target); err != nil {
			return err
		}
	}
	c.Status(http.StatusNoContent)
	return nil
}

func (h *Handler) listBlocks(c *gin.Context) error {
	caller, err := callerID(c)
	if err != nil {
		return err
	}
	limit, err := limitParam(c)
	if err != nil {
		return err
	}
	page, err := h.svc.Blocks(c.Request.Context(), caller, limit, c.Query("cursor"))
	if err != nil {
		return err
	}
	out := make([]blockResponse, len(page.Items))
	for i, b := range page.Items {
		out[i] = toBlockResponse(b)
	}
	c.JSON(http.StatusOK, gin.H{"blocks": out, "next_cursor": nextCursor(page.NextCursor)})
	return nil
}

type reportRequest struct {
	TargetType string  `json:"target_type"`
	TargetID   string  `json:"target_id"`
	Reason     string  `json:"reason"`
	Details    *string `json:"details"`
}

func (h *Handler) report(c *gin.Context) error {
	caller, err := callerID(c)
	if err != nil {
		return err
	}
	var req reportRequest
	if err := httpx.DecodeStrictJSON(c, &req); err != nil {
		return err
	}
	target, err := parseID("target_id", req.TargetID)
	if err != nil {
		return err
	}
	rep, created, err := h.svc.Report(c.Request.Context(), caller, ReportInput{
		TargetType: req.TargetType, TargetID: target, Reason: req.Reason, Details: req.Details,
	})
	if err != nil {
		return err
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	c.JSON(status, gin.H{"id": rep.ID, "status": rep.Status})
	return nil
}
