package crews

import (
	"context"
	stdErrors "errors"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/adi6859/travel-swipe-backend/internal/modules/matching"
	"github.com/adi6859/travel-swipe-backend/internal/modules/notify"
	"github.com/adi6859/travel-swipe-backend/internal/modules/plans"
	"github.com/adi6859/travel-swipe-backend/internal/platform/database"
	"github.com/adi6859/travel-swipe-backend/internal/platform/pagecursor"
	"github.com/adi6859/travel-swipe-backend/pkg/clock"
	apperrors "github.com/adi6859/travel-swipe-backend/pkg/errors"
	"github.com/adi6859/travel-swipe-backend/pkg/require"
)

type Service struct {
	repo  *Repository
	tx    database.TxRunner
	clock clock.Clock
}

func NewService(repo *Repository, tx database.TxRunner, clk clock.Clock) *Service {
	require.AllNotNil("crews service", map[string]any{"repo": repo, "tx": tx, "clock": clk})
	return &Service{repo: repo, tx: tx, clock: clk}
}

func invalidField(field, msg string) error {
	return apperrors.InvalidFields("request validation failed", map[string]string{field: msg})
}

func withReason(code apperrors.Code, msg, reason string) error {
	return apperrors.New(code, msg, apperrors.WithSafeMessage(), apperrors.WithDetails(map[string]string{"reason": reason}))
}

var (
	errNotFound = apperrors.NotFound("crew not found")
	errSettled  = apperrors.Conflict("crew is archived or disbanded")
)

// mapErr turns repository sentinels into API errors; API errors pass through.
func mapErr(err error, op string) error {
	var appErr *apperrors.AppError
	switch {
	case stdErrors.As(err, &appErr):
		return err
	case stdErrors.Is(err, ErrCrewNotFound):
		return errNotFound
	case stdErrors.Is(err, errRequestNotFound):
		return apperrors.NotFound("join request not found")
	case stdErrors.Is(err, errInviteNotFound):
		return apperrors.NotFound("invite not found")
	case stdErrors.Is(err, errBadTrip):
		return invalidField("trip_id", "is not a published trip")
	case stdErrors.Is(err, errBadDeparture):
		return invalidField("departure_id", "is not an upcoming departure of this trip")
	}
	return apperrors.Internal(op, err)
}

func pageLimit(limit int) (int, error) {
	switch {
	case limit == 0:
		return defaultListLimit, nil
	case limit < 1 || limit > maxListLimit:
		return 0, invalidField("limit", "must be between 1 and "+strconv.Itoa(maxListLimit))
	}
	return limit, nil
}

func validName(name string, fields map[string]string) {
	if n := utf8.RuneCountInString(name); n < minNameLen || n > maxNameLen {
		fields["name"] = "must be between 3 and 60 characters"
	}
}

func validDescription(d string, fields map[string]string) {
	if utf8.RuneCountInString(d) > maxDescriptionLen {
		fields["description"] = "must be at most 1000 characters"
	}
}

func validCapacity(n int, fields map[string]string) {
	if n < minCapacity || n > maxCapacity {
		fields["capacity"] = "must be between 2 and 20"
	}
}

func validPolicy(p string, fields map[string]string) {
	if p != PolicyRequest && p != PolicyInviteOnly {
		fields["join_policy"] = "must be request or invite_only"
	}
}

// validateInput trims text fields in place and returns every invalid field,
// plus the first day of the month for month crews.
func validateInput(in *Input, today string) (map[string]string, *time.Time) {
	fields := map[string]string{}
	if in.TripID == uuid.Nil {
		fields["trip_id"] = "is not a published trip"
	}
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	validName(in.Name, fields)
	validDescription(in.Description, fields)
	validCapacity(in.Capacity, fields)
	validPolicy(in.JoinPolicy, fields)
	for field, age := range map[string]*int{"min_age": in.MinAge, "max_age": in.MaxAge} {
		if age != nil && (*age < minAgeBound || *age > maxAgeBound) {
			fields[field] = "must be between 18 and 100"
		}
	}
	if in.MinAge != nil && in.MaxAge != nil && *in.MinAge > *in.MaxAge && fields["max_age"] == "" {
		fields["max_age"] = "must not be below min_age"
	}
	var month *time.Time
	switch {
	case (in.DepartureID == nil) == (in.Month == nil):
		fields["departure_id"] = "send exactly one of departure_id or month"
	case in.Month != nil:
		m, ok := plans.ParseMonth(*in.Month)
		switch {
		case !ok:
			fields["month"] = "must be YYYY-MM"
		case m.Format(monthLayout) < today[:7]:
			fields["month"] = "must not be before the current month"
		default:
			month = &m
		}
	}
	return fields, month
}

// monthRange is a calendar month as YYYY-MM-DD bounds.
type monthRange struct {
	Start, End string
}

func parseMonth(raw string) (monthRange, bool) {
	m, ok := plans.ParseMonth(raw)
	if !ok {
		return monthRange{}, false
	}
	return monthRange{Start: m.Format(dateLayout), End: m.AddDate(0, 1, -1).Format(dateLayout)}, true
}

// Create creates a crew with the caller as owner.
func (s *Service) Create(ctx context.Context, caller uuid.UUID, in Input) (View, error) {
	now := s.clock.Now()
	today := plans.Today(now)
	fields, month := validateInput(&in, today)
	if len(fields) > 0 {
		return View{}, apperrors.InvalidFields("request validation failed", fields)
	}
	id := uuid.Must(uuid.NewV7())
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		if err := s.repo.lockUser(ctx, caller); err != nil {
			return err
		}
		ok, err := s.repo.tripPublished(ctx, in.TripID, now)
		if err != nil {
			return err
		}
		if !ok {
			return errBadTrip
		}
		n := newCrew{ID: id, Owner: caller, In: in, Description: in.Description, Now: now}
		if in.DepartureID != nil {
			if n.Start, n.End, err = s.repo.upcomingDeparture(ctx, in.TripID, *in.DepartureID, today); err != nil {
				return err
			}
		} else {
			n.Month, n.Start, n.End = month, *month, month.AddDate(0, 1, -1)
		}
		a, err := s.repo.applicant(ctx, caller, uuid.Nil)
		if err != nil {
			return err
		}
		switch eligibility(rules{WomenOnly: in.WomenOnly, MinAge: in.MinAge, MaxAge: in.MaxAge}, a, now) {
		case "":
		case ReasonProfileIncomplete:
			return withReason(apperrors.CodeConflict, "add a display name and date of birth before creating a crew", ReasonProfileIncomplete)
		case ReasonWomenOnly:
			return withReason(apperrors.CodeForbidden, "only women can create a women-only crew", ReasonWomenOnly)
		case ReasonAgeRange:
			return withReason(apperrors.CodeForbidden, "your age is outside the crew's age range", ReasonAgeRange)
		case ReasonCrewLimit:
			return withReason(apperrors.CodeConflict, "active crew limit reached; leave a crew first", ReasonCrewLimit)
		}
		owned, err := s.repo.countOwned(ctx, caller)
		if err != nil {
			return err
		}
		if owned >= maxOwnedCrews {
			return withReason(apperrors.CodeConflict, "owned crew limit reached", ReasonOwnedLimit)
		}
		return s.repo.insertCrew(ctx, n)
	})
	if err != nil {
		return View{}, mapErr(err, "create crew")
	}
	return s.Get(ctx, caller, id)
}

// Get returns the crew as seen by the caller: members see the roster;
// non-members see it only when it would be listed to them or they hold a
// live invite.
func (s *Service) Get(ctx context.Context, caller, crewID uuid.UUID) (View, error) {
	c, err := s.repo.crew(ctx, crewID)
	if err != nil {
		return View{}, mapErr(err, "load crew")
	}
	role, err := s.repo.role(ctx, caller, crewID)
	if err != nil {
		return View{}, apperrors.Internal("load crew role", err)
	}
	if role == "" {
		now := s.clock.Now()
		ok, err := s.repo.viewable(ctx, caller, crewID, plans.Today(now), now)
		if err != nil {
			return View{}, apperrors.Internal("check crew visibility", err)
		}
		if !ok {
			return View{}, errNotFound
		}
	}
	return s.build(ctx, caller, c, role)
}

func (s *Service) build(ctx context.Context, caller uuid.UUID, c Crew, role string) (View, error) {
	v := View{Crew: c, MyRole: role}
	if role == "" {
		owners, err := s.owners(ctx, caller, []uuid.UUID{c.ID})
		if err != nil {
			return View{}, err
		}
		v.Owner = owners[c.ID]
		return v, nil
	}
	rows, err := s.repo.members(ctx, c.ID, caller)
	if err != nil {
		return View{}, apperrors.Internal("load crew members", err)
	}
	v.Members = make([]Member, len(rows))
	for i, r := range rows {
		v.Members[i] = Member{Traveller: r.Traveller, Role: r.Role, JoinedAt: r.JoinedAt}
		if r.Role == RoleOwner {
			v.Owner = &v.Members[i].Traveller
		}
	}
	return v, nil
}

func (s *Service) owners(ctx context.Context, caller uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]*matching.Traveller, error) {
	rows, err := s.repo.owners(ctx, ids, caller)
	if err != nil {
		return nil, apperrors.Internal("load crew owners", err)
	}
	out := make(map[uuid.UUID]*matching.Traveller, len(rows))
	for i := range rows {
		out[rows[i].CrewID] = &rows[i].Traveller
	}
	return out, nil
}

// authorize checks that the caller's role is one of allowed. Non-members get
// 403 when they can see the crew and 404 otherwise.
func (s *Service) authorize(ctx context.Context, caller, crewID uuid.UUID, role string, allowed ...string) error {
	if role == "" {
		now := s.clock.Now()
		ok, err := s.repo.viewable(ctx, caller, crewID, plans.Today(now), now)
		if err != nil {
			return err
		}
		if !ok {
			return errNotFound
		}
	}
	if !slices.Contains(allowed, role) {
		return apperrors.Forbidden("you do not have permission to do this")
	}
	return nil
}

func validateUpdate(u *Update) map[string]string {
	fields := map[string]string{}
	for _, f := range u.Immutable {
		fields[f] = "cannot be changed after creation"
	}
	if u.Name != nil {
		*u.Name = strings.TrimSpace(*u.Name)
		validName(*u.Name, fields)
	}
	if u.Description != nil {
		*u.Description = strings.TrimSpace(*u.Description)
		validDescription(*u.Description, fields)
	}
	if u.Capacity != nil {
		validCapacity(*u.Capacity, fields)
	}
	if u.JoinPolicy != nil {
		validPolicy(*u.JoinPolicy, fields)
	}
	if u.Status != nil && *u.Status != StatusOpen && *u.Status != StatusClosed {
		fields["status"] = "must be open or closed"
	}
	return fields
}

// Update edits a crew (owner or admin). Closing it expires pending join
// requests.
func (s *Service) Update(ctx context.Context, caller, crewID uuid.UUID, u Update) (View, error) {
	if fields := validateUpdate(&u); len(fields) > 0 {
		return View{}, apperrors.InvalidFields("request validation failed", fields)
	}
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		if err := s.repo.lockCrew(ctx, crewID); err != nil {
			return err
		}
		role, err := s.repo.role(ctx, caller, crewID)
		if err != nil {
			return err
		}
		if err := s.authorize(ctx, caller, crewID, role, RoleOwner, RoleAdmin); err != nil {
			return err
		}
		c, err := s.repo.crew(ctx, crewID)
		if err != nil {
			return err
		}
		if c.settled() {
			return errSettled
		}
		if u.Capacity != nil && *u.Capacity < c.MemberCount {
			return apperrors.Conflict("capacity cannot be below the current number of members")
		}
		if err := s.repo.updateCrew(ctx, crewID, u, s.clock.Now()); err != nil {
			return err
		}
		if u.Status != nil && *u.Status == StatusClosed && c.StoredStatus != StatusClosed {
			return s.repo.expireRequests(ctx, crewID)
		}
		return nil
	})
	if err != nil {
		return View{}, mapErr(err, "update crew")
	}
	return s.Get(ctx, caller, crewID)
}

// Disband ends the crew (owner only). Repeating it is a no-op.
func (s *Service) Disband(ctx context.Context, caller, crewID uuid.UUID) error {
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		if err := s.repo.lockCrew(ctx, crewID); err != nil {
			return err
		}
		role, err := s.repo.role(ctx, caller, crewID)
		if err != nil {
			return err
		}
		if err := s.authorize(ctx, caller, crewID, role, RoleOwner); err != nil {
			return err
		}
		c, err := s.repo.crew(ctx, crewID)
		if err != nil {
			return err
		}
		switch c.StoredStatus {
		case StatusDisbanded:
			return nil
		case StatusArchived:
			return errSettled
		}
		members, err := s.repo.activeMemberIDs(ctx, crewID)
		if err != nil {
			return err
		}
		if err := s.repo.disband(ctx, crewID, caller, s.clock.Now()); err != nil {
			return err
		}
		return s.notify(ctx, notify.TypeCrewDisbanded, caller, c, members, nil)
	})
	if err != nil {
		return mapErr(err, "disband crew")
	}
	return nil
}

// ListMine lists crews the caller belongs to: running crews soonest first,
// or past crews (archived, or disbanded while a member) latest first.
func (s *Service) ListMine(ctx context.Context, caller uuid.UUID, when string, limit int, cursor string) (Page, error) {
	if when == "" {
		when = WhenActive
	}
	if when != WhenActive && when != WhenPast {
		return Page{}, invalidField("when", "must be active or past")
	}
	limit, err := pageLimit(limit)
	if err != nil {
		return Page{}, err
	}
	scope := pagecursor.Scope("crews:mine", caller.String(), when)
	var pos minePos
	ok, err := pagecursor.Decode(cursor, scope, &pos)
	if err != nil {
		return Page{}, invalidField("cursor", "is invalid")
	}
	var after *minePos
	if ok {
		after = &pos
	}
	rows, err := s.repo.listMine(ctx, caller, when, after, limit+1)
	if err != nil {
		return Page{}, apperrors.Internal("list crews", err)
	}
	var page Page
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[limit-1]
		date := last.StartDate
		if when == WhenPast {
			date = last.EndDate
		}
		page.NextCursor = pagecursor.Encode(scope, minePos{Date: date.Format(dateLayout), ID: last.ID})
	}
	crews := make([]Crew, len(rows))
	for i, r := range rows {
		crews[i] = r.Crew
	}
	page.Items, err = s.withOwners(ctx, caller, crews)
	if err != nil {
		return Page{}, err
	}
	for i, r := range rows {
		page.Items[i].MyRole = r.MyRole
	}
	return page, nil
}

func (s *Service) withOwners(ctx context.Context, caller uuid.UUID, crews []Crew) ([]View, error) {
	ids := make([]uuid.UUID, len(crews))
	for i, c := range crews {
		ids[i] = c.ID
	}
	owners, err := s.owners(ctx, caller, ids)
	if err != nil {
		return nil, err
	}
	out := make([]View, len(crews))
	for i, c := range crews {
		out[i] = View{Crew: c, Owner: owners[c.ID]}
	}
	return out, nil
}

// DiscoverQuery filters trip discovery; DepartureID and Month are exclusive.
type DiscoverQuery struct {
	TripID      uuid.UUID
	DepartureID *uuid.UUID
	Month       string
	Limit       int
	Cursor      string
}

// Discover lists crews on a trip that the caller may join (or belongs to):
// open, request-policy crews that are not over, with the caller's plan
// departure first, then crews with spots, then newest.
func (s *Service) Discover(ctx context.Context, caller uuid.UUID, q DiscoverQuery) (Page, error) {
	limit, err := pageLimit(q.Limit)
	if err != nil {
		return Page{}, err
	}
	var month monthRange
	if q.Month != "" {
		if q.DepartureID != nil {
			return Page{}, invalidField("month", "send at most one of departure_id or month")
		}
		var ok bool
		if month, ok = parseMonth(q.Month); !ok {
			return Page{}, invalidField("month", "must be YYYY-MM")
		}
	}
	dep := ""
	if q.DepartureID != nil {
		dep = q.DepartureID.String()
	}
	scope := pagecursor.Scope("crews:trip", caller.String(), q.TripID.String(), dep, q.Month)
	var pos discoverPos
	ok, err := pagecursor.Decode(q.Cursor, scope, &pos)
	if err != nil {
		return Page{}, invalidField("cursor", "is invalid")
	}
	now := s.clock.Now()
	listed, err := s.repo.tripListed(ctx, q.TripID, now)
	if err != nil {
		return Page{}, apperrors.Internal("load trip", err)
	}
	if !listed {
		return Page{}, apperrors.NotFound("trip not found")
	}
	planDep, err := s.repo.planDeparture(ctx, caller, q.TripID)
	if err != nil {
		return Page{}, apperrors.Internal("load plan", err)
	}
	dq := discoverQuery{
		Viewer: caller, TripID: q.TripID, PlanDep: planDep, DepartureID: q.DepartureID,
		MonthStart: month.Start, MonthEnd: month.End, Today: plans.Today(now), Limit: limit + 1,
	}
	if ok {
		dq.After = &pos
	}
	rows, err := s.repo.discover(ctx, dq)
	if err != nil {
		return Page{}, apperrors.Internal("discover crews", err)
	}
	var page Page
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[limit-1]
		page.NextCursor = pagecursor.Encode(scope, discoverPos{Tier: last.Tier, Full: last.FullRank, At: last.CreatedAt.UnixMicro(), ID: last.ID})
	}
	crews := make([]Crew, len(rows))
	for i, r := range rows {
		crews[i] = r.Crew
	}
	page.Items, err = s.withOwners(ctx, caller, crews)
	if err != nil {
		return Page{}, err
	}
	for i, r := range rows {
		page.Items[i].MyRole = r.MyRole
	}
	return page, nil
}
