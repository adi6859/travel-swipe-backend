package social

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/adi6859/travel-swipe-backend/internal/modules/notify"
	"github.com/adi6859/travel-swipe-backend/internal/modules/notify/notifytest"
)

func TestSocialNotifications(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b, c := f.user(t, "Asha"), f.user(t, "Bela"), f.user(t, "Chitra")

	w := f.send(t, a, b).Wave
	require.Equal(t, []notifytest.Event{{Type: notify.TypeWaveReceived, Actor: a, Recipients: []uuid.UUID{b}, Subject: w.ID}},
		notifytest.Events(t, f.db))

	f.send(t, a, b)
	require.Empty(t, notifytest.Events(t, f.db), "a repeat wave does not notify again")

	require.Equal(t, StatusMatched, f.send(t, b, a).Status)
	require.Equal(t, []notifytest.Event{{Type: notify.TypeConnectionCreated, Actor: b, Recipients: []uuid.UUID{a}, Subject: b}},
		notifytest.Events(t, f.db), "the mutual wave tells the first waver")

	w = f.send(t, c, a).Wave
	notifytest.Events(t, f.db)
	_, err := f.svc.Accept(ctx, a, w.ID)
	require.NoError(t, err)
	require.Equal(t, []notifytest.Event{{Type: notify.TypeConnectionCreated, Actor: a, Recipients: []uuid.UUID{c}, Subject: a}},
		notifytest.Events(t, f.db))

	d := f.user(t, "Diya")
	w = f.send(t, d, a).Wave
	notifytest.Events(t, f.db)
	require.NoError(t, f.svc.Decline(ctx, a, w.ID))
	require.NoError(t, f.svc.Cancel(ctx, d, w.ID))
	require.Empty(t, notifytest.Events(t, f.db), "declines and cancels are silent")
}
