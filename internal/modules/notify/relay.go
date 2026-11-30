package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/jmoiron/sqlx"

	"github.com/adi6859/travel-swipe-backend/internal/modules/safety"
	"github.com/adi6859/travel-swipe-backend/internal/platform/database"
	"github.com/adi6859/travel-swipe-backend/pkg/clock"
	"github.com/adi6859/travel-swipe-backend/pkg/require"
)

// Relay turns outbox events into notifications. Every API instance runs one;
// rows are claimed with SKIP LOCKED, so instances share the work and each
// event is handled by one of them at a time.
type Relay struct {
	db    *sqlx.DB
	tx    database.TxRunner
	clock clock.Clock
	log   *slog.Logger
}

func NewRelay(db *sqlx.DB, tx database.TxRunner, clk clock.Clock, log *slog.Logger) *Relay {
	require.AllNotNil("notify relay", map[string]any{"db": db, "tx": tx, "clock": clk, "log": log})
	return &Relay{db: db, tx: tx, clock: clk, log: log}
}

// Run processes events until ctx is cancelled: on every NOTIFY wake-up and
// at least every pollEvery, so nothing waits on a lost wake-up. It holds one
// pooled connection for LISTEN.
func (r *Relay) Run(ctx context.Context, pollEvery time.Duration) {
	wake := make(chan struct{}, 1)
	go r.listen(ctx, wake)
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
	backoff := time.Second
	for {
		if _, err := r.ProcessAvailable(ctx); err != nil && ctx.Err() == nil {
			r.log.WarnContext(ctx, "notification relay failed", "error", err, "retry_in", backoff)
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			backoff = min(backoff*2, relayMaxBackoff)
			continue
		}
		backoff = time.Second
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-ticker.C:
		}
	}
}

// listen forwards outbox NOTIFY wake-ups to wake, reconnecting with backoff.
// It holds one pooled connection while listening.
func (r *Relay) listen(ctx context.Context, wake chan<- struct{}) {
	backoff := time.Second
	for ctx.Err() == nil {
		err := r.waitForNotifications(ctx, wake)
		if ctx.Err() != nil {
			return
		}
		r.log.WarnContext(ctx, "outbox listener restarting", "error", err, "retry_in", backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, relayMaxBackoff)
	}
}

func (r *Relay) waitForNotifications(ctx context.Context, wake chan<- struct{}) error {
	conn, err := r.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	return conn.Raw(func(driverConn any) error {
		pg := driverConn.(*stdlib.Conn).Conn()
		if _, err := pg.Exec(ctx, "LISTEN "+outboxChannel); err != nil {
			return err
		}
		// The connection returns to the pool afterwards; stop listening first.
		defer func() { _, _ = pg.Exec(context.Background(), "UNLISTEN *") }()
		for {
			if _, err := pg.WaitForNotification(ctx); err != nil {
				return err
			}
			select {
			case wake <- struct{}{}:
			default:
			}
		}
	})
}

// ProcessAvailable handles due events in batches until none are left and
// returns how many were handled.
func (r *Relay) ProcessAvailable(ctx context.Context) (int, error) {
	total := 0
	for {
		n, err := r.processBatch(ctx)
		total += n
		if err != nil || n < relayBatch {
			return total, err
		}
	}
}

// processBatch claims due events and handles each in a savepoint, so one
// failing event is retried later without holding back the others.
func (r *Relay) processBatch(ctx context.Context) (int, error) {
	n := 0
	err := r.tx.RunInTx(ctx, func(ctx context.Context) error {
		conn := database.Conn(ctx, r.db)
		now := r.clock.Now()
		rows := []outboxRow{}
		if err := conn.SelectContext(ctx, &rows, `
			SELECT id, event_id, type, actor_id, payload, created_at, attempts FROM outbox_events
			WHERE processed_at IS NULL AND failed_at IS NULL AND next_attempt_at <= $1
			ORDER BY id LIMIT $2 FOR UPDATE SKIP LOCKED`, now, relayBatch); err != nil {
			return err
		}
		n = len(rows)
		for _, row := range rows {
			if _, err := conn.ExecContext(ctx, `SAVEPOINT outbox_event`); err != nil {
				return err
			}
			if herr := r.handle(ctx, row); herr != nil {
				if _, err := conn.ExecContext(ctx, `ROLLBACK TO SAVEPOINT outbox_event`); err != nil {
					return err
				}
				if err := r.retryLater(ctx, row, now, herr); err != nil {
					return err
				}
				continue
			}
			if _, err := conn.ExecContext(ctx, `RELEASE SAVEPOINT outbox_event`); err != nil {
				return err
			}
			if _, err := conn.ExecContext(ctx, `UPDATE outbox_events SET processed_at = $2 WHERE id = $1`, row.ID, now); err != nil {
				return err
			}
		}
		return nil
	})
	return n, err
}

// retryLater backs off a failed event, giving up after maxEventAttempts.
func (r *Relay) retryLater(ctx context.Context, row outboxRow, now time.Time, cause error) error {
	attempts := row.Attempts + 1
	wait := min(time.Second<<attempts, maxEventRetryWait)
	var failedAt *time.Time
	if attempts >= maxEventAttempts {
		failedAt = &now
		r.log.ErrorContext(ctx, "outbox event abandoned", "event_id", row.EventID, "type", row.Type, "attempts", attempts, "error", cause)
	} else {
		r.log.WarnContext(ctx, "outbox event failed", "event_id", row.EventID, "type", row.Type, "attempts", attempts, "error", cause)
	}
	_, err := database.Conn(ctx, r.db).ExecContext(ctx, `
		UPDATE outbox_events SET attempts = $2, next_attempt_at = $3, failed_at = $4 WHERE id = $1`,
		row.ID, attempts, now.Add(wait), failedAt)
	return err
}

// handle creates one notification per recipient. Recipients that no longer
// exist, the actor, and anyone in a block relationship with the actor at
// this moment are skipped; replays insert nothing new.
func (r *Relay) handle(ctx context.Context, row outboxRow) error {
	category, ok := categories[row.Type]
	if !ok {
		r.log.WarnContext(ctx, "outbox event of unknown type skipped", "event_id", row.EventID, "type", row.Type)
		return nil
	}
	var p payload
	if err := json.Unmarshal(row.Payload, &p); err != nil {
		return fmt.Errorf("decode payload: %w", err)
	}
	if p.Data == nil {
		p.Data = map[string]string{}
	}
	data, err := json.Marshal(p.Data)
	if err != nil {
		return err
	}
	conn := database.Conn(ctx, r.db)
	for _, recipient := range p.Recipients {
		if _, err := conn.ExecContext(ctx, `
			INSERT INTO notifications (id, event_id, recipient_id, actor_id, type, category, subject_type, subject_id, data, created_at)
			SELECT $1, $2, u.id, $4, $5, $6, $7, $8, $9, $10
			FROM users u
			WHERE u.id = $3 AND u.deleted_at IS NULL
			  AND ($4::uuid IS NULL OR (u.id <> $4 AND `+safety.NotBlockedSQL("$4::uuid", "u.id")+`))
			ON CONFLICT (event_id, recipient_id) DO NOTHING`,
			uuid.Must(uuid.NewV7()), row.EventID, recipient, row.ActorID, row.Type, category,
			p.Subject.Type, p.Subject.ID, data, row.CreatedAt); err != nil {
			return err
		}
	}
	return nil
}
