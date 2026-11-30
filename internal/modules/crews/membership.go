package crews

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/adi6859/travel-swipe-backend/internal/modules/matching"
	"github.com/adi6859/travel-swipe-backend/internal/modules/notify"
	"github.com/adi6859/travel-swipe-backend/internal/modules/plans"
	"github.com/adi6859/travel-swipe-backend/internal/platform/pagecursor"
	apperrors "github.com/adi6859/travel-swipe-backend/pkg/errors"
)

var (
	errAlreadyMember = apperrors.Conflict("already a member of this crew")
	errNotAccepting  = apperrors.Conflict("crew is full or not accepting members")
	errMemberMissing = apperrors.NotFound("member not found")
)

// lockedCrew takes the crew row lock and returns the crew with the caller's
// active role. Every membership change starts here, so capacity, roles and
// succession are decided on a roster nobody else can change meanwhile.
// Disbanded crews are 404 to people who were not in them at the end; other
// settled crews are 409.
func (s *Service) lockedCrew(ctx context.Context, caller, crewID uuid.UUID) (Crew, string, error) {
	if err := s.repo.lockCrew(ctx, crewID); err != nil {
		return Crew{}, "", err
	}
	c, err := s.repo.crew(ctx, crewID)
	if err != nil {
		return Crew{}, "", err
	}
	if c.StoredStatus == StatusDisbanded {
		was, err := s.repo.role(ctx, caller, crewID)
		if err != nil {
			return Crew{}, "", err
		}
		if was == "" {
			return Crew{}, "", ErrCrewNotFound
		}
	}
	if c.settled() {
		return Crew{}, "", errSettled
	}
	role, err := s.repo.activeRole(ctx, crewID, caller)
	return c, role, err
}

// accepting reports whether the crew takes new members: open, with a spot
// left, and its trip not over (IST). Finished crews wait for the sweeper to
// archive them.
func accepting(c Crew, now time.Time) bool {
	return c.StoredStatus == StatusOpen && c.MemberCount < c.Capacity && c.EndDate.Format(dateLayout) >= plans.Today(now)
}

// ineligible maps an eligibility reason to the caller-facing error; blocks
// are never named.
func ineligible(reason string) error {
	switch reason {
	case "":
		return nil
	case reasonBlocked:
		return withReason(apperrors.CodeForbidden, "you cannot join this crew", ReasonNotEligible)
	case ReasonProfileIncomplete:
		return withReason(apperrors.CodeForbidden, "add a display name and date of birth before joining a crew", reason)
	case ReasonCrewLimit:
		return withReason(apperrors.CodeForbidden, "active crew limit reached; leave a crew first", reason)
	}
	return withReason(apperrors.CodeForbidden, "you do not meet this crew's requirements", reason)
}

// RequestJoin creates a pending join request, or returns the caller's live
// one (created false).
func (s *Service) RequestJoin(ctx context.Context, caller, crewID uuid.UUID, message *string) (Request, bool, error) {
	if message != nil {
		trimmed := strings.TrimSpace(*message)
		message = &trimmed
		if trimmed == "" {
			message = nil
		} else if utf8.RuneCountInString(trimmed) > maxRequestMessageLen {
			return Request{}, false, invalidField("message", "must be at most 280 characters")
		}
	}
	var out Request
	created := false
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		now := s.clock.Now()
		c, role, err := s.lockedCrew(ctx, caller, crewID)
		if err != nil {
			return err
		}
		if role != "" {
			return errAlreadyMember
		}
		if live, ok, err := s.repo.liveRequest(ctx, crewID, caller, now); err != nil || ok {
			out = live
			return err
		}
		a, err := s.repo.applicant(ctx, caller, crewID)
		if err != nil {
			return err
		}
		reason := eligibility(c.rules(), a, now)
		if reason == reasonBlocked {
			return ErrCrewNotFound
		}
		if c.JoinPolicy != PolicyRequest || !accepting(c, now) {
			return apperrors.Conflict("crew is not accepting join requests")
		}
		if err := ineligible(reason); err != nil {
			return err
		}
		if err := s.repo.lockUser(ctx, caller); err != nil {
			return err
		}
		mine, err := s.repo.countLiveRequestsByUser(ctx, caller, now)
		if err != nil {
			return err
		}
		queued, err := s.repo.countLiveRequestsByCrew(ctx, crewID, now)
		if err != nil {
			return err
		}
		if mine >= maxRequestsPerUser || queued >= maxRequestsPerCrew {
			return apperrors.TooManyRequests("join request limit reached; try again later")
		}
		if err := s.repo.expireStale(ctx, crewID, caller, now); err != nil {
			return err
		}
		out = Request{
			ID: uuid.Must(uuid.NewV7()), CrewID: crewID, UserID: caller, Message: message,
			Status: StatusPending, CreatedAt: now, ExpiresAt: now.Add(requestTTL),
		}
		created = true
		if err := s.repo.insertRequest(ctx, out); err != nil {
			return err
		}
		return s.notifyRoles(ctx, notify.TypeCrewJoinRequested, caller, c, RoleOwner, RoleAdmin)
	})
	if err != nil {
		return Request{}, false, mapErr(err, "request to join crew")
	}
	return out, created, nil
}

// Requests lists the crew's pending join requests (owner or admin).
func (s *Service) Requests(ctx context.Context, caller, crewID uuid.UUID) ([]ListedRequest, error) {
	if _, err := s.repo.crew(ctx, crewID); err != nil {
		return nil, mapErr(err, "load crew")
	}
	role, err := s.repo.activeRole(ctx, crewID, caller)
	if err != nil {
		return nil, apperrors.Internal("load crew role", err)
	}
	if err := s.authorize(ctx, caller, crewID, role, RoleOwner, RoleAdmin); err != nil {
		return nil, mapErr(err, "authorize crew")
	}
	rows, err := s.repo.listRequests(ctx, crewID, caller, s.clock.Now())
	if err != nil {
		return nil, apperrors.Internal("list join requests", err)
	}
	out := make([]ListedRequest, len(rows))
	for i, r := range rows {
		// sqlx binds the shared user_id column to Request only.
		r.Traveller.UserID = r.Request.UserID
		out[i] = ListedRequest{Request: r.Request, Requester: r.Traveller}
	}
	return out, nil
}

// Approve admits the requester after re-checking eligibility and capacity
// under the crew lock. A full crew leaves the request pending.
func (s *Service) Approve(ctx context.Context, caller, crewID, requestID uuid.UUID) (View, error) {
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		now := s.clock.Now()
		c, role, err := s.lockedCrew(ctx, caller, crewID)
		if err != nil {
			return err
		}
		if err := s.authorize(ctx, caller, crewID, role, RoleOwner, RoleAdmin); err != nil {
			return err
		}
		req, err := s.repo.requestForUpdate(ctx, crewID, requestID)
		if err != nil {
			return err
		}
		if !req.live(now) {
			return apperrors.Conflict("join request is no longer pending")
		}
		if !accepting(c, now) {
			return errNotAccepting
		}
		if err := s.repo.lockUser(ctx, req.UserID); err != nil {
			return err
		}
		a, err := s.repo.applicant(ctx, req.UserID, crewID)
		if err != nil {
			return err
		}
		if eligibility(c.rules(), a, now) != "" {
			return withReason(apperrors.CodeConflict, "this traveller can no longer join the crew", "requester_ineligible")
		}
		if err := s.repo.addMember(ctx, crewID, req.UserID, RoleMember, now); err != nil {
			return err
		}
		if err := s.repo.decideRequest(ctx, req.ID, StatusApproved, caller, now); err != nil {
			return err
		}
		if err := s.repo.cancelInvite(ctx, crewID, req.UserID); err != nil {
			return err
		}
		if err := s.notify(ctx, notify.TypeCrewRequestApproved, caller, c, []uuid.UUID{req.UserID}, nil); err != nil {
			return err
		}
		if role == RoleOwner {
			return nil
		}
		return s.notifyRoles(ctx, notify.TypeCrewMemberJoined, req.UserID, c, RoleOwner)
	})
	if err != nil {
		return View{}, mapErr(err, "approve join request")
	}
	return s.Get(ctx, caller, crewID)
}

// Decline declines a pending request (owner or admin); repeating it is a
// no-op.
func (s *Service) Decline(ctx context.Context, caller, crewID, requestID uuid.UUID) error {
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		_, role, err := s.lockedCrew(ctx, caller, crewID)
		if err != nil {
			return err
		}
		if err := s.authorize(ctx, caller, crewID, role, RoleOwner, RoleAdmin); err != nil {
			return err
		}
		req, err := s.repo.requestForUpdate(ctx, crewID, requestID)
		if err != nil {
			return err
		}
		now := s.clock.Now()
		switch {
		case req.Status == StatusDeclined:
			return nil
		case req.live(now):
			return s.repo.decideRequest(ctx, req.ID, StatusDeclined, caller, now)
		}
		return apperrors.Conflict("join request is no longer pending")
	})
	if err != nil {
		return mapErr(err, "decline join request")
	}
	return nil
}

// CancelRequest withdraws the caller's pending request, if any.
func (s *Service) CancelRequest(ctx context.Context, caller, crewID uuid.UUID) error {
	if err := s.repo.cancelRequest(ctx, crewID, caller); err != nil {
		return apperrors.Internal("cancel join request", err)
	}
	return nil
}

// Invite invites one of the caller's connections (owner or admin), or
// returns the live invite (created false). Only the owner may re-invite a
// removed member.
func (s *Service) Invite(ctx context.Context, caller, crewID, invitee uuid.UUID) (Invite, bool, error) {
	if invitee == caller {
		return Invite{}, false, invalidField("user_id", "cannot invite yourself")
	}
	var out Invite
	created := false
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		now := s.clock.Now()
		c, role, err := s.lockedCrew(ctx, caller, crewID)
		if err != nil {
			return err
		}
		if err := s.authorize(ctx, caller, crewID, role, RoleOwner, RoleAdmin); err != nil {
			return err
		}
		if !accepting(c, now) {
			return errNotAccepting
		}
		active, err := s.repo.userActive(ctx, invitee)
		if err != nil {
			return err
		}
		connected, err := s.repo.connected(ctx, caller, invitee)
		if err != nil {
			return err
		}
		if !active || !connected {
			return withReason(apperrors.CodeForbidden, "you can only invite your connections", "not_connected")
		}
		if r, err := s.repo.activeRole(ctx, crewID, invitee); err != nil || r != "" {
			if err != nil {
				return err
			}
			return errAlreadyMember
		}
		if live, ok, err := s.repo.liveInvite(ctx, crewID, invitee, now); err != nil || ok {
			out = live
			return err
		}
		a, err := s.repo.applicant(ctx, invitee, crewID)
		if err != nil {
			return err
		}
		if role == RoleOwner {
			a.Removed = false
		}
		switch reason := eligibility(c.rules(), a, now); reason {
		case "":
		case reasonBlocked:
			return withReason(apperrors.CodeForbidden, "this traveller cannot join this crew", ReasonNotEligible)
		default:
			return withReason(apperrors.CodeForbidden, "this traveller does not meet the crew's requirements", reason)
		}
		n, err := s.repo.countLiveInvitesByCrew(ctx, crewID, now)
		if err != nil {
			return err
		}
		if n >= maxInvitesPerCrew {
			return apperrors.TooManyRequests("invite limit reached for this crew")
		}
		if err := s.repo.expireStale(ctx, crewID, invitee, now); err != nil {
			return err
		}
		out = Invite{
			ID: uuid.Must(uuid.NewV7()), CrewID: crewID, InviteeID: invitee, InviterID: caller,
			Status: StatusPending, CreatedAt: now, ExpiresAt: now.Add(inviteTTL),
		}
		created = true
		if err := s.repo.insertInvite(ctx, out); err != nil {
			return err
		}
		return s.notify(ctx, notify.TypeCrewInviteReceived, caller, c, []uuid.UUID{invitee}, nil)
	})
	if err != nil {
		return Invite{}, false, mapErr(err, "invite to crew")
	}
	return out, created, nil
}

// Invites lists the caller's pending invites to running crews, newest first.
func (s *Service) Invites(ctx context.Context, caller uuid.UUID, limit int, cursor string) (InvitePage, error) {
	limit, err := pageLimit(limit)
	if err != nil {
		return InvitePage{}, err
	}
	scope := pagecursor.Scope("crews:invites", caller.String())
	var pos invitePos
	ok, err := pagecursor.Decode(cursor, scope, &pos)
	if err != nil {
		return InvitePage{}, invalidField("cursor", "is invalid")
	}
	var after *invitePos
	if ok {
		after = &pos
	}
	rows, err := s.repo.listInvites(ctx, caller, s.clock.Now(), after, limit+1)
	if err != nil {
		return InvitePage{}, apperrors.Internal("list crew invites", err)
	}
	var page InvitePage
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[limit-1]
		page.NextCursor = pagecursor.Encode(scope, invitePos{At: last.CreatedAt.UnixMicro(), ID: last.ID})
	}
	crewIDs := make([]uuid.UUID, len(rows))
	inviterIDs := make([]uuid.UUID, len(rows))
	for i, r := range rows {
		crewIDs[i], inviterIDs[i] = r.CrewID, r.InviterID
	}
	crews, err := s.repo.crewsByIDs(ctx, crewIDs)
	if err != nil {
		return InvitePage{}, apperrors.Internal("load invited crews", err)
	}
	views, err := s.withOwners(ctx, caller, crews)
	if err != nil {
		return InvitePage{}, err
	}
	byCrew := make(map[uuid.UUID]View, len(views))
	for _, v := range views {
		byCrew[v.Crew.ID] = v
	}
	inviters, err := s.repo.cards(ctx, inviterIDs, caller)
	if err != nil {
		return InvitePage{}, apperrors.Internal("load inviters", err)
	}
	byUser := make(map[uuid.UUID]*matching.Traveller, len(inviters))
	for i := range inviters {
		byUser[inviters[i].UserID] = &inviters[i]
	}
	page.Items = make([]ListedInvite, 0, len(rows))
	for _, r := range rows {
		if v, ok := byCrew[r.CrewID]; ok {
			page.Items = append(page.Items, ListedInvite{Invite: r, Crew: v, Inviter: byUser[r.InviterID]})
		}
	}
	return page, nil
}

// ownInvite loads an invite addressed to the caller.
func (s *Service) ownInvite(ctx context.Context, caller, inviteID uuid.UUID, forUpdate bool) (Invite, error) {
	inv, err := s.repo.invite(ctx, inviteID, forUpdate)
	if err != nil {
		return Invite{}, err
	}
	if inv.InviteeID != caller {
		return Invite{}, errInviteNotFound
	}
	return inv, nil
}

// AcceptInvite makes the caller a member after re-checking capacity and
// eligibility under the crew lock. A removal was already weighed when the
// invite was made, since only the owner can invite a removed member.
func (s *Service) AcceptInvite(ctx context.Context, caller, inviteID uuid.UUID) (View, error) {
	inv, err := s.ownInvite(ctx, caller, inviteID, false)
	if err != nil {
		return View{}, mapErr(err, "load invite")
	}
	err = s.tx.RunInTx(ctx, func(ctx context.Context) error {
		now := s.clock.Now()
		c, role, err := s.lockedCrew(ctx, caller, inv.CrewID)
		if err != nil {
			return err
		}
		if inv, err = s.ownInvite(ctx, caller, inviteID, true); err != nil {
			return err
		}
		if !inv.live(now) {
			return apperrors.Conflict("invite is no longer pending")
		}
		if role != "" {
			return errAlreadyMember
		}
		if !accepting(c, now) {
			return errNotAccepting
		}
		if err := s.repo.lockUser(ctx, caller); err != nil {
			return err
		}
		a, err := s.repo.applicant(ctx, caller, inv.CrewID)
		if err != nil {
			return err
		}
		a.Removed = false
		if err := ineligible(eligibility(c.rules(), a, now)); err != nil {
			return err
		}
		if err := s.repo.addMember(ctx, inv.CrewID, caller, RoleMember, now); err != nil {
			return err
		}
		if err := s.repo.answerInvite(ctx, inv.ID, StatusAccepted, now); err != nil {
			return err
		}
		if err := s.repo.cancelRequest(ctx, inv.CrewID, caller); err != nil {
			return err
		}
		return s.notifyRoles(ctx, notify.TypeCrewMemberJoined, caller, c, RoleOwner)
	})
	if err != nil {
		return View{}, mapErr(err, "accept invite")
	}
	return s.Get(ctx, caller, inv.CrewID)
}

// DeclineInvite declines an invite to the caller; repeating it is a no-op.
func (s *Service) DeclineInvite(ctx context.Context, caller, inviteID uuid.UUID) error {
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		inv, err := s.ownInvite(ctx, caller, inviteID, true)
		if err != nil {
			return err
		}
		now := s.clock.Now()
		switch {
		case inv.Status == StatusDeclined:
			return nil
		case inv.live(now):
			return s.repo.answerInvite(ctx, inv.ID, StatusDeclined, now)
		}
		return apperrors.Conflict("invite is no longer pending")
	})
	if err != nil {
		return mapErr(err, "decline invite")
	}
	return nil
}

// SetRole makes a member an admin or a plain member (owner only).
func (s *Service) SetRole(ctx context.Context, caller, crewID, target uuid.UUID, role string) (View, error) {
	if role != RoleAdmin && role != RoleMember {
		return View{}, invalidField("role", "must be admin or member")
	}
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		c, mine, err := s.lockedCrew(ctx, caller, crewID)
		if err != nil {
			return err
		}
		if err := s.authorize(ctx, caller, crewID, mine, RoleOwner); err != nil {
			return err
		}
		if target == caller {
			return invalidField("user_id", "use transfer to hand over ownership")
		}
		current, err := s.repo.activeRole(ctx, crewID, target)
		if err != nil {
			return err
		}
		if current == "" {
			return errMemberMissing
		}
		if current == role {
			return nil
		}
		if err := s.repo.setRole(ctx, crewID, target, role); err != nil {
			return err
		}
		return s.notify(ctx, notify.TypeCrewRoleChanged, caller, c, []uuid.UUID{target}, map[string]string{"role": role})
	})
	if err != nil {
		return View{}, mapErr(err, "change crew role")
	}
	return s.Get(ctx, caller, crewID)
}

// Transfer makes another member the owner and the caller an admin.
func (s *Service) Transfer(ctx context.Context, caller, crewID, target uuid.UUID) (View, error) {
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		c, mine, err := s.lockedCrew(ctx, caller, crewID)
		if err != nil {
			return err
		}
		if err := s.authorize(ctx, caller, crewID, mine, RoleOwner); err != nil {
			return err
		}
		current, err := s.repo.activeRole(ctx, crewID, target)
		if err != nil {
			return err
		}
		if target == caller || current == "" {
			return invalidField("user_id", "must be another current member")
		}
		if err := s.repo.setRole(ctx, crewID, caller, RoleAdmin); err != nil {
			return err
		}
		if err := s.repo.setRole(ctx, crewID, target, RoleOwner); err != nil {
			return err
		}
		return s.notify(ctx, notify.TypeCrewOwnershipTransferred, caller, c, []uuid.UUID{target}, nil)
	})
	if err != nil {
		return View{}, mapErr(err, "transfer crew ownership")
	}
	return s.Get(ctx, caller, crewID)
}

// Leave ends the caller's membership. A leaving owner hands over to the
// oldest admin, else the oldest member; the last member disbands the crew.
func (s *Service) Leave(ctx context.Context, caller, crewID uuid.UUID) error {
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		now := s.clock.Now()
		c, role, err := s.lockedCrew(ctx, caller, crewID)
		if err != nil {
			return err
		}
		if role == "" {
			return ErrCrewNotFound
		}
		if err := s.repo.endMembership(ctx, crewID, caller, exitLeft, caller, now); err != nil {
			return err
		}
		if role != RoleOwner {
			return nil
		}
		next, ok, err := s.repo.successor(ctx, crewID)
		if err != nil {
			return err
		}
		if !ok {
			return s.repo.disband(ctx, crewID, caller, now)
		}
		if err := s.repo.setRole(ctx, crewID, next, RoleOwner); err != nil {
			return err
		}
		return s.notify(ctx, notify.TypeCrewOwnershipTransferred, caller, c, []uuid.UUID{next}, nil)
	})
	if err != nil {
		return mapErr(err, "leave crew")
	}
	return nil
}

// Remove ends another member's membership for good: the owner removes
// anyone, admins remove plain members.
func (s *Service) Remove(ctx context.Context, caller, crewID, target uuid.UUID) error {
	if target == caller {
		return invalidField("user_id", "use members/me to leave")
	}
	err := s.tx.RunInTx(ctx, func(ctx context.Context) error {
		c, role, err := s.lockedCrew(ctx, caller, crewID)
		if err != nil {
			return err
		}
		if err := s.authorize(ctx, caller, crewID, role, RoleOwner, RoleAdmin); err != nil {
			return err
		}
		current, err := s.repo.activeRole(ctx, crewID, target)
		if err != nil {
			return err
		}
		if current == "" {
			return errMemberMissing
		}
		if role == RoleAdmin && current != RoleMember {
			return apperrors.Forbidden("admins can only remove members")
		}
		if err := s.repo.endMembership(ctx, crewID, target, exitRemoved, caller, s.clock.Now()); err != nil {
			return err
		}
		return s.notify(ctx, notify.TypeCrewRemoved, caller, c, []uuid.UUID{target}, nil)
	})
	if err != nil {
		return mapErr(err, "remove crew member")
	}
	return nil
}
