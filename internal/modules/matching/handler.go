package matching

import (
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/adi6859/travel-swipe-backend/internal/modules/catalog"
	"github.com/adi6859/travel-swipe-backend/internal/modules/discovery"
	"github.com/adi6859/travel-swipe-backend/internal/modules/plans"
	"github.com/adi6859/travel-swipe-backend/internal/modules/safety"
	"github.com/adi6859/travel-swipe-backend/internal/modules/users"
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
	api.GET("/trips/:id/co-travellers", h.requireAuth, h.responder.Handle(h.coTravellers))
	api.GET("/users/me/matches", h.requireAuth, h.responder.Handle(h.matches))
	api.GET("/users/:id", h.requireAuth, h.responder.Handle(h.profile))
}

func callerID(c *gin.Context) (uuid.UUID, error) {
	id, err := uuid.Parse(ctxutil.UserID(c.Request.Context()))
	if err != nil {
		return uuid.Nil, apperrors.Unauthorized("authentication required")
	}
	return id, nil
}

func queryInt(c *gin.Context, name string) (int, error) {
	raw, ok := c.GetQuery(name)
	if !ok {
		return 0, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n == 0 {
		return 0, invalidField(name, "must be a non-zero integer")
	}
	return n, nil
}

func parseFilters(c *gin.Context) (Filters, int, error) {
	var f Filters
	var err error
	if f.MinAge, err = queryInt(c, "min_age"); err != nil {
		return f, 0, err
	}
	if f.MaxAge, err = queryInt(c, "max_age"); err != nil {
		return f, 0, err
	}
	if raw, ok := c.GetQuery("women_only"); ok {
		switch raw {
		case "true":
			f.WomenOnly = true
		case "false":
		default:
			return f, 0, invalidField("women_only", "must be true or false")
		}
	}
	limit, err := queryInt(c, "limit")
	return f, limit, err
}

// AgeOn returns whole years between dob and now in IST.
func AgeOn(dob, now time.Time) int {
	today := now.In(catalog.IST)
	years := today.Year() - dob.Year()
	if today.Month() < dob.Month() || (today.Month() == dob.Month() && today.Day() < dob.Day()) {
		years--
	}
	return years
}

// CardResponse is the public traveller card shared by matching and social
// lists. It never carries phone or exact birth date.
type CardResponse struct {
	ID          uuid.UUID     `json:"id"`
	DisplayName string        `json:"display_name"`
	Avatar      *users.Avatar `json:"avatar"`
	Age         *int          `json:"age"`
	Gender      *string       `json:"gender"`
	HomeCity    *string       `json:"home_city"`
}

// Card builds a traveller card with the age in IST at now.
func Card(t Traveller, now time.Time) CardResponse {
	out := CardResponse{ID: t.UserID, DisplayName: t.DisplayName, Avatar: safety.AvatarResponse(t.AvatarURL, t.AvatarMeta), HomeCity: t.HomeCity}
	if t.DateOfBirth != nil {
		age := AgeOn(*t.DateOfBirth, now)
		out.Age = &age
	}
	if t.Gender != nil && *t.Gender != "prefer_not_to_say" {
		out.Gender = t.Gender
	}
	return out
}

func (h *Handler) card(t Traveller) CardResponse {
	return Card(t, h.clock.Now())
}

type CompatResponse struct {
	MatchPercent    int      `json:"match_percent"`
	SharedInterests []string `json:"shared_interests"`
	SharedLanguages []string `json:"shared_languages"`
	SharedStyles    []string `json:"shared_styles"`
	Reasons         []string `json:"reasons"`
}

func ToCompat(c Compatibility) CompatResponse {
	return CompatResponse{
		MatchPercent: c.MatchPercent, SharedInterests: c.SharedInterests, SharedLanguages: c.SharedLanguages,
		SharedStyles: c.SharedStyles, Reasons: c.Reasons,
	}
}

type sharedPlanResponse struct {
	plans.PlanResponse
	Title       string `json:"title"`
	Destination string `json:"destination"`
}

func toPlan(p PlanInfo) plans.PlanResponse {
	return plans.ToPlanResponse(p.TripID, p.DepartureID, p.Month, p.StartDate, p.EndDate, p.Stage)
}

func toSharedPlans(ps []PlanInfo) []sharedPlanResponse {
	out := make([]sharedPlanResponse, len(ps))
	for i, p := range ps {
		out[i] = sharedPlanResponse{PlanResponse: toPlan(p), Title: p.Title, Destination: p.Destination}
	}
	return out
}

func nextCursor(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

type coTravellerResponse struct {
	Traveller     CardResponse       `json:"traveller"`
	Plan          plans.PlanResponse `json:"plan"`
	Compatibility CompatResponse     `json:"compatibility"`
}

func (h *Handler) coTravellers(c *gin.Context) error {
	caller, err := callerID(c)
	if err != nil {
		return err
	}
	tripID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return apperrors.Forbidden("make your plan on this trip visible to see co-travellers")
	}
	f, limit, err := parseFilters(c)
	if err != nil {
		return err
	}
	page, err := h.svc.CoTravellers(c.Request.Context(), caller, tripID, f, limit, c.Query("cursor"))
	if err != nil {
		return err
	}
	out := make([]coTravellerResponse, len(page.Items))
	for i, it := range page.Items {
		out[i] = coTravellerResponse{Traveller: h.card(it.Traveller), Plan: toPlan(it.Plan), Compatibility: ToCompat(it.Compatibility)}
	}
	c.JSON(http.StatusOK, gin.H{"co_travellers": out, "total": page.Total, "next_cursor": nextCursor(page.NextCursor)})
	return nil
}

type matchResponse struct {
	Traveller     CardResponse         `json:"traveller"`
	SharedPlans   []sharedPlanResponse `json:"shared_plans"`
	Compatibility CompatResponse       `json:"compatibility"`
}

func (h *Handler) matches(c *gin.Context) error {
	caller, err := callerID(c)
	if err != nil {
		return err
	}
	f, limit, err := parseFilters(c)
	if err != nil {
		return err
	}
	page, err := h.svc.Matches(c.Request.Context(), caller, f, limit, c.Query("cursor"))
	if err != nil {
		return err
	}
	out := make([]matchResponse, len(page.Items))
	for i, m := range page.Items {
		out[i] = matchResponse{Traveller: h.card(m.Traveller), SharedPlans: toSharedPlans(m.SharedPlans), Compatibility: ToCompat(m.Compatibility)}
	}
	var reason *string
	if page.Reason != "" {
		reason = &page.Reason
	}
	c.JSON(http.StatusOK, gin.H{"matches": out, "reason": reason, "next_cursor": nextCursor(page.NextCursor)})
	return nil
}

type dnaDimensionResponse struct {
	Key   string `json:"key"`
	Score int    `json:"score"`
}

type dnaResponse struct {
	Dimensions    []dnaDimensionResponse `json:"dimensions"`
	BasedOnSwipes int                    `json:"based_on_swipes"`
}

func toDNA(d discovery.DNA) dnaResponse {
	dims := make([]dnaDimensionResponse, len(d.Dimensions))
	for i, s := range d.Dimensions {
		dims[i] = dnaDimensionResponse(s)
	}
	return dnaResponse{Dimensions: dims, BasedOnSwipes: d.BasedOnSwipes}
}

type viewerResponse struct {
	IsSelf            bool                 `json:"is_self"`
	BlockedByMe       bool                 `json:"blocked_by_me"`
	ConnectionStatus  string               `json:"connection_status"`
	MutualConnections int                  `json:"mutual_connections"`
	SharedPlans       []sharedPlanResponse `json:"shared_plans"`
	Compatibility     *CompatResponse      `json:"compatibility"`
}

type profileResponse struct {
	CardResponse
	Bio          string         `json:"bio"`
	TravelStyles []string       `json:"travel_styles"`
	Interests    []string       `json:"interests"`
	Languages    []string       `json:"languages"`
	BudgetBand   *string        `json:"budget_band"`
	Pace         *string        `json:"pace"`
	Smoking      *string        `json:"smoking"`
	Drinking     *string        `json:"drinking"`
	Diet         *string        `json:"diet"`
	TravelDNA    dnaResponse    `json:"travel_dna"`
	Viewer       viewerResponse `json:"viewer"`
}

func (h *Handler) profile(c *gin.Context) error {
	caller, err := callerID(c)
	if err != nil {
		return err
	}
	target, err := uuid.Parse(c.Param("id"))
	if err != nil {
		return apperrors.NotFound("user not found")
	}
	p, dna, err := h.svc.Profile(c.Request.Context(), caller, target)
	if err != nil {
		return err
	}
	t := p.Traveller
	out := profileResponse{
		CardResponse: h.card(t), Bio: t.Bio, TravelStyles: t.Styles, Interests: t.Interests, Languages: t.Languages,
		BudgetBand: t.BudgetBand, Pace: t.Pace, Smoking: t.Smoking, Drinking: t.Drinking, Diet: t.Diet,
		TravelDNA: toDNA(dna),
		Viewer: viewerResponse{
			IsSelf: p.Viewer.IsSelf, ConnectionStatus: p.Viewer.ConnectionStatus, MutualConnections: p.Viewer.MutualConnections,
			SharedPlans: toSharedPlans(p.Viewer.SharedPlans),
		},
	}
	if p.Viewer.Compatibility != nil {
		cr := ToCompat(*p.Viewer.Compatibility)
		out.Viewer.Compatibility = &cr
	}
	c.JSON(http.StatusOK, out)
	return nil
}
