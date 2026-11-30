package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	"github.com/adi6859/travel-swipe-backend/internal/platform/database"
)

// Append records ev in the outbox using the transaction in ctx, so the event
// commits or rolls back with the action that produced it. It refuses to run
// outside a transaction. An event whose only recipient is the actor is
// dropped.
func Append(ctx context.Context, db *sqlx.DB, ev Event) error {
	if !database.InTx(ctx) {
		return errNoTx
	}
	if _, ok := categories[ev.Type]; !ok {
		return fmt.Errorf("%w %q", errUnknownType, ev.Type)
	}
	recipients := make([]uuid.UUID, 0, len(ev.Recipients))
	for _, r := range ev.Recipients {
		if r != uuid.Nil && r != ev.ActorID && !slices.Contains(recipients, r) {
			recipients = append(recipients, r)
		}
	}
	if len(recipients) == 0 {
		return nil
	}
	body, err := json.Marshal(payload{Recipients: recipients, Subject: ev.Subject, Data: ev.Data})
	if err != nil {
		return fmt.Errorf("notify: encode payload: %w", err)
	}
	var actor *uuid.UUID
	if ev.ActorID != uuid.Nil {
		actor = &ev.ActorID
	}
	_, err = database.Conn(ctx, db).ExecContext(ctx, `
		INSERT INTO outbox_events (event_id, type, actor_id, payload, created_at, next_attempt_at)
		VALUES ($1, $2, $3, $4, $5, $5)`, uuid.Must(uuid.NewV7()), ev.Type, actor, body, ev.At)
	return err
}
