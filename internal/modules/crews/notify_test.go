package crews

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/adi6859/travel-swipe-backend/internal/modules/notify"
	"github.com/adi6859/travel-swipe-backend/internal/modules/notify/notifytest"
)

func TestCrewNotifications(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	owner, admin, asker, guest, member := f.woman(t, "Asha"), f.woman(t, "Bela"), f.woman(t, "Chitra"), f.woman(t, "Diya"), f.woman(t, "Esha")
	crew := f.create(t, owner, depInput(t, f, "kk-dec12")).Crew.ID
	f.join(t, crew, admin, RoleAdmin)
	named := map[string]string{"crew_name": "Snow crew"}
	ev := func(typ string, actor uuid.UUID, recipients ...uuid.UUID) notifytest.Event {
		return notifytest.Event{Type: typ, Actor: actor, Recipients: recipients, Subject: crew, Data: named}
	}
	expect := func(msg string, want ...notifytest.Event) {
		t.Helper()
		got := notifytest.Events(t, f.db)
		if len(want) == 0 {
			require.Empty(t, got, msg)
			return
		}
		require.Equal(t, want, got, msg)
	}
	expect("creating a crew is silent")

	req := f.requestJoin(t, crew, asker)
	expect("staff hear about requests", ev(notify.TypeCrewJoinRequested, asker, owner, admin))
	_, err := f.svc.Approve(ctx, admin, crew, req.ID)
	require.NoError(t, err)
	expect("approval tells the requester and the owner",
		ev(notify.TypeCrewRequestApproved, admin, asker), ev(notify.TypeCrewMemberJoined, asker, owner))

	req = f.requestJoin(t, crew, member)
	expect("", ev(notify.TypeCrewJoinRequested, member, owner, admin))
	_, err = f.svc.Approve(ctx, owner, crew, req.ID)
	require.NoError(t, err)
	expect("an approving owner is not told someone joined", ev(notify.TypeCrewRequestApproved, owner, member))

	f.connect(t, admin, guest)
	inv, _, err := f.svc.Invite(ctx, admin, crew, guest)
	require.NoError(t, err)
	expect("", ev(notify.TypeCrewInviteReceived, admin, guest))
	_, err = f.svc.AcceptInvite(ctx, guest, inv.ID)
	require.NoError(t, err)
	expect("", ev(notify.TypeCrewMemberJoined, guest, owner))

	_, err = f.svc.SetRole(ctx, owner, crew, member, RoleAdmin)
	require.NoError(t, err)
	promoted := ev(notify.TypeCrewRoleChanged, owner, member)
	promoted.Data = map[string]string{"crew_name": "Snow crew", "role": RoleAdmin}
	expect("", promoted)
	_, err = f.svc.SetRole(ctx, owner, crew, member, RoleAdmin)
	require.NoError(t, err)
	expect("an unchanged role is silent")

	require.NoError(t, f.svc.Remove(ctx, admin, crew, guest))
	expect("", ev(notify.TypeCrewRemoved, admin, guest))

	_, err = f.svc.Transfer(ctx, owner, crew, admin)
	require.NoError(t, err)
	expect("", ev(notify.TypeCrewOwnershipTransferred, owner, admin))
	require.NoError(t, f.svc.Leave(ctx, admin, crew))
	expect("succession tells the new owner", ev(notify.TypeCrewOwnershipTransferred, admin, owner))

	declined := f.requestJoin(t, crew, f.woman(t, "Farah"))
	notifytest.Events(t, f.db)
	require.NoError(t, f.svc.Decline(ctx, owner, crew, declined.ID))
	require.NoError(t, f.svc.Leave(ctx, asker, crew))
	expect("declines and plain leaves are silent")

	require.NoError(t, f.svc.Disband(ctx, owner, crew))
	expect("disbanding tells every remaining member", ev(notify.TypeCrewDisbanded, owner, member))
}
