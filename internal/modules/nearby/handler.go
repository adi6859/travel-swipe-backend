package nearby

import (
	"math"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/adi6859/travel-swipe-backend/internal/modules/matching"
	"github.com/adi6859/travel-swipe-backend/internal/modules/safety"
	"github.com/adi6859/travel-swipe-backend/internal/modules/users"
	"github.com/adi6859/travel-swipe-backend/internal/platform/httpx"
	"github.com/adi6859/travel-swipe-backend/internal/platform/ratelimit"
	"github.com/adi6859/travel-swipe-backend/pkg/clock"
	"github.com/adi6859/travel-swipe-backend/pkg/ctxutil"
	apperrors "github.com/adi6859/travel-swipe-backend/pkg/errors"
	"github.com/adi6859/travel-swipe-backend/pkg/patch"
)

type Handler struct {
	svc         *Service
	responder   *httpx.Responder
	requireAuth gin.HandlerFunc
	limits      Limiters
	clock       clock.Clock
}

// Limiters are the per-user limits; a nil limiter disables that limit.
type Limiters struct {
	Location *ratelimit.Limiter // location updates
	Search   *ratelimit.Limiter // list and map requests combined
}

// NewLimiters returns the production limits: 1 location update per minute and
// 60 list or map requests per hour.
func NewLimiters() Limiters {
	return Limiters{
		Location: ratelimit.New(locationUpdatesPerPeriod, locationUpdatePeriod),
		Search:   ratelimit.New(searchesPerPeriod, searchPeriod),
	}
}

// NewHandler takes the auth middleware, which must place the caller's user ID
// in the request context.
func NewHandler(svc *Service, responder *httpx.Responder, requireAuth gin.HandlerFunc, limits Limiters, clk clock.Clock) *Handler {
	return &Handler{svc: svc, responder: responder, requireAuth: requireAuth, limits: limits, clock: clk}
}

func (h *Handler) RegisterRoutes(api *gin.RouterGroup) {
	me := api.Group("/users/me", h.requireAuth)
	me.PUT("/location", h.responder.Handle(h.updateLocation))
	me.DELETE("/location", h.responder.Handle(h.clearLocation))
	me.GET("/nearby-settings", h.responder.Handle(h.settings))
	me.PATCH("/nearby-settings", h.responder.Handle(h.updateSettings))

	authed := api.Group("", h.requireAuth)
	authed.GET("/nearby", h.responder.Handle(h.list))
	authed.GET("/nearby/map", h.responder.Handle(h.mapPins))
}

func allow(c *gin.Context, l *ratelimit.Limiter, key string) error {
	if l == nil {
		return nil
	}
	if ok, retryAfter := l.Allow(key); !ok {
		return ratelimit.Rejected(c, retryAfter)
	}
	return nil
}

func invalidParam(field, msg string) error {
	return apperrors.InvalidFields("request validation failed", map[string]string{field: msg})
}

// intParam parses an optional integer query parameter; explicit values that
// do not parse, or are zero, become -1 so the service rejects them.
func intParam(c *gin.Context, name string) int {
	raw, ok := c.GetQuery(name)
	if !ok {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n == 0 {
		return -1
	}
	return n
}

type commonTripResponse struct {
	TripID      uuid.UUID `json:"trip_id"`
	Title       string    `json:"title"`
	Destination string    `json:"destination"`
}

type nearbyResponse struct {
	Traveller     matching.CardResponse   `json:"traveller"`
	Interests     []string                `json:"interests"`
	DistanceKm    *int                    `json:"distance_km"`
	Compatibility matching.CompatResponse `json:"compatibility"`
	CommonTrips   []commonTripResponse    `json:"common_trips"`
}

type pinResponse struct {
	UserID    uuid.UUID     `json:"user_id"`
	Avatar    *users.Avatar `json:"avatar"`
	Latitude  float64       `json:"latitude"`
	Longitude float64       `json:"longitude"`
}

func round5(v float64) float64 {
	return math.Round(v*1e5) / 1e5
}

func (h *Handler) list(c *gin.Context) error {
	userID, err := callerID(c)
	if err != nil {
		return err
	}
	q := Query{
		RadiusKm: intParam(c, "radius_km"), Filter: c.Query("filter"), Interest: c.Query("interest"),
		Limit: intParam(c, "limit"), Cursor: c.Query("cursor"),
	}
	if raw, ok := c.GetQuery("trip_id"); ok {
		id, err := uuid.Parse(raw)
		if err != nil {
			return invalidParam("trip_id", "must be a UUID")
		}
		q.TripID = &id
	}
	if _, err := checkRadius(q.RadiusKm); err != nil {
		return err
	}
	if err := allow(c, h.limits.Search, "nearby:"+userID.String()); err != nil {
		return err
	}
	page, err := h.svc.List(c.Request.Context(), userID, q)
	if err != nil {
		return err
	}
	now := h.clock.Now()
	out := make([]nearbyResponse, 0, len(page.Items))
	for _, it := range page.Items {
		trips := make([]commonTripResponse, len(it.CommonTrips))
		for i, t := range it.CommonTrips {
			trips[i] = commonTripResponse{TripID: t.TripID, Title: t.Title, Destination: t.Destination}
		}
		out = append(out, nearbyResponse{
			Traveller: matching.Card(it.Traveller, now), Interests: it.Traveller.Interests, DistanceKm: it.DistanceKm,
			Compatibility: matching.ToCompat(it.Compatibility), CommonTrips: trips,
		})
	}
	var next *string
	if page.NextCursor != "" {
		next = &page.NextCursor
	}
	c.JSON(http.StatusOK, gin.H{"travellers": out, "total": page.Total, "next_cursor": next})
	return nil
}

func (h *Handler) mapPins(c *gin.Context) error {
	userID, err := callerID(c)
	if err != nil {
		return err
	}
	radius := intParam(c, "radius_km")
	if _, err := checkRadius(radius); err != nil {
		return err
	}
	if err := allow(c, h.limits.Search, "nearby:"+userID.String()); err != nil {
		return err
	}
	view, err := h.svc.Map(c.Request.Context(), userID, radius)
	if err != nil {
		return err
	}
	pins := make([]pinResponse, len(view.Pins))
	for i, p := range view.Pins {
		pins[i] = pinResponse{
			UserID: p.UserID, Avatar: safety.AvatarResponse(p.AvatarURL, p.AvatarMeta),
			Latitude: round5(p.Latitude), Longitude: round5(p.Longitude),
		}
	}
	c.JSON(http.StatusOK, gin.H{"pins": pins, "total": view.Total})
	return nil
}

type locationRequest struct {
	Latitude  *float64 `json:"latitude"`
	Longitude *float64 `json:"longitude"`
}

type settingsRequest struct {
	Discoverable       patch.Field[bool]   `json:"discoverable"`
	DistanceVisibility patch.Field[string] `json:"distance_visibility"`
	ShowInterests      patch.Field[bool]   `json:"show_interests"`
	ShowCommonTrips    patch.Field[bool]   `json:"show_common_trips"`
}

type settingsResponse struct {
	Discoverable       bool   `json:"discoverable"`
	DistanceVisibility string `json:"distance_visibility"`
	ShowInterests      bool   `json:"show_interests"`
	ShowCommonTrips    bool   `json:"show_common_trips"`
}

func toSettingsResponse(s Settings) settingsResponse {
	return settingsResponse(s)
}

func callerID(c *gin.Context) (uuid.UUID, error) {
	id, err := uuid.Parse(ctxutil.UserID(c.Request.Context()))
	if err != nil {
		return uuid.Nil, apperrors.Unauthorized("authentication required")
	}
	return id, nil
}

func (h *Handler) updateLocation(c *gin.Context) error {
	userID, err := callerID(c)
	if err != nil {
		return err
	}
	var req locationRequest
	if err := httpx.DecodeStrictJSON(c, &req); err != nil {
		return err
	}
	if err := allow(c, h.limits.Location, "location:"+userID.String()); err != nil {
		return err
	}
	if err := h.svc.UpdateLocation(c.Request.Context(), userID, req.Latitude, req.Longitude); err != nil {
		return err
	}
	c.Status(http.StatusNoContent)
	return nil
}

func (h *Handler) clearLocation(c *gin.Context) error {
	userID, err := callerID(c)
	if err != nil {
		return err
	}
	if err := h.svc.ClearLocation(c.Request.Context(), userID); err != nil {
		return err
	}
	c.Status(http.StatusNoContent)
	return nil
}

func (h *Handler) settings(c *gin.Context) error {
	userID, err := callerID(c)
	if err != nil {
		return err
	}
	st, err := h.svc.Settings(c.Request.Context(), userID)
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, toSettingsResponse(st))
	return nil
}

func (h *Handler) updateSettings(c *gin.Context) error {
	userID, err := callerID(c)
	if err != nil {
		return err
	}
	var req settingsRequest
	if err := httpx.DecodeStrictJSON(c, &req); err != nil {
		return err
	}
	st, err := h.svc.UpdateSettings(c.Request.Context(), userID, SettingsUpdate(req))
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, toSettingsResponse(st))
	return nil
}
