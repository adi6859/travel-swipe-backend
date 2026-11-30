package crews

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	apperrors "github.com/adi6859/travel-swipe-backend/pkg/errors"
)

func (f *fixture) connect(t *testing.T, a, b uuid.UUID) {
	t.Helper()
	_, err := f.db.Exec(`INSERT INTO connections (user_low, user_high, connected_at) VALUES (LEAST($1::uuid, $2::uuid), GREATEST($1::uuid, $2::uuid), $3)`,
		a, b, f.clk.Now())
	require.NoError(t, err)
}

func (f *fixture) requestJoin(t *testing.T, crew, user uuid.UUID) Request {
	t.Helper()
	r, _, err := f.svc.RequestJoin(context.Background(), user, crew, nil)
	require.NoError(t, err)
	f.clk.Advance(time.Second)
	return r
}

func (f *fixture) role(t *testing.T, crew, user uuid.UUID) string {
	t.Helper()
	role, err := f.svc.repo.activeRole(context.Background(), crew, user)
	require.NoError(t, err)
	return role
}

func (f *fixture) storedStatus(t *testing.T, table string, id uuid.UUID) string {
	t.Helper()
	var s string
	require.NoError(t, f.db.Get(&s, `SELECT status FROM `+table+` WHERE id = $1`, id))
	return s
}

func reasonOf(err error) string {
	return apperrors.Details(err)["reason"]
}

func TestRequestToJoin(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner, asha := f.woman(t, "Owner"), f.woman(t, "Asha")
	crew := f.create(t, owner, depInput(t, f, "kk-dec12")).Crew.ID

	msg := "  I trek every winter  "
	r, created, err := f.svc.RequestJoin(ctx, asha, crew, &msg)
	require.NoError(t, err)
	require.True(t, created)
	require.Equal(t, StatusPending, r.Status)
	require.Equal(t, "I trek every winter", *r.Message)
	again, created, err := f.svc.RequestJoin(ctx, asha, crew, nil)
	require.NoError(t, err)
	require.False(t, created, "a repeat returns the pending request")
	require.Equal(t, r.ID, again.ID)

	tooLong := strings.Repeat("a", maxRequestMessageLen+1)
	_, _, err = f.svc.RequestJoin(ctx, f.woman(t, "Bela"), crew, &tooLong)
	requireCode(t, err, apperrors.CodeInvalid)

	_, _, err = f.svc.RequestJoin(ctx, owner, crew, nil)
	requireCode(t, err, apperrors.CodeConflict, "members cannot request")

	_, _, err = f.svc.RequestJoin(ctx, f.woman(t, "Chitra"), uuid.Must(uuid.NewV7()), nil)
	requireCode(t, err, apperrors.CodeNotFound)

	f.clk.Advance(requestTTL)
	requests, err := f.svc.Requests(ctx, owner, crew)
	require.NoError(t, err)
	require.Empty(t, requests, "requests expire after 14 days")
	renewed, created, err := f.svc.RequestJoin(ctx, asha, crew, nil)
	require.NoError(t, err)
	require.True(t, created, "an expired request does not block a new one")
	require.NotEqual(t, r.ID, renewed.ID)
	require.Equal(t, StatusExpired, f.storedStatus(t, "crew_join_requests", r.ID))
}

func TestRequestNeedsOpenRequestCrew(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner, asha := f.woman(t, "Owner"), f.woman(t, "Asha")

	inviteIn := monthInput(f, "2026-12")
	inviteIn.JoinPolicy = PolicyInviteOnly
	inviteOnly := f.create(t, owner, inviteIn).Crew.ID
	_, _, err := f.svc.RequestJoin(ctx, asha, inviteOnly, nil)
	requireCode(t, err, apperrors.CodeConflict)

	smallIn := monthInput(f, "2026-12")
	smallIn.Capacity = 2
	full := f.create(t, owner, smallIn).Crew.ID
	f.join(t, full, f.woman(t, "Bela"), RoleMember)
	_, _, err = f.svc.RequestJoin(ctx, asha, full, nil)
	requireCode(t, err, apperrors.CodeConflict, "full")

	closed := f.create(t, owner, monthInput(f, "2026-12")).Crew.ID
	_, err = f.svc.Update(ctx, owner, closed, Update{Status: ptr(StatusClosed)})
	require.NoError(t, err)
	_, _, err = f.svc.RequestJoin(ctx, asha, closed, nil)
	requireCode(t, err, apperrors.CodeConflict, "closed")

	womenIn := monthInput(f, "2026-12")
	womenIn.WomenOnly = true
	women := f.create(t, owner, womenIn).Crew.ID
	_, _, err = f.svc.RequestJoin(ctx, f.man(t, "Ravi"), women, nil)
	requireCode(t, err, apperrors.CodeForbidden)
	require.Equal(t, ReasonWomenOnly, reasonOf(err))

	open := f.create(t, owner, monthInput(f, "2027-01")).Crew.ID
	blocker := f.woman(t, "Tara")
	f.block(t, owner, blocker)
	_, _, err = f.svc.RequestJoin(ctx, blocker, open, nil)
	requireCode(t, err, apperrors.CodeNotFound, "a block reads as a missing crew")

	_, err = f.db.Exec(`UPDATE crews SET status = 'archived' WHERE id = $1`, open)
	require.NoError(t, err)
	_, _, err = f.svc.RequestJoin(ctx, asha, open, nil)
	requireCode(t, err, apperrors.CodeConflict, "archived crews reject membership changes")
}

func TestPendingRequestLimits(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	asha := f.woman(t, "Asha")
	for range maxRequestsPerUser {
		f.requestJoin(t, f.create(t, f.woman(t, "Owner"), monthInput(f, "2026-12")).Crew.ID, asha)
	}
	extra := f.create(t, f.woman(t, "Owner"), monthInput(f, "2026-12")).Crew.ID
	_, _, err := f.svc.RequestJoin(ctx, asha, extra, nil)
	requireCode(t, err, apperrors.CodeTooManyRequests)

	busyIn := monthInput(f, "2026-12")
	busyIn.Capacity = 20
	busy := f.create(t, f.woman(t, "Owner"), busyIn).Crew.ID
	for range maxRequestsPerCrew {
		f.request(t, busy, f.woman(t, "Queued"))
	}
	_, _, err = f.svc.RequestJoin(ctx, f.woman(t, "Late"), busy, nil)
	requireCode(t, err, apperrors.CodeTooManyRequests, "a crew holds at most 50 pending requests")
}

func TestReviewJoinRequests(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner, admin, member := f.woman(t, "Owner"), f.woman(t, "Admin"), f.woman(t, "Member")
	in := depInput(t, f, "kk-dec12")
	in.Capacity = 4
	crew := f.create(t, owner, in).Crew.ID
	f.join(t, crew, admin, RoleAdmin)
	f.join(t, crew, member, RoleMember)
	first := f.requestJoin(t, crew, f.woman(t, "First"))
	second := f.requestJoin(t, crew, f.woman(t, "Second"))
	declined := f.requestJoin(t, crew, f.woman(t, "Third"))

	list, err := f.svc.Requests(ctx, admin, crew)
	require.NoError(t, err)
	require.Len(t, list, 3)
	require.Equal(t, first.ID, list[0].Request.ID, "oldest first")
	require.Equal(t, "First", list[0].Requester.DisplayName)
	require.Equal(t, first.UserID, list[0].Requester.UserID)
	_, err = f.svc.Requests(ctx, member, crew)
	requireCode(t, err, apperrors.CodeForbidden)

	_, err = f.svc.Approve(ctx, member, crew, first.ID)
	requireCode(t, err, apperrors.CodeForbidden, "plain members cannot approve")

	require.NoError(t, f.svc.Decline(ctx, owner, crew, declined.ID))
	require.NoError(t, f.svc.Decline(ctx, owner, crew, declined.ID), "repeating a decline is a no-op")
	require.Equal(t, StatusDeclined, f.storedStatus(t, "crew_join_requests", declined.ID))

	v, err := f.svc.Approve(ctx, admin, crew, first.ID)
	require.NoError(t, err)
	require.Equal(t, StatusFull, v.Crew.Status(), "approval into the last spot fills the crew")
	require.Equal(t, RoleMember, f.role(t, crew, first.UserID))
	require.Equal(t, StatusApproved, f.storedStatus(t, "crew_join_requests", first.ID))

	_, err = f.svc.Approve(ctx, owner, crew, second.ID)
	requireCode(t, err, apperrors.CodeConflict, "approving into a full crew")
	require.Equal(t, StatusPending, f.storedStatus(t, "crew_join_requests", second.ID), "the request stays pending")

	_, err = f.svc.Approve(ctx, owner, crew, first.ID)
	requireCode(t, err, apperrors.CodeConflict, "an approved request is no longer pending")
	_, err = f.svc.Approve(ctx, owner, crew, uuid.Must(uuid.NewV7()))
	requireCode(t, err, apperrors.CodeNotFound)
}

func TestApprovalRechecksEligibility(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner, member, asha := f.woman(t, "Owner"), f.woman(t, "Member"), f.woman(t, "Asha")
	crew := f.create(t, owner, depInput(t, f, "kk-dec12")).Crew.ID
	f.join(t, crew, member, RoleMember)
	r := f.requestJoin(t, crew, asha)

	f.block(t, member, asha)
	_, err := f.svc.Approve(ctx, owner, crew, r.ID)
	requireCode(t, err, apperrors.CodeConflict)
	require.Equal(t, "requester_ineligible", reasonOf(err), "a block with any member prevents admission")
	_, err = f.db.Exec(`DELETE FROM user_blocks`)
	require.NoError(t, err)

	for range maxActiveMemberships {
		f.join(t, f.create(t, f.woman(t, "Owner"), monthInput(f, "2027-01")).Crew.ID, asha, RoleMember)
	}
	_, err = f.svc.Approve(ctx, owner, crew, r.ID)
	require.Equal(t, "requester_ineligible", reasonOf(err), "the membership cap is re-checked")
}

func TestConcurrentApprovalsForLastSpot(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner, admin := f.woman(t, "Owner"), f.woman(t, "Admin")
	in := depInput(t, f, "kk-dec12")
	in.Capacity = 3
	crew := f.create(t, owner, in).Crew.ID
	f.join(t, crew, admin, RoleAdmin)
	a := f.requestJoin(t, crew, f.woman(t, "A"))
	b := f.requestJoin(t, crew, f.woman(t, "B"))

	for round := range 5 {
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for i, pair := range []struct {
			actor uuid.UUID
			req   uuid.UUID
		}{{owner, a.ID}, {admin, b.ID}} {
			wg.Go(func() {
				_, errs[i] = f.svc.Approve(ctx, pair.actor, crew, pair.req)
			})
		}
		wg.Wait()
		ok := 0
		for _, err := range errs {
			if err == nil {
				ok++
			} else {
				requireCode(t, err, apperrors.CodeConflict)
			}
		}
		require.Equal(t, 1, ok, "round %d: exactly one approval wins", round)
		var members int
		require.NoError(t, f.db.Get(&members, `SELECT count(*) FROM crew_members WHERE crew_id = $1 AND left_at IS NULL`, crew))
		require.Equal(t, 3, members)

		_, err := f.db.Exec(`DELETE FROM crew_members WHERE crew_id = $1 AND role = 'member'`, crew)
		require.NoError(t, err)
		_, err = f.db.Exec(`UPDATE crew_join_requests SET status = 'pending', decided_at = NULL, decided_by = NULL WHERE crew_id = $1`, crew)
		require.NoError(t, err)
	}
}

func TestCancelJoinRequest(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner, asha := f.woman(t, "Owner"), f.woman(t, "Asha")
	crew := f.create(t, owner, depInput(t, f, "kk-dec12")).Crew.ID
	r := f.requestJoin(t, crew, asha)

	require.NoError(t, f.svc.CancelRequest(ctx, asha, crew))
	require.NoError(t, f.svc.CancelRequest(ctx, asha, crew), "cancelling with nothing pending is fine")
	list, err := f.svc.Requests(ctx, owner, crew)
	require.NoError(t, err)
	require.Empty(t, list)
	require.Equal(t, StatusCancelled, f.storedStatus(t, "crew_join_requests", r.ID))
}

func TestInvites(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner, admin, friend, stranger := f.woman(t, "Owner"), f.woman(t, "Admin"), f.woman(t, "Friend"), f.woman(t, "Stranger")
	in := depInput(t, f, "kk-dec12")
	in.JoinPolicy = PolicyInviteOnly
	crew := f.create(t, owner, in).Crew.ID
	f.join(t, crew, admin, RoleAdmin)
	f.connect(t, owner, friend)

	_, _, err := f.svc.Invite(ctx, owner, crew, stranger)
	requireCode(t, err, apperrors.CodeForbidden, "only connections can be invited")
	_, _, err = f.svc.Invite(ctx, admin, crew, friend)
	requireCode(t, err, apperrors.CodeForbidden, "the admin is not connected to the friend")

	inv, created, err := f.svc.Invite(ctx, owner, crew, friend)
	require.NoError(t, err)
	require.True(t, created)
	again, created, err := f.svc.Invite(ctx, owner, crew, friend)
	require.NoError(t, err)
	require.False(t, created)
	require.Equal(t, inv.ID, again.ID)

	page, err := f.svc.Invites(ctx, friend, 0, "")
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	require.Equal(t, crew, page.Items[0].Crew.Crew.ID)
	require.Equal(t, owner, page.Items[0].Inviter.UserID)
	v, err := f.svc.Get(ctx, friend, crew)
	require.NoError(t, err, "an invitee can open an invite-only crew")
	require.Nil(t, v.Members)

	_, err = f.svc.AcceptInvite(ctx, stranger, inv.ID)
	requireCode(t, err, apperrors.CodeNotFound, "only the invitee can answer")
	v, err = f.svc.AcceptInvite(ctx, friend, inv.ID)
	require.NoError(t, err)
	require.Equal(t, RoleMember, v.MyRole)
	require.Len(t, v.Members, 3)
	require.Equal(t, StatusAccepted, f.storedStatus(t, "crew_invites", inv.ID))
	_, err = f.svc.AcceptInvite(ctx, friend, inv.ID)
	requireCode(t, err, apperrors.CodeConflict)

	other := f.woman(t, "Other")
	f.connect(t, owner, other)
	declined, _, err := f.svc.Invite(ctx, owner, crew, other)
	require.NoError(t, err)
	require.NoError(t, f.svc.DeclineInvite(ctx, other, declined.ID))
	require.NoError(t, f.svc.DeclineInvite(ctx, other, declined.ID))
	page, err = f.svc.Invites(ctx, other, 0, "")
	require.NoError(t, err)
	require.Empty(t, page.Items)

	_, _, err = f.svc.Invite(ctx, owner, crew, friend)
	requireCode(t, err, apperrors.CodeConflict, "already a member")
}

func TestInviteRules(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner, admin, removed, man := f.woman(t, "Owner"), f.woman(t, "Admin"), f.woman(t, "Rina"), f.man(t, "Ravi")
	in := depInput(t, f, "kk-dec12")
	in.Capacity, in.WomenOnly = 3, true
	crew := f.create(t, owner, in).Crew.ID
	f.join(t, crew, admin, RoleAdmin)
	f.join(t, crew, removed, RoleMember)
	require.NoError(t, f.svc.Remove(ctx, owner, crew, removed))
	for _, u := range []uuid.UUID{removed, man} {
		f.connect(t, owner, u)
		f.connect(t, admin, u)
	}

	_, _, err := f.svc.Invite(ctx, owner, crew, man)
	requireCode(t, err, apperrors.CodeForbidden)
	require.Equal(t, ReasonWomenOnly, reasonOf(err), "invitees must be eligible")

	_, _, err = f.svc.Invite(ctx, admin, crew, removed)
	requireCode(t, err, apperrors.CodeForbidden)
	require.Equal(t, ReasonRemoved, reasonOf(err), "admins cannot re-invite a removed member")
	_, _, err = f.svc.RequestJoin(ctx, removed, crew, nil)
	requireCode(t, err, apperrors.CodeForbidden, "removal is sticky")
	inv, _, err := f.svc.Invite(ctx, owner, crew, removed)
	require.NoError(t, err, "the owner may re-invite a removed member")

	filler := f.woman(t, "Filler")
	f.join(t, crew, filler, RoleMember)
	_, err = f.svc.AcceptInvite(ctx, removed, inv.ID)
	requireCode(t, err, apperrors.CodeConflict, "accepting into a full crew")
	f.leave(t, crew, filler, exitLeft)
	v, err := f.svc.AcceptInvite(ctx, removed, inv.ID)
	require.NoError(t, err)
	require.Equal(t, RoleMember, v.MyRole)

	f.clk.Advance(inviteTTL)
	late, _, err := f.svc.Invite(ctx, owner, f.create(t, owner, monthInput(f, "2027-01")).Crew.ID, man)
	require.NoError(t, err)
	f.clk.Advance(inviteTTL)
	_, err = f.svc.AcceptInvite(ctx, man, late.ID)
	requireCode(t, err, apperrors.CodeConflict, "invites expire after 14 days")
}

func TestRolesAndTransfer(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner, admin, admin2, member := f.woman(t, "Owner"), f.woman(t, "Admin"), f.woman(t, "Admin2"), f.woman(t, "Member")
	crew := f.create(t, owner, depInput(t, f, "kk-dec12")).Crew.ID
	f.join(t, crew, admin, RoleMember)
	f.join(t, crew, admin2, RoleAdmin)
	f.join(t, crew, member, RoleMember)

	v, err := f.svc.SetRole(ctx, owner, crew, admin, RoleAdmin)
	require.NoError(t, err)
	require.Equal(t, RoleAdmin, f.role(t, crew, admin))
	require.Len(t, v.Members, 4)
	_, err = f.svc.SetRole(ctx, admin, crew, member, RoleAdmin)
	requireCode(t, err, apperrors.CodeForbidden, "only the owner changes roles")
	_, err = f.svc.SetRole(ctx, owner, crew, member, RoleOwner)
	requireCode(t, err, apperrors.CodeInvalid)
	_, err = f.svc.SetRole(ctx, owner, crew, f.woman(t, "Nobody"), RoleAdmin)
	requireCode(t, err, apperrors.CodeNotFound)

	requireCode(t, f.svc.Remove(ctx, admin, crew, admin2), apperrors.CodeForbidden, "an admin cannot remove an admin")
	requireCode(t, f.svc.Remove(ctx, admin, crew, owner), apperrors.CodeForbidden)
	requireCode(t, f.svc.Remove(ctx, member, crew, admin), apperrors.CodeForbidden)

	_, err = f.svc.Transfer(ctx, owner, crew, f.woman(t, "Outsider"))
	requireCode(t, err, apperrors.CodeInvalid)
	require.Contains(t, apperrors.Details(err), "user_id")
	_, err = f.svc.Transfer(ctx, admin, crew, member)
	requireCode(t, err, apperrors.CodeForbidden)
	v, err = f.svc.Transfer(ctx, owner, crew, member)
	require.NoError(t, err)
	require.Equal(t, RoleAdmin, v.MyRole, "the previous owner becomes an admin")
	require.Equal(t, member, v.Owner.UserID)
}

func TestLeaveWithSuccession(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner, m1, adminID, m2 := f.woman(t, "Owner"), f.woman(t, "M1"), f.woman(t, "Admin"), f.woman(t, "M2")
	crew := f.create(t, owner, depInput(t, f, "kk-dec12")).Crew.ID
	f.join(t, crew, m1, RoleMember)
	f.join(t, crew, adminID, RoleAdmin)
	f.join(t, crew, m2, RoleMember)

	require.NoError(t, f.svc.Leave(ctx, owner, crew))
	require.Equal(t, RoleOwner, f.role(t, crew, adminID), "the admin succeeds even though M1 joined earlier")
	require.Empty(t, f.role(t, crew, owner))

	require.NoError(t, f.svc.Leave(ctx, adminID, crew))
	require.Equal(t, RoleOwner, f.role(t, crew, m1), "without admins the oldest member succeeds")
	require.NoError(t, f.svc.Leave(ctx, m2, crew))
	require.Equal(t, RoleOwner, f.role(t, crew, m1))
	requireCode(t, f.svc.Leave(ctx, m2, crew), apperrors.CodeNotFound, "former members have nothing to leave")

	require.NoError(t, f.svc.Leave(ctx, m1, crew))
	c, err := f.svc.repo.crew(ctx, crew)
	require.NoError(t, err)
	require.Equal(t, StatusDisbanded, c.StoredStatus, "the last member leaving disbands the crew")

	_, _, err = f.svc.RequestJoin(ctx, f.woman(t, "Late"), crew, nil)
	requireCode(t, err, apperrors.CodeNotFound)
}

func TestConcurrentLastLeaves(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for round := range 5 {
		owner, member := f.woman(t, "Owner"), f.woman(t, "Member")
		crew := f.create(t, owner, monthInput(f, "2026-12")).Crew.ID
		f.join(t, crew, member, RoleMember)
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for i, u := range []uuid.UUID{owner, member} {
			wg.Go(func() { errs[i] = f.svc.Leave(ctx, u, crew) })
		}
		wg.Wait()
		require.NoError(t, errs[0])
		require.NoError(t, errs[1])
		c, err := f.svc.repo.crew(ctx, crew)
		require.NoError(t, err)
		require.Equal(t, StatusDisbanded, c.StoredStatus, "round %d: the second leaver sees one member and disbands", round)
		var owners int
		require.NoError(t, f.db.Get(&owners, `SELECT count(*) FROM crew_members WHERE crew_id = $1 AND left_at IS NULL`, crew))
		require.Zero(t, owners)
	}
}

func TestRemoveMember(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner, admin, member := f.woman(t, "Owner"), f.woman(t, "Admin"), f.woman(t, "Member")
	crew := f.create(t, owner, depInput(t, f, "kk-dec12")).Crew.ID
	f.join(t, crew, admin, RoleAdmin)
	f.join(t, crew, member, RoleMember)

	require.NoError(t, f.svc.Remove(ctx, admin, crew, member))
	requireCode(t, f.svc.Remove(ctx, admin, crew, member), apperrors.CodeNotFound)
	requireCode(t, f.svc.Remove(ctx, owner, crew, owner), apperrors.CodeInvalid)
	_, _, err := f.svc.RequestJoin(ctx, member, crew, nil)
	requireCode(t, err, apperrors.CodeForbidden)
	require.Equal(t, ReasonRemoved, reasonOf(err), "a removed user cannot request again")

	require.NoError(t, f.svc.Remove(ctx, owner, crew, admin), "the owner removes admins")
	var exits []string
	require.NoError(t, f.db.Select(&exits, `SELECT exit_reason FROM crew_members WHERE crew_id = $1 AND left_at IS NOT NULL ORDER BY joined_at`, crew))
	require.Equal(t, []string{"removed", "removed"}, exits)

	_, err = f.db.Exec(`UPDATE crews SET status = 'archived' WHERE id = $1`, crew)
	require.NoError(t, err)
	requireCode(t, f.svc.Leave(ctx, owner, crew), apperrors.CodeConflict, "archived crews reject every change")
}
