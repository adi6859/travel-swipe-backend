package social

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"

	"github.com/adi6859/travel-swipe-backend/internal/modules/catalog"
	"github.com/adi6859/travel-swipe-backend/internal/modules/matching"
	"github.com/adi6859/travel-swipe-backend/internal/modules/safety"
	"github.com/adi6859/travel-swipe-backend/internal/modules/travelprofile"
	"github.com/adi6859/travel-swipe-backend/internal/platform/database"
	"github.com/adi6859/travel-swipe-backend/internal/platform/database/dbtest"
	"github.com/adi6859/travel-swipe-backend/internal/testutil/tripfixture"
	"github.com/adi6859/travel-swipe-backend/pkg/clock"
	apperrors "github.com/adi6859/travel-swipe-backend/pkg/errors"
)

type fixture struct {
	svc    *Service
	safety *safety.Service
	db     *sqlx.DB
	clk    *clock.MockClock
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db := dbtest.Open(t)
	clk := &clock.MockClock{Current: tripfixture.Now}
	tripfixture.Seed(t, db, clk)
	txm := database.NewTxManager(db)
	svc := NewService(NewRepository(db), catalog.NewRepository(db), matching.NewRepository(db), txm, clk)
	revoker := safety.RevokerFunc(func(context.Context, uuid.UUID, time.Time) (int, error) { return 0, nil })
	return &fixture{svc: svc, safety: safety.NewService(safety.NewRepository(db), revoker, svc, txm, clk), db: db, clk: clk}
}

var hiker = travelprofile.Profile{Interests: []string{"trekking", "mountains"}, Languages: []string{"en"}}

func (f *fixture) user(t *testing.T, name string) uuid.UUID {
	t.Helper()
	id := tripfixture.User(t, f.db, tripfixture.Person{Name: name, DOB: "1996-06-15", Gender: "female"})
	tp := hiker
	tp.UserID = id
	require.NoError(t, travelprofile.NewRepository(f.db).Save(context.Background(), tp, f.clk.Now()))
	return id
}

func (f *fixture) send(t *testing.T, from, to uuid.UUID) SendResult {
	t.Helper()
	res, err := f.svc.Send(context.Background(), from, to, nil, nil)
	require.NoError(t, err)
	return res
}

func (f *fixture) waves(t *testing.T, caller uuid.UUID, kind string) []ListedWave {
	t.Helper()
	page, err := f.svc.Waves(context.Background(), caller, kind, 50, "")
	require.NoError(t, err)
	return page.Items
}

func (f *fixture) status(t *testing.T, id uuid.UUID) string {
	t.Helper()
	var s string
	require.NoError(t, f.db.Get(&s, `SELECT status FROM waves WHERE id = $1`, id))
	return s
}

func (f *fixture) connected(t *testing.T, a, b uuid.UUID) bool {
	t.Helper()
	ok, err := f.svc.repo.connected(context.Background(), a, b)
	require.NoError(t, err)
	return ok
}

func code(err error) apperrors.Code { return apperrors.CodeOf(err) }

func strp(s string) *string { return &s }

func TestSendWaveValidationAndRepeat(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.user(t, "Asha"), f.user(t, "Bela")
	kk := tripfixture.Trip(t, f.db, "kk")

	res, err := f.svc.Send(ctx, a, b, &kk, strp("Kedarkantha in December?"))
	require.NoError(t, err)
	require.True(t, res.Created)
	require.Equal(t, StatusPending, res.Status)
	require.True(t, res.Wave.ExpiresAt.Equal(f.clk.Now().Add(14*24*time.Hour)))
	require.Equal(t, kk, *res.Wave.TripID)

	again, err := f.svc.Send(ctx, a, b, nil, nil)
	require.NoError(t, err)
	require.False(t, again.Created)
	require.Equal(t, res.Wave.ID, again.Wave.ID, "repeat returns the pending wave")

	_, err = f.svc.Send(ctx, a, a, nil, nil)
	require.Equal(t, apperrors.CodeInvalid, code(err))
	_, err = f.svc.Send(ctx, a, uuid.Must(uuid.NewV7()), nil, nil)
	require.Equal(t, apperrors.CodeNotFound, code(err))
	_, err = f.svc.Send(ctx, a, f.user(t, "Chitra"), nil, strp(strings.Repeat("x", 141)))
	require.Equal(t, apperrors.CodeInvalid, code(err))
	unknownTrip := uuid.Must(uuid.NewV7())
	_, err = f.svc.Send(ctx, a, f.user(t, "Diya"), &unknownTrip, nil)
	require.Equal(t, apperrors.CodeInvalid, code(err))
	require.Equal(t, map[string]string{"trip_id": "is not a published trip"}, apperrors.Details(err))

	suspended := f.user(t, "Esha")
	_, err = f.db.Exec(`UPDATE users SET status = 'suspended' WHERE id = $1`, suspended)
	require.NoError(t, err)
	_, err = f.svc.Send(ctx, a, suspended, nil, nil)
	require.Equal(t, apperrors.CodeNotFound, code(err))
}

func TestWaveBackCreatesConnection(t *testing.T) {
	f := newFixture(t)
	a, b := f.user(t, "Asha"), f.user(t, "Bela")
	kk := tripfixture.Trip(t, f.db, "kk")

	first, err := f.svc.Send(context.Background(), a, b, &kk, nil)
	require.NoError(t, err)
	f.clk.Advance(time.Hour)
	back := f.send(t, b, a)
	require.Equal(t, StatusMatched, back.Status)
	require.False(t, back.Created)
	require.Equal(t, first.Wave.ID, back.Wave.ID)
	require.Equal(t, a, back.Connection.UserID)
	require.Equal(t, kk, *back.Connection.TripID, "the connection keeps the wave's trip")
	require.NotNil(t, back.Compatibility)
	require.Contains(t, back.Compatibility.SharedInterests, "trekking")
	require.Equal(t, StatusMatched, f.status(t, first.Wave.ID))
	require.True(t, f.connected(t, a, b))

	_, err = f.svc.Send(context.Background(), a, b, nil, nil)
	require.Equal(t, apperrors.CodeConflict, code(err), "already connected")
}

func TestConcurrentOppositeWavesMakeOneConnection(t *testing.T) {
	f := newFixture(t)
	a, b := f.user(t, "Asha"), f.user(t, "Bela")

	var wg sync.WaitGroup
	results := make([]SendResult, 2)
	errs := make([]error, 2)
	for i, pair := range [][2]uuid.UUID{{a, b}, {b, a}} {
		wg.Add(1)
		go func(i int, from, to uuid.UUID) {
			defer wg.Done()
			results[i], errs[i] = f.svc.Send(context.Background(), from, to, nil, nil)
		}(i, pair[0], pair[1])
	}
	wg.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	statuses := []string{results[0].Status, results[1].Status}
	require.ElementsMatch(t, []string{StatusPending, StatusMatched}, statuses)

	var waves, pending, conns int
	require.NoError(t, f.db.Get(&waves, `SELECT count(*) FROM waves`))
	require.NoError(t, f.db.Get(&pending, `SELECT count(*) FROM waves WHERE status = 'pending'`))
	require.NoError(t, f.db.Get(&conns, `SELECT count(*) FROM connections`))
	require.Equal(t, 1, waves, "the second wave completes the first instead of being stored")
	require.Zero(t, pending)
	require.Equal(t, 1, conns)
}

func TestDeclineIsNeverRevealed(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.user(t, "Asha"), f.user(t, "Bela")

	w := f.send(t, a, b).Wave
	f.clk.Advance(24 * time.Hour)
	require.NoError(t, f.svc.Decline(ctx, b, w.ID))
	require.NoError(t, f.svc.Decline(ctx, b, w.ID), "declining twice is fine")
	require.Equal(t, StatusDeclined, f.status(t, w.ID))

	require.Empty(t, f.waves(t, b, ListReceived), "declined waves leave the inbox")
	sent := f.waves(t, a, ListSent)
	require.Len(t, sent, 1)
	require.Equal(t, StatusPending, sent[0].Status, "the sender still sees pending")
	rel, err := f.svc.Relation(ctx, a, b)
	require.NoError(t, err)
	require.Equal(t, matching.ConnectionWaveSent, rel.ConnectionStatus)

	f.clk.Advance(9 * 24 * time.Hour)
	again, err := f.svc.Send(ctx, a, b, nil, nil)
	require.NoError(t, err, "re-waving while the declined wave is live looks like a pending repeat")
	require.False(t, again.Created)
	require.Equal(t, w.ID, again.Wave.ID)
	pending, err := f.svc.repo.countPendingSent(ctx, a, f.clk.Now())
	require.NoError(t, err)
	require.Equal(t, 1, pending, "declined waves count toward the pending cap")

	f.clk.Current = w.ExpiresAt.Add(time.Second)
	require.Equal(t, StatusExpired, f.waves(t, a, ListSent)[0].Status)
	_, err = f.svc.Send(ctx, a, b, nil, nil)
	require.Equal(t, apperrors.CodeTooManyRequests, code(err), "cooldown after expiry")

	f.clk.Current = w.ExpiresAt.Add(30*24*time.Hour + time.Second)
	res, err := f.svc.Send(ctx, a, b, nil, nil)
	require.NoError(t, err)
	require.True(t, res.Created)
}

func TestIgnoredWaveHasTheSameCooldown(t *testing.T) {
	f := newFixture(t)
	a, b := f.user(t, "Asha"), f.user(t, "Bela")
	w := f.send(t, a, b).Wave

	f.clk.Current = w.ExpiresAt.Add(10 * 24 * time.Hour)
	_, err := f.svc.Send(context.Background(), a, b, nil, nil)
	require.Equal(t, apperrors.CodeTooManyRequests, code(err))
	require.Equal(t, StatusExpired, f.waves(t, a, ListSent)[0].Status)
}

func TestWaveBackOverDeclinedWaveMatches(t *testing.T) {
	f := newFixture(t)
	a, b := f.user(t, "Asha"), f.user(t, "Bela")
	w := f.send(t, a, b).Wave
	require.NoError(t, f.svc.Decline(context.Background(), b, w.ID))

	res := f.send(t, b, a)
	require.Equal(t, StatusMatched, res.Status, "A still sees the wave as pending, so it completes")
	require.True(t, f.connected(t, a, b))
}

func TestCancelWave(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.user(t, "Asha"), f.user(t, "Bela")
	w := f.send(t, a, b).Wave

	require.Equal(t, apperrors.CodeNotFound, code(f.svc.Cancel(ctx, b, w.ID)), "only the sender cancels")
	require.NoError(t, f.svc.Cancel(ctx, a, w.ID))
	require.Equal(t, StatusCancelled, f.status(t, w.ID))
	require.Empty(t, f.waves(t, b, ListReceived))
	require.Equal(t, StatusCancelled, f.waves(t, a, ListSent)[0].Status)
	require.NoError(t, f.svc.Cancel(ctx, a, w.ID), "cancelling again changes nothing")

	again := f.send(t, a, b)
	require.True(t, again.Created, "no cooldown after cancelling")
	require.NotEqual(t, w.ID, again.Wave.ID)
	require.Equal(t, apperrors.CodeNotFound, code(f.svc.Cancel(ctx, a, uuid.Must(uuid.NewV7()))))
}

func TestWaveLimits(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.user(t, "Asha")

	t.Run("per recipient", func(t *testing.T) {
		b := f.user(t, "Bela")
		for i := 0; i < wavesPerRecipient; i++ {
			w := f.send(t, a, b).Wave
			require.NoError(t, f.svc.Cancel(ctx, a, w.ID))
		}
		_, err := f.svc.Send(ctx, a, b, nil, nil)
		require.Equal(t, apperrors.CodeTooManyRequests, code(err), "cancel-and-resend is bounded")
	})

	t.Run("daily and pending", func(t *testing.T) {
		f.clk.Advance(25 * time.Hour)
		others := make([]uuid.UUID, maxPendingSent+1)
		for i := range others {
			others[i] = tripfixture.User(t, f.db, tripfixture.Person{Name: "U", DOB: "1990-01-01"})
		}
		for i := 0; i < wavesPerDay; i++ {
			f.send(t, a, others[i])
		}
		_, err := f.svc.Send(ctx, a, others[wavesPerDay], nil, nil)
		require.Equal(t, apperrors.CodeTooManyRequests, code(err), "21st wave in 24 hours")

		sent := wavesPerDay
		for sent < maxPendingSent {
			f.clk.Advance(25 * time.Hour)
			for i := 0; i < wavesPerDay && sent < maxPendingSent; i++ {
				f.send(t, a, others[sent])
				sent++
			}
		}
		f.clk.Advance(25 * time.Hour)
		_, err = f.svc.Send(ctx, a, others[maxPendingSent], nil, nil)
		require.Equal(t, apperrors.CodeTooManyRequests, code(err), "51st pending wave")
	})
}

func TestAcceptAndDecline(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b, c := f.user(t, "Asha"), f.user(t, "Bela"), f.user(t, "Chitra")
	w := f.send(t, a, b).Wave

	_, err := f.svc.Accept(ctx, a, w.ID)
	require.Equal(t, apperrors.CodeNotFound, code(err), "the sender cannot accept")
	_, err = f.svc.Accept(ctx, c, w.ID)
	require.Equal(t, apperrors.CodeNotFound, code(err))
	require.Equal(t, apperrors.CodeNotFound, code(f.svc.Decline(ctx, c, w.ID)))

	conn, err := f.svc.Accept(ctx, b, w.ID)
	require.NoError(t, err)
	require.Equal(t, a, conn.UserID)
	require.True(t, f.connected(t, a, b))
	_, err = f.svc.Accept(ctx, b, w.ID)
	require.Equal(t, apperrors.CodeConflict, code(err))
	require.Equal(t, apperrors.CodeConflict, code(f.svc.Decline(ctx, b, w.ID)), "matched waves cannot be declined")

	expiring := f.send(t, c, b).Wave
	f.clk.Current = expiring.ExpiresAt
	_, err = f.svc.Accept(ctx, b, expiring.ID)
	require.Equal(t, apperrors.CodeConflict, code(err), "expired")

	d := f.user(t, "Diya")
	fromSuspended := f.send(t, d, b).Wave
	_, err = f.db.Exec(`UPDATE users SET status = 'suspended' WHERE id = $1`, d)
	require.NoError(t, err)
	_, err = f.svc.Accept(ctx, b, fromSuspended.ID)
	require.Equal(t, apperrors.CodeNotFound, code(err))
	require.Empty(t, f.waves(t, b, ListReceived), "waves from suspended users are hidden")
}

func TestConnectionCap(t *testing.T) {
	f := newFixture(t)
	a, b := f.user(t, "Asha"), f.user(t, "Bela")
	_, err := f.db.Exec(`
		WITH fillers AS (
		    INSERT INTO users (id, phone_e164, phone_verified_at)
		    SELECT gen_random_uuid(), '+9180' || lpad(i::text, 8, '0'), now() FROM generate_series(1, $2::int) i
		    RETURNING id
		)
		INSERT INTO connections (user_low, user_high, connected_at)
		SELECT LEAST($1::uuid, id), GREATEST($1::uuid, id), now() FROM fillers`, b, maxConnections)
	require.NoError(t, err)

	w := f.send(t, a, b).Wave
	_, err = f.svc.Accept(context.Background(), b, w.ID)
	require.Equal(t, apperrors.CodeConflict, code(err))
	require.Equal(t, StatusPending, f.status(t, w.ID), "the wave stays pending")
}

func TestConnectionsListSearchAndRemove(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.user(t, "Asha")
	riya, amit, riyaz := f.user(t, "Riya"), f.user(t, "Amit"), f.user(t, "RIYAZ")
	for _, other := range []uuid.UUID{riya, amit, riyaz} {
		f.send(t, other, a)
		f.send(t, a, other)
		f.clk.Advance(time.Minute)
	}

	page, err := f.svc.Connections(ctx, a, "", 50, "")
	require.NoError(t, err)
	ids := []uuid.UUID{}
	for _, it := range page.Items {
		ids = append(ids, it.UserID)
	}
	require.Equal(t, []uuid.UUID{riyaz, amit, riya}, ids, "newest first")

	first, err := f.svc.Connections(ctx, a, " riya ", 1, "")
	require.NoError(t, err)
	require.Len(t, first.Items, 1)
	require.Equal(t, riyaz, first.Items[0].UserID)
	second, err := f.svc.Connections(ctx, a, "RIYA", 1, first.NextCursor)
	require.NoError(t, err, "the cursor is bound to the normalised query")
	require.Equal(t, riya, second.Items[0].UserID)
	require.Empty(t, second.NextCursor)
	_, err = f.svc.Connections(ctx, a, "amit", 1, first.NextCursor)
	require.Equal(t, apperrors.CodeInvalid, code(err))
	_, err = f.svc.Connections(ctx, a, strings.Repeat("r", 101), 1, "")
	require.Equal(t, apperrors.CodeInvalid, code(err))
	pct, err := f.svc.Connections(ctx, a, "%", 50, "")
	require.NoError(t, err)
	require.Empty(t, pct.Items, "LIKE wildcards match literally")

	_, err = f.db.Exec(`UPDATE users SET status = 'suspended' WHERE id = $1`, riyaz)
	require.NoError(t, err)
	page, err = f.svc.Connections(ctx, a, "", 50, "")
	require.NoError(t, err)
	require.Len(t, page.Items, 2, "suspended connections are hidden")
	_, err = f.db.Exec(`UPDATE users SET status = 'active' WHERE id = $1`, riyaz)
	require.NoError(t, err)
	page, err = f.svc.Connections(ctx, a, "", 50, "")
	require.NoError(t, err)
	require.Len(t, page.Items, 3, "and reappear when unsuspended")

	require.NoError(t, f.svc.RemoveConnection(ctx, a, amit))
	require.NoError(t, f.svc.RemoveConnection(ctx, a, amit), "removing twice is fine")
	require.False(t, f.connected(t, a, amit))
	other, err := f.svc.Connections(ctx, amit, "", 50, "")
	require.NoError(t, err)
	require.Empty(t, other.Items, "removal ends it for both")
	require.True(t, f.send(t, amit, a).Created, "waving again needs no cooldown")
}

func TestRelationAndMutualConnections(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b, c, d := f.user(t, "Asha"), f.user(t, "Bela"), f.user(t, "Chitra"), f.user(t, "Diya")
	connect := func(x, y uuid.UUID) {
		f.send(t, x, y)
		f.send(t, y, x)
	}

	rel, err := f.svc.Relation(ctx, a, b)
	require.NoError(t, err)
	require.Equal(t, matching.Relation{ConnectionStatus: matching.ConnectionNone}, rel)

	f.send(t, a, b)
	rel, _ = f.svc.Relation(ctx, a, b)
	require.Equal(t, matching.ConnectionWaveSent, rel.ConnectionStatus)
	rel, _ = f.svc.Relation(ctx, b, a)
	require.Equal(t, matching.ConnectionWaveReceived, rel.ConnectionStatus)
	f.send(t, b, a)
	rel, _ = f.svc.Relation(ctx, a, b)
	require.Equal(t, matching.ConnectionConnected, rel.ConnectionStatus)

	for _, shared := range []uuid.UUID{c, d} {
		connect(a, shared)
		connect(b, shared)
	}
	rel, _ = f.svc.Relation(ctx, a, b)
	require.Equal(t, 2, rel.MutualConnections)

	// A raw block row (no hook) proves the count itself excludes blocked users.
	_, err = f.db.Exec(`INSERT INTO user_blocks (blocker_id, blocked_id, created_at) VALUES ($1, $2, now())`, a, d)
	require.NoError(t, err)
	rel, _ = f.svc.Relation(ctx, a, b)
	require.Equal(t, 1, rel.MutualConnections)
}

func TestBlockEndsWavesAndConnection(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b, c := f.user(t, "Asha"), f.user(t, "Bela"), f.user(t, "Chitra")

	w := f.send(t, a, b).Wave
	_, _, err := f.safety.Block(ctx, b, a, nil)
	require.NoError(t, err)
	require.Equal(t, StatusCancelled, f.status(t, w.ID))
	require.Empty(t, f.waves(t, a, ListSent))
	require.Empty(t, f.waves(t, b, ListReceived))

	f.send(t, a, c)
	f.send(t, c, a)
	_, _, err = f.safety.Block(ctx, a, c, nil)
	require.NoError(t, err)
	require.False(t, f.connected(t, a, c))
	require.NoError(t, f.safety.Unblock(ctx, a, c))
	require.False(t, f.connected(t, a, c), "unblocking restores nothing")

	_, err = f.svc.Send(ctx, c, a, nil, nil)
	require.NoError(t, err, "after unblocking they can wave again")
	_, _, err = f.safety.Block(ctx, a, c, nil)
	require.NoError(t, err)
	_, _, err = f.safety.Block(ctx, a, c, nil)
	require.NoError(t, err, "re-blocking re-applies cleanly")
	var pending int
	require.NoError(t, f.db.Get(&pending, `SELECT count(*) FROM waves WHERE status = 'pending'`))
	require.Zero(t, pending)
}

func TestSweepExpiresWavesOnce(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.user(t, "Asha"), f.user(t, "Bela")
	w := f.send(t, a, b).Wave
	f.clk.Current = w.ExpiresAt.Add(time.Minute)

	tx, err := f.db.Beginx()
	require.NoError(t, err)
	_, err = tx.Exec(`SELECT pg_advisory_xact_lock(hashtext($1))`, sweeperLockKey)
	require.NoError(t, err)
	n, err := f.svc.Sweep(ctx)
	require.NoError(t, err)
	require.Zero(t, n, "another instance holds the sweeper lock")
	require.NoError(t, tx.Rollback())

	n, err = f.svc.Sweep(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Equal(t, StatusExpired, f.status(t, w.ID))
	n, err = f.svc.Sweep(ctx)
	require.NoError(t, err)
	require.Zero(t, n)
}
