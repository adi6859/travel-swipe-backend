package notify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"

	"github.com/adi6859/travel-swipe-backend/internal/platform/database"
	"github.com/adi6859/travel-swipe-backend/internal/platform/database/dbtest"
	"github.com/adi6859/travel-swipe-backend/internal/testutil/tripfixture"
	"github.com/adi6859/travel-swipe-backend/pkg/clock"
)

type fixture struct {
	db    *sqlx.DB
	tx    *database.TxManager
	clk   *clock.MockClock
	relay *Relay
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db := dbtest.Open(t)
	clk := &clock.MockClock{Current: tripfixture.Now}
	tx := database.NewTxManager(db)
	return &fixture{db: db, tx: tx, clk: clk, relay: NewRelay(db, tx, clk, slog.New(slog.NewJSONHandler(io.Discard, nil)))}
}

func (f *fixture) user(t *testing.T, name string) uuid.UUID {
	return tripfixture.User(t, f.db, tripfixture.Person{Name: name, DOB: "1996-06-15", Gender: "female"})
}

func (f *fixture) wave(actor uuid.UUID, recipients ...uuid.UUID) Event {
	return Event{Type: TypeWaveReceived, ActorID: actor, Recipients: recipients,
		Subject: Subject{Type: SubjectWave, ID: uuid.Must(uuid.NewV7())}, At: f.clk.Now()}
}

func (f *fixture) append(t *testing.T, ev Event) {
	t.Helper()
	require.NoError(t, f.tx.RunInTx(context.Background(), func(ctx context.Context) error {
		return Append(ctx, f.db, ev)
	}))
}

func (f *fixture) process(t *testing.T) int {
	t.Helper()
	n, err := f.relay.ProcessAvailable(context.Background())
	require.NoError(t, err)
	return n
}

func (f *fixture) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, f.db.Get(&n, query, args...))
	return n
}

func (f *fixture) inbox(t *testing.T, user uuid.UUID) int {
	return f.count(t, `SELECT count(*) FROM notifications WHERE recipient_id = $1`, user)
}

func TestAppendRequiresTransactionAndKnownType(t *testing.T) {
	f := newFixture(t)
	a, b := f.user(t, "Asha"), f.user(t, "Bela")
	require.ErrorIs(t, Append(context.Background(), f.db, f.wave(a, b)), errNoTx)

	ev := f.wave(a, b)
	ev.Type = "made_up"
	err := f.tx.RunInTx(context.Background(), func(ctx context.Context) error { return Append(ctx, f.db, ev) })
	require.ErrorIs(t, err, errUnknownType)
}

func TestAppendCommitsWithTheAction(t *testing.T) {
	f := newFixture(t)
	a, b := f.user(t, "Asha"), f.user(t, "Bela")
	boom := errors.New("action failed")
	err := f.tx.RunInTx(context.Background(), func(ctx context.Context) error {
		require.NoError(t, Append(ctx, f.db, f.wave(a, b)))
		return boom
	})
	require.ErrorIs(t, err, boom)
	require.Zero(t, f.count(t, `SELECT count(*) FROM outbox_events`), "a failed action leaves no event")

	f.append(t, f.wave(a, a))
	require.Zero(t, f.count(t, `SELECT count(*) FROM outbox_events`), "self-only events are dropped")

	ev := f.wave(a, b, b, a)
	f.append(t, ev)
	var raw []byte
	require.NoError(t, f.db.Get(&raw, `SELECT payload FROM outbox_events`))
	var p payload
	require.NoError(t, json.Unmarshal(raw, &p))
	require.Equal(t, payload{Recipients: []uuid.UUID{b}, Subject: ev.Subject}, p, "recipients are deduplicated and exclude the actor")
}

func TestRelayCreatesOneNotificationPerRecipient(t *testing.T) {
	f := newFixture(t)
	a, b, c := f.user(t, "Asha"), f.user(t, "Bela"), f.user(t, "Chitra")
	ev := Event{Type: TypeCrewDisbanded, ActorID: a, Recipients: []uuid.UUID{b, c},
		Subject: Subject{Type: SubjectCrew, ID: uuid.Must(uuid.NewV7())}, Data: map[string]string{"crew_name": "Snow crew"}, At: f.clk.Now()}
	f.append(t, ev)
	f.clk.Advance(time.Minute)
	require.Equal(t, 1, f.process(t))

	var n Notification
	require.NoError(t, f.db.Get(&n, `SELECT `+notificationColumns+` FROM notifications n WHERE recipient_id = $1`, b))
	require.Equal(t, CategoryCrews, n.Category)
	require.Equal(t, a, *n.ActorID)
	require.Equal(t, ev.Subject, Subject{Type: n.SubjectType, ID: n.SubjectID})
	require.JSONEq(t, `{"crew_name":"Snow crew"}`, string(n.Data))
	require.True(t, n.CreatedAt.Equal(ev.At), "notifications carry the action time, not the relay time")
	require.Equal(t, 1, f.inbox(t, c))
	require.Zero(t, f.inbox(t, a))
	require.Zero(t, f.process(t), "processed events are not claimed again")

	// A relay that crashed after inserting but before marking the event
	// processed replays it without duplicating anything.
	_, err := f.db.Exec(`UPDATE outbox_events SET processed_at = NULL`)
	require.NoError(t, err)
	require.Equal(t, 1, f.process(t))
	require.Equal(t, 1, f.inbox(t, b))
	require.Equal(t, 1, f.inbox(t, c))
}

func TestRelaySkipsBlockedAndDeletedRecipients(t *testing.T) {
	f := newFixture(t)
	a, blocker, blocked, gone, ok := f.user(t, "Asha"), f.user(t, "Bela"), f.user(t, "Chitra"), f.user(t, "Diya"), f.user(t, "Esha")
	f.append(t, Event{Type: TypeCrewDisbanded, ActorID: a, Recipients: []uuid.UUID{blocker, blocked, gone, ok, uuid.Must(uuid.NewV7())},
		Subject: Subject{Type: SubjectCrew, ID: uuid.Must(uuid.NewV7())}, At: f.clk.Now()})
	_, err := f.db.Exec(`INSERT INTO user_blocks (blocker_id, blocked_id, created_at) VALUES ($1, $2, $4), ($2, $3, $4)`,
		blocker, a, blocked, f.clk.Now())
	require.NoError(t, err)
	_, err = f.db.Exec(`UPDATE users SET deleted_at = $2 WHERE id = $1`, gone, f.clk.Now())
	require.NoError(t, err)

	require.Equal(t, 1, f.process(t))
	require.Zero(t, f.inbox(t, blocker), "recipient blocked the actor")
	require.Zero(t, f.inbox(t, blocked), "actor blocked the recipient")
	require.Zero(t, f.inbox(t, gone))
	require.Equal(t, 1, f.inbox(t, ok))
}

func TestConcurrentRelaysHandleEachEventOnce(t *testing.T) {
	f := newFixture(t)
	a := f.user(t, "Asha")
	recipients := []uuid.UUID{f.user(t, "Bela"), f.user(t, "Chitra"), f.user(t, "Diya")}
	const events = 250
	for range events {
		f.append(t, f.wave(a, recipients...))
	}
	var wg sync.WaitGroup
	handled := make([]int, 4)
	for i := range handled {
		relay := NewRelay(f.db, f.tx, f.clk, f.relay.log)
		wg.Go(func() {
			n, err := relay.ProcessAvailable(context.Background())
			require.NoError(t, err)
			handled[i] = n
		})
	}
	wg.Wait()
	total := 0
	for _, n := range handled {
		total += n
	}
	require.Equal(t, events, total, "every event is claimed by exactly one relay")
	require.Equal(t, events*len(recipients), f.count(t, `SELECT count(*) FROM notifications`))
	require.Zero(t, f.count(t, `SELECT count(*) FROM outbox_events WHERE processed_at IS NULL`))
}

func TestFailingEventDoesNotBlockOthers(t *testing.T) {
	f := newFixture(t)
	a, b := f.user(t, "Asha"), f.user(t, "Bela")
	now := f.clk.Now()
	_, err := f.db.Exec(`INSERT INTO outbox_events (event_id, type, actor_id, payload, created_at, next_attempt_at)
		VALUES ($1, $2, $3, '{"recipients": "not-a-list"}', $4, $4), ($5, 'retired_type', $3, '{}', $4, $4)`,
		uuid.Must(uuid.NewV7()), TypeWaveReceived, a, now, uuid.Must(uuid.NewV7()))
	require.NoError(t, err)
	f.append(t, f.wave(a, b))

	require.Equal(t, 3, f.process(t))
	require.Equal(t, 1, f.inbox(t, b), "a later event is processed despite the failing one")
	require.Equal(t, 1, f.count(t, `SELECT count(*) FROM outbox_events WHERE type = 'retired_type' AND processed_at IS NOT NULL`),
		"unknown types are skipped, not retried")

	var poison struct {
		Attempts    int        `db:"attempts"`
		NextAttempt time.Time  `db:"next_attempt_at"`
		ProcessedAt *time.Time `db:"processed_at"`
		FailedAt    *time.Time `db:"failed_at"`
	}
	load := func() {
		require.NoError(t, f.db.Get(&poison, `SELECT attempts, next_attempt_at, processed_at, failed_at FROM outbox_events WHERE payload->>'recipients' = 'not-a-list'`))
	}
	load()
	require.Equal(t, 1, poison.Attempts)
	require.True(t, poison.NextAttempt.After(now))
	require.Nil(t, poison.ProcessedAt)
	require.Zero(t, f.process(t), "the failed event waits for its backoff")

	_, err = f.db.Exec(`UPDATE outbox_events SET attempts = $1, next_attempt_at = $2 WHERE payload->>'recipients' = 'not-a-list'`, maxEventAttempts-1, now)
	require.NoError(t, err)
	require.Equal(t, 1, f.process(t))
	load()
	require.NotNil(t, poison.FailedAt, "an event is abandoned after the attempt limit")
	f.clk.Advance(24 * time.Hour)
	require.Zero(t, f.process(t), "abandoned events are never claimed again")
}

func TestRunWakesOnNotify(t *testing.T) {
	f := newFixture(t)
	a, b := f.user(t, "Asha"), f.user(t, "Bela")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.relay.Run(ctx, time.Hour)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	// The poll interval is an hour, so only a NOTIFY can trigger processing.
	// Events keep arriving until the listener is up and handles one.
	require.Eventually(t, func() bool {
		f.append(t, f.wave(a, b))
		return f.inbox(t, b) > 0
	}, 10*time.Second, 100*time.Millisecond)
}
