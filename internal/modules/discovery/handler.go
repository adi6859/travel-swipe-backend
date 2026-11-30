package discovery

import (
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/adi6859/travel-swipe-backend/internal/modules/catalog"
	"github.com/adi6859/travel-swipe-backend/internal/platform/httpx"
	"github.com/adi6859/travel-swipe-backend/internal/platform/ratelimit"
	"github.com/adi6859/travel-swipe-backend/pkg/ctxutil"
	apperrors "github.com/adi6859/travel-swipe-backend/pkg/errors"
)

type Handler struct {
	svc          *Service
	responder    *httpx.Responder
	requireAuth  gin.HandlerFunc
	swipeLimiter *ratelimit.Limiter
}

// NewHandler takes the auth middleware, which must place the caller's user ID
// in the request context (ctxutil.WithUserID). A nil swipeLimiter disables the
// per-user swipe limit.
func NewHandler(svc *Service, responder *httpx.Responder, requireAuth gin.HandlerFunc, swipeLimiter *ratelimit.Limiter) *Handler {
	return &Handler{svc: svc, responder: responder, requireAuth: requireAuth, swipeLimiter: swipeLimiter}
}

// NewSwipeLimiter returns the per-user swipe limiter (300 per hour).
func NewSwipeLimiter() *ratelimit.Limiter {
	return ratelimit.New(SwipesPerHour, swipeLimiterPeriod)
}

func (h *Handler) RegisterRoutes(api *gin.RouterGroup) {
	authed := api.Group("", h.requireAuth)
	authed.GET("/feed", h.responder.Handle(h.feed))
	authed.POST("/trips/:id/swipe", h.responder.Handle(h.swipe))

	me := api.Group("/users/me", h.requireAuth)
	me.GET("/saved-trips", h.responder.Handle(h.listSaved))
	me.PUT("/saved-trips/:trip_id", h.responder.Handle(h.save))
	me.DELETE("/saved-trips/:trip_id", h.responder.Handle(h.unsave))
	me.GET("/travel-dna", h.responder.Handle(h.travelDNA))
}

type matchResponse struct {
	MatchPercent    *int     `json:"match_percent"`
	SharedInterests []string `json:"shared_interests"`
	Reasons         []string `json:"reasons"`
}

type feedCardResponse struct {
	catalog.CardResponse
	InterestedCount int           `json:"interested_count"`
	Match           matchResponse `json:"match"`
}

type savedCardResponse struct {
	catalog.CardResponse
	InterestedCount int       `json:"interested_count"`
	SavedAt         time.Time `json:"saved_at"`
	Bookable        bool      `json:"bookable"`
	Interested      bool      `json:"interested"`
}

type swipeRequest struct {
	Action string `json:"action"`
}

type dnaDimensionResponse struct {
	Key   string `json:"key"`
	Score int    `json:"score"`
}

func callerID(c *gin.Context) (uuid.UUID, error) {
	id, err := uuid.Parse(ctxutil.UserID(c.Request.Context()))
	if err != nil {
		return uuid.Nil, apperrors.Unauthorized("authentication required")
	}
	return id, nil
}

// limitParam parses limit; 0 means "use the default" and is reported invalid
// when sent explicitly.
func limitParam(c *gin.Context, max int) (int, error) {
	raw, ok := c.GetQuery("limit")
	if !ok {
		return 0, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > max {
		return 0, apperrors.InvalidFields("request validation failed",
			map[string]string{"limit": "must be between 1 and " + strconv.Itoa(max)})
	}
	return n, nil
}

func nextCursor(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func (h *Handler) feed(c *gin.Context) error {
	userID, err := callerID(c)
	if err != nil {
		return err
	}
	limit, err := limitParam(c, maxFeedLimit)
	if err != nil {
		return err
	}
	page, err := h.svc.Feed(c.Request.Context(), userID, limit, c.Query("cursor"))
	if err != nil {
		return err
	}
	out := make([]feedCardResponse, 0, len(page.Items))
	for _, it := range page.Items {
		out = append(out, feedCardResponse{
			CardResponse:    catalog.ToCardResponse(it.Card),
			InterestedCount: it.Card.InterestedCount,
			Match: matchResponse{
				MatchPercent: it.Match.MatchPercent, SharedInterests: it.Match.SharedInterests, Reasons: it.Match.Reasons,
			},
		})
	}
	c.JSON(http.StatusOK, gin.H{"mode": page.Mode, "trips": out, "next_cursor": nextCursor(page.NextCursor)})
	return nil
}

func (h *Handler) swipe(c *gin.Context) error {
	userID, err := callerID(c)
	if err != nil {
		return err
	}
	tripID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return apperrors.NotFound("trip not found")
	}
	var req swipeRequest
	if err := httpx.DecodeStrictJSON(c, &req); err != nil {
		return err
	}
	if h.swipeLimiter != nil {
		if ok, retryAfter := h.swipeLimiter.Allow("swipe:" + userID.String()); !ok {
			return ratelimit.Rejected(c, retryAfter)
		}
	}
	res, err := h.svc.Swipe(c.Request.Context(), userID, tripID, Action(req.Action))
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, gin.H{"action": res.Action, "saved": res.Saved, "interested": res.Interested})
	return nil
}

func (h *Handler) save(c *gin.Context) error {
	userID, err := callerID(c)
	if err != nil {
		return err
	}
	tripID, err := uuid.Parse(c.Param("trip_id"))
	if err != nil {
		return apperrors.NotFound("trip not found")
	}
	if err := h.svc.Save(c.Request.Context(), userID, tripID); err != nil {
		return err
	}
	c.Status(http.StatusNoContent)
	return nil
}

func (h *Handler) unsave(c *gin.Context) error {
	userID, err := callerID(c)
	if err != nil {
		return err
	}
	if tripID, err := uuid.Parse(c.Param("trip_id")); err == nil {
		if err := h.svc.Unsave(c.Request.Context(), userID, tripID); err != nil {
			return err
		}
	}
	c.Status(http.StatusNoContent)
	return nil
}

func (h *Handler) listSaved(c *gin.Context) error {
	userID, err := callerID(c)
	if err != nil {
		return err
	}
	limit, err := limitParam(c, maxSavedLimit)
	if err != nil {
		return err
	}
	page, err := h.svc.SavedTrips(c.Request.Context(), userID, limit, c.Query("cursor"))
	if err != nil {
		return err
	}
	out := make([]savedCardResponse, 0, len(page.Items))
	for _, it := range page.Items {
		out = append(out, savedCardResponse{
			CardResponse:    catalog.ToCardResponse(it.Card),
			InterestedCount: it.Card.InterestedCount,
			SavedAt:         it.SavedAt.UTC(),
			Bookable:        it.Card.Status == "published",
			Interested:      it.Interested,
		})
	}
	c.JSON(http.StatusOK, gin.H{"trips": out, "next_cursor": nextCursor(page.NextCursor)})
	return nil
}

func (h *Handler) travelDNA(c *gin.Context) error {
	userID, err := callerID(c)
	if err != nil {
		return err
	}
	dna, err := h.svc.TravelDNA(c.Request.Context(), userID)
	if err != nil {
		return err
	}
	dims := make([]dnaDimensionResponse, len(dna.Dimensions))
	for i, d := range dna.Dimensions {
		dims[i] = dnaDimensionResponse(d)
	}
	c.JSON(http.StatusOK, gin.H{"dimensions": dims, "based_on_swipes": dna.BasedOnSwipes})
	return nil
}
