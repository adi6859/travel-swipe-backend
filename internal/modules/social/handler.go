package social

import (
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/adi6859/travel-swipe-backend/internal/modules/catalog"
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

// NewHandler takes the auth middleware, which must place the caller's user ID
// in the request context (ctxutil.WithUserID).
func NewHandler(svc *Service, responder *httpx.Responder, requireAuth gin.HandlerFunc, clk clock.Clock) *Handler {
	return &Handler{svc: svc, responder: responder, requireAuth: requireAuth, clock: clk}
}

func (h *Handler) RegisterRoutes(api *gin.RouterGroup) {
	api.POST("/users/:id/waves", h.requireAuth, h.responder.Handle(h.send))
	api.POST("/waves/:id/accept", h.requireAuth, h.responder.Handle(h.accept))
	api.POST("/waves/:id/decline", h.requireAuth, h.responder.Handle(h.decline))
	api.DELETE("/waves/:id", h.requireAuth, h.responder.Handle(h.cancel))
	api.GET("/waves/received", h.requireAuth, h.responder.Handle(h.list(ListReceived)))
	api.GET("/waves/sent", h.requireAuth, h.responder.Handle(h.list(ListSent)))
	api.GET("/users/me/connections", h.requireAuth, h.responder.Handle(h.connections))
	api.DELETE("/users/me/connections/:user_id", h.requireAuth, h.responder.Handle(h.removeConnection))
}

func callerID(c *gin.Context) (uuid.UUID, error) {
	id, err := uuid.Parse(ctxutil.UserID(c.Request.Context()))
	if err != nil {
		return uuid.Nil, apperrors.Unauthorized("authentication required")
	}
	return id, nil
}

func queryLimit(c *gin.Context) (int, error) {
	raw, ok := c.GetQuery("limit")
	if !ok {
		return 0, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n == 0 {
		return 0, invalidField("limit", "must be between 1 and "+strconv.Itoa(maxListLimit))
	}
	return n, nil
}

func nextCursor(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

type waveResponse struct {
	ID        uuid.UUID  `json:"id"`
	Status    string     `json:"status"`
	TripID    *uuid.UUID `json:"trip_id"`
	Note      *string    `json:"note"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt time.Time  `json:"expires_at"`
}

func toWave(w Wave, status string) waveResponse {
	return waveResponse{ID: w.ID, Status: status, TripID: w.TripID, Note: w.Note, CreatedAt: w.CreatedAt, ExpiresAt: w.ExpiresAt}
}

type connectionResponse struct {
	UserID      uuid.UUID  `json:"user_id"`
	TripID      *uuid.UUID `json:"trip_id"`
	ConnectedAt time.Time  `json:"connected_at"`
}

func toConnection(c Connection) connectionResponse {
	return connectionResponse{UserID: c.UserID, TripID: c.TripID, ConnectedAt: c.ConnectedAt}
}

type sendRequest struct {
	TripID *string `json:"trip_id"`
	Note   *string `json:"note"`
}

type sendResponse struct {
	Status        string                   `json:"status"`
	Wave          waveResponse             `json:"wave"`
	Connection    *connectionResponse      `json:"connection"`
	Compatibility *matching.CompatResponse `json:"compatibility"`
}

func (h *Handler) send(c *gin.Context) error {
	caller, err := callerID(c)
	if err != nil {
		return err
	}
	target, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return apperrors.NotFound("user not found")
	}
	var req sendRequest
	if c.Request.ContentLength != 0 {
		if err := httpx.DecodeStrictJSON(c, &req); err != nil {
			return err
		}
	}
	var tripID *uuid.UUID
	if req.TripID != nil {
		id, err := uuid.Parse(*req.TripID)
		if err != nil {
			return invalidField("trip_id", "is not a published trip")
		}
		tripID = &id
	}
	res, err := h.svc.Send(c.Request.Context(), caller, target, tripID, req.Note)
	if err != nil {
		return err
	}
	out := sendResponse{Status: res.Status, Wave: toWave(res.Wave, res.Status)}
	if res.Connection != nil {
		conn := toConnection(*res.Connection)
		out.Connection = &conn
	}
	if res.Compatibility != nil {
		cr := matching.ToCompat(*res.Compatibility)
		out.Compatibility = &cr
	}
	code := http.StatusOK
	if res.Created {
		code = http.StatusCreated
	}
	c.JSON(code, out)
	return nil
}

func waveID(c *gin.Context) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return uuid.Nil, apperrors.NotFound("wave not found")
	}
	return id, nil
}

func (h *Handler) accept(c *gin.Context) error {
	caller, err := callerID(c)
	if err != nil {
		return err
	}
	id, err := waveID(c)
	if err != nil {
		return err
	}
	conn, err := h.svc.Accept(c.Request.Context(), caller, id)
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, gin.H{"connection": toConnection(conn)})
	return nil
}

func (h *Handler) decline(c *gin.Context) error {
	caller, err := callerID(c)
	if err != nil {
		return err
	}
	id, err := waveID(c)
	if err != nil {
		return err
	}
	if err := h.svc.Decline(c.Request.Context(), caller, id); err != nil {
		return err
	}
	c.Status(http.StatusNoContent)
	return nil
}

func (h *Handler) cancel(c *gin.Context) error {
	caller, err := callerID(c)
	if err != nil {
		return err
	}
	id, err := waveID(c)
	if err != nil {
		return err
	}
	if err := h.svc.Cancel(c.Request.Context(), caller, id); err != nil {
		return err
	}
	c.Status(http.StatusNoContent)
	return nil
}

type listedWaveResponse struct {
	waveResponse
	Trip      *catalog.CardResponse `json:"trip"`
	Traveller matching.CardResponse `json:"traveller"`
}

func (h *Handler) list(kind string) func(c *gin.Context) error {
	return func(c *gin.Context) error {
		caller, err := callerID(c)
		if err != nil {
			return err
		}
		limit, err := queryLimit(c)
		if err != nil {
			return err
		}
		page, err := h.svc.Waves(c.Request.Context(), caller, kind, limit, c.Query("cursor"))
		if err != nil {
			return err
		}
		var tripIDs []uuid.UUID
		for _, it := range page.Items {
			if it.Wave.TripID != nil {
				tripIDs = append(tripIDs, *it.Wave.TripID)
			}
		}
		cards, err := h.svc.TripCards(c.Request.Context(), tripIDs)
		if err != nil {
			return err
		}
		now := h.clock.Now()
		out := make([]listedWaveResponse, len(page.Items))
		for i, it := range page.Items {
			out[i] = listedWaveResponse{waveResponse: toWave(it.Wave, it.Status), Traveller: matching.Card(it.Other, now)}
			if it.Wave.TripID != nil {
				if card, ok := cards[*it.Wave.TripID]; ok {
					cr := catalog.ToCardResponse(card)
					out[i].Trip = &cr
				}
			}
		}
		c.JSON(http.StatusOK, gin.H{"waves": out, "next_cursor": nextCursor(page.NextCursor)})
		return nil
	}
}

type listedConnectionResponse struct {
	Traveller   matching.CardResponse `json:"traveller"`
	TripID      *uuid.UUID            `json:"trip_id"`
	ConnectedAt time.Time             `json:"connected_at"`
}

func (h *Handler) connections(c *gin.Context) error {
	caller, err := callerID(c)
	if err != nil {
		return err
	}
	limit, err := queryLimit(c)
	if err != nil {
		return err
	}
	page, err := h.svc.Connections(c.Request.Context(), caller, c.Query("q"), limit, c.Query("cursor"))
	if err != nil {
		return err
	}
	now := h.clock.Now()
	out := make([]listedConnectionResponse, len(page.Items))
	for i, it := range page.Items {
		out[i] = listedConnectionResponse{Traveller: matching.Card(it.Other, now), TripID: it.TripID, ConnectedAt: it.ConnectedAt}
	}
	c.JSON(http.StatusOK, gin.H{"connections": out, "next_cursor": nextCursor(page.NextCursor)})
	return nil
}

func (h *Handler) removeConnection(c *gin.Context) error {
	caller, err := callerID(c)
	if err != nil {
		return err
	}
	if other, err := uuid.Parse(c.Param("user_id")); err == nil {
		if err := h.svc.RemoveConnection(c.Request.Context(), caller, other); err != nil {
			return err
		}
	}
	c.Status(http.StatusNoContent)
	return nil
}
