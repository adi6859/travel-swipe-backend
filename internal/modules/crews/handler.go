package crews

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
	"github.com/adi6859/travel-swipe-backend/pkg/patch"
)

type Handler struct {
	svc         *Service
	responder   *httpx.Responder
	requireAuth gin.HandlerFunc
	clock       clock.Clock
}

// NewHandler takes the auth middleware, which must place the caller's user ID
// in the request context.
func NewHandler(svc *Service, responder *httpx.Responder, requireAuth gin.HandlerFunc, clk clock.Clock) *Handler {
	return &Handler{svc: svc, responder: responder, requireAuth: requireAuth, clock: clk}
}

func (h *Handler) RegisterRoutes(api *gin.RouterGroup) {
	authed := api.Group("", h.requireAuth)
	authed.POST("/crews", h.responder.Handle(h.create))
	authed.GET("/crews/:id", h.responder.Handle(h.get))
	authed.PATCH("/crews/:id", h.responder.Handle(h.update))
	authed.DELETE("/crews/:id", h.responder.Handle(h.disband))
	authed.GET("/trips/:id/crews", h.responder.Handle(h.discover))
	authed.GET("/users/me/crews", h.responder.Handle(h.listMine))
	h.registerMembershipRoutes(authed)
}

func callerID(c *gin.Context) (uuid.UUID, error) {
	id, err := uuid.Parse(ctxutil.UserID(c.Request.Context()))
	if err != nil {
		return uuid.Nil, apperrors.Unauthorized("authentication required")
	}
	return id, nil
}

func crewID(c *gin.Context) (uuid.UUID, error) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return uuid.Nil, errNotFound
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

type tripRef struct {
	ID          uuid.UUID `json:"id"`
	Title       string    `json:"title"`
	Destination string    `json:"destination"`
}

type memberResponse struct {
	Traveller matching.CardResponse `json:"traveller"`
	Role      string                `json:"role"`
	JoinedAt  time.Time             `json:"joined_at"`
}

type crewResponse struct {
	ID          uuid.UUID              `json:"id"`
	Trip        tripRef                `json:"trip"`
	DepartureID *uuid.UUID             `json:"departure_id"`
	Month       *string                `json:"month"`
	StartDate   string                 `json:"start_date"`
	EndDate     string                 `json:"end_date"`
	Name        string                 `json:"name"`
	Description string                 `json:"description"`
	Capacity    int                    `json:"capacity"`
	JoinPolicy  string                 `json:"join_policy"`
	WomenOnly   bool                   `json:"women_only"`
	MinAge      *int                   `json:"min_age"`
	MaxAge      *int                   `json:"max_age"`
	Status      string                 `json:"status"`
	MemberCount int                    `json:"member_count"`
	SpotsLeft   int                    `json:"spots_left"`
	Owner       *matching.CardResponse `json:"owner"`
	MyRole      *string                `json:"my_role"`
	Members     []memberResponse       `json:"members"`
	CreatedAt   time.Time              `json:"created_at"`
}

func (h *Handler) toCrew(v View) crewResponse {
	now := h.clock.Now()
	c := v.Crew
	out := crewResponse{
		ID: c.ID, Trip: tripRef{ID: c.TripID, Title: c.TripTitle, Destination: c.TripDestination},
		DepartureID: c.DepartureID, StartDate: c.StartDate.Format(dateLayout), EndDate: c.EndDate.Format(dateLayout),
		Name: c.Name, Description: c.Description, Capacity: c.Capacity, JoinPolicy: c.JoinPolicy,
		WomenOnly: c.WomenOnly, MinAge: c.MinAge, MaxAge: c.MaxAge, Status: c.Status(),
		MemberCount: c.MemberCount, SpotsLeft: c.SpotsLeft(), CreatedAt: c.CreatedAt,
	}
	if c.Month != nil {
		m := c.Month.Format(monthLayout)
		out.Month = &m
	}
	if v.Owner != nil {
		card := matching.Card(*v.Owner, now)
		out.Owner = &card
	}
	if v.MyRole != "" {
		role := v.MyRole
		out.MyRole = &role
	}
	if v.Members != nil {
		out.Members = make([]memberResponse, len(v.Members))
		for i, m := range v.Members {
			out.Members[i] = memberResponse{Traveller: matching.Card(m.Traveller, now), Role: m.Role, JoinedAt: m.JoinedAt}
		}
	}
	return out
}

func (h *Handler) toPage(p Page) gin.H {
	out := make([]crewResponse, len(p.Items))
	for i, v := range p.Items {
		out[i] = h.toCrew(v)
	}
	return gin.H{"crews": out, "next_cursor": nextCursor(p.NextCursor)}
}

type createRequest struct {
	TripID      string  `json:"trip_id"`
	DepartureID *string `json:"departure_id"`
	Month       *string `json:"month"`
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Capacity    int     `json:"capacity"`
	JoinPolicy  string  `json:"join_policy"`
	WomenOnly   bool    `json:"women_only"`
	MinAge      *int    `json:"min_age"`
	MaxAge      *int    `json:"max_age"`
}

func (h *Handler) create(c *gin.Context) error {
	caller, err := callerID(c)
	if err != nil {
		return err
	}
	var req createRequest
	if err := httpx.DecodeStrictJSON(c, &req); err != nil {
		return err
	}
	tripID, err := uuid.Parse(req.TripID)
	if err != nil {
		tripID = uuid.Nil
	}
	in := Input{
		TripID: tripID, Month: req.Month, Name: req.Name, Description: req.Description, Capacity: req.Capacity,
		JoinPolicy: req.JoinPolicy, WomenOnly: req.WomenOnly, MinAge: req.MinAge, MaxAge: req.MaxAge,
	}
	if req.DepartureID != nil {
		dep, err := uuid.Parse(*req.DepartureID)
		if err != nil {
			dep = uuid.Nil
		}
		in.DepartureID = &dep
	}
	v, err := h.svc.Create(c.Request.Context(), caller, in)
	if err != nil {
		return err
	}
	c.JSON(http.StatusCreated, h.toCrew(v))
	return nil
}

func (h *Handler) get(c *gin.Context) error {
	caller, err := callerID(c)
	if err != nil {
		return err
	}
	id, err := crewID(c)
	if err != nil {
		return err
	}
	v, err := h.svc.Get(c.Request.Context(), caller, id)
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, h.toCrew(v))
	return nil
}

type updateRequest struct {
	Name        patch.Field[string]          `json:"name"`
	Description patch.Field[string]          `json:"description"`
	Capacity    patch.Field[int]             `json:"capacity"`
	JoinPolicy  patch.Field[string]          `json:"join_policy"`
	Status      patch.Field[string]          `json:"status"`
	TripID      patch.Field[json.RawMessage] `json:"trip_id"`
	DepartureID patch.Field[json.RawMessage] `json:"departure_id"`
	Month       patch.Field[json.RawMessage] `json:"month"`
	WomenOnly   patch.Field[json.RawMessage] `json:"women_only"`
	MinAge      patch.Field[json.RawMessage] `json:"min_age"`
	MaxAge      patch.Field[json.RawMessage] `json:"max_age"`
}

// value maps a sent field to a pointer; null becomes the zero value so
// validation rejects it (an empty description is allowed).
func value[T any](f patch.Field[T]) *T {
	if !f.Set {
		return nil
	}
	v := f.Value
	return &v
}

func (r updateRequest) toUpdate() Update {
	u := Update{
		Name: value(r.Name), Description: value(r.Description), Capacity: value(r.Capacity),
		JoinPolicy: value(r.JoinPolicy), Status: value(r.Status),
	}
	for name, f := range map[string]patch.Field[json.RawMessage]{
		"trip_id": r.TripID, "departure_id": r.DepartureID, "month": r.Month,
		"women_only": r.WomenOnly, "min_age": r.MinAge, "max_age": r.MaxAge,
	} {
		if f.Set {
			u.Immutable = append(u.Immutable, name)
		}
	}
	return u
}

func (h *Handler) update(c *gin.Context) error {
	caller, err := callerID(c)
	if err != nil {
		return err
	}
	id, err := crewID(c)
	if err != nil {
		return err
	}
	var req updateRequest
	if err := httpx.DecodeStrictJSON(c, &req); err != nil {
		return err
	}
	v, err := h.svc.Update(c.Request.Context(), caller, id, req.toUpdate())
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, h.toCrew(v))
	return nil
}

func (h *Handler) disband(c *gin.Context) error {
	caller, err := callerID(c)
	if err != nil {
		return err
	}
	id, err := crewID(c)
	if err != nil {
		return err
	}
	if err := h.svc.Disband(c.Request.Context(), caller, id); err != nil {
		return err
	}
	c.Status(http.StatusNoContent)
	return nil
}

func (h *Handler) discover(c *gin.Context) error {
	caller, err := callerID(c)
	if err != nil {
		return err
	}
	tripID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return apperrors.NotFound("trip not found")
	}
	limit, err := queryLimit(c)
	if err != nil {
		return err
	}
	q := DiscoverQuery{TripID: tripID, Month: c.Query("month"), Limit: limit, Cursor: c.Query("cursor")}
	if raw, ok := c.GetQuery("departure_id"); ok {
		dep, err := uuid.Parse(raw)
		if err != nil {
			return invalidField("departure_id", "is invalid")
		}
		q.DepartureID = &dep
	}
	page, err := h.svc.Discover(c.Request.Context(), caller, q)
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, h.toPage(page))
	return nil
}

func (h *Handler) listMine(c *gin.Context) error {
	caller, err := callerID(c)
	if err != nil {
		return err
	}
	limit, err := queryLimit(c)
	if err != nil {
		return err
	}
	page, err := h.svc.ListMine(c.Request.Context(), caller, c.Query("when"), limit, c.Query("cursor"))
	if err != nil {
		return err
	}
	c.JSON(http.StatusOK, h.toPage(page))
	return nil
}
