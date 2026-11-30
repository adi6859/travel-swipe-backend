package plans

import (
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/adi6859/travel-swipe-backend/internal/modules/catalog"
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
	api.PUT("/trips/:id/plan", h.requireAuth, h.responder.Handle(h.put))
	api.DELETE("/trips/:id/plan", h.requireAuth, h.responder.Handle(h.delete))
	api.GET("/users/me/plans", h.requireAuth, h.responder.Handle(h.list))
}

func callerID(c *gin.Context) (uuid.UUID, error) {
	id, err := uuid.Parse(ctxutil.UserID(c.Request.Context()))
	if err != nil {
		return uuid.Nil, apperrors.Unauthorized("authentication required")
	}
	return id, nil
}

type putRequest struct {
	DepartureID *string `json:"departure_id"`
	Month       *string `json:"month"`
	Stage       string  `json:"stage"`
	Visible     bool    `json:"visible_to_co_travellers"`
}

// PlanResponse is the plan shape shared by plan and matching endpoints.
type PlanResponse struct {
	TripID      uuid.UUID  `json:"trip_id"`
	DepartureID *uuid.UUID `json:"departure_id"`
	Month       *string    `json:"month"`
	StartDate   string     `json:"start_date"`
	EndDate     string     `json:"end_date"`
	Stage       string     `json:"stage"`
}

type ownPlanResponse struct {
	PlanResponse
	Visible   bool      `json:"visible_to_co_travellers"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type listedPlanResponse struct {
	ownPlanResponse
	Trip catalog.CardResponse `json:"trip"`
}

// ToPlanResponse renders the public part of a plan.
func ToPlanResponse(tripID uuid.UUID, depID *uuid.UUID, month *time.Time, start, end time.Time, stage string) PlanResponse {
	out := PlanResponse{
		TripID: tripID, DepartureID: depID, Stage: stage,
		StartDate: start.Format(dateLayout), EndDate: end.Format(dateLayout),
	}
	if month != nil {
		m := month.Format(monthLayout)
		out.Month = &m
	}
	return out
}

func toOwnPlan(p Plan) ownPlanResponse {
	return ownPlanResponse{
		PlanResponse: ToPlanResponse(p.TripID, p.DepartureID, p.Month, p.StartDate, p.EndDate, p.Stage),
		Visible:      p.Visible, CreatedAt: p.CreatedAt.UTC(), UpdatedAt: p.UpdatedAt.UTC(),
	}
}

func (h *Handler) put(c *gin.Context) error {
	userID, err := callerID(c)
	if err != nil {
		return err
	}
	tripID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return apperrors.NotFound("trip not found")
	}
	var req putRequest
	if err := httpx.DecodeStrictJSON(c, &req); err != nil {
		return err
	}
	in := Input{Stage: req.Stage, Visible: req.Visible}
	if req.DepartureID != nil {
		id, err := uuid.Parse(*req.DepartureID)
		if err != nil {
			return invalidField("departure_id", "must be a UUID")
		}
		in.DepartureID = &id
	}
	if req.Month != nil {
		m, ok := ParseMonth(*req.Month)
		if !ok {
			return invalidField("month", "must be YYYY-MM")
		}
		in.Month = &m
	}
	plan, err := h.svc.Put(c.Request.Context(), userID, tripID, in)
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, toOwnPlan(plan))
	return nil
}

func (h *Handler) delete(c *gin.Context) error {
	userID, err := callerID(c)
	if err != nil {
		return err
	}
	if tripID, err := uuid.Parse(c.Param("id")); err == nil {
		if err := h.svc.Delete(c.Request.Context(), userID, tripID); err != nil {
			return err
		}
	}
	c.Status(http.StatusNoContent)
	return nil
}

func (h *Handler) list(c *gin.Context) error {
	userID, err := callerID(c)
	if err != nil {
		return err
	}
	limit := 0
	if raw, ok := c.GetQuery("limit"); ok {
		if limit, err = strconv.Atoi(raw); err != nil || limit < 1 {
			return invalidField("limit", "must be between 1 and 50")
		}
	}
	page, err := h.svc.List(c.Request.Context(), userID, c.Query("when"), limit, c.Query("cursor"))
	if err != nil {
		return err
	}
	out := make([]listedPlanResponse, len(page.Items))
	for i, it := range page.Items {
		out[i] = listedPlanResponse{ownPlanResponse: toOwnPlan(it.Plan), Trip: catalog.ToCardResponse(it.Card)}
	}
	var next *string
	if page.NextCursor != "" {
		next = &page.NextCursor
	}
	c.JSON(http.StatusOK, gin.H{"plans": out, "next_cursor": next})
	return nil
}
