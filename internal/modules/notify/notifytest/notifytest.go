// Package notifytest reads recorded outbox events in producer tests.
package notifytest

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

// Event is a recorded outbox event.
type Event struct {
	Type       string
	Actor      uuid.UUID
	Recipients []uuid.UUID
	Subject    uuid.UUID
	Data       map[string]string
}

// Events returns every recorded event in insertion order and deletes them,
// so each check sees only what happened since the previous one.
func Events(t *testing.T, db *sqlx.DB) []Event {
	t.Helper()
	rows := []struct {
		Type    string     `db:"type"`
		ActorID *uuid.UUID `db:"actor_id"`
		Payload []byte     `db:"payload"`
	}{}
	require.NoError(t, db.Select(&rows, `
		WITH d AS (DELETE FROM outbox_events RETURNING id, type, actor_id, payload)
		SELECT type, actor_id, payload FROM d ORDER BY id`))
	out := make([]Event, len(rows))
	for i, r := range rows {
		var p struct {
			Recipients []uuid.UUID            `json:"recipients"`
			Subject    struct{ ID uuid.UUID } `json:"subject"`
			Data       map[string]string      `json:"data"`
		}
		require.NoError(t, json.Unmarshal(r.Payload, &p))
		out[i] = Event{Type: r.Type, Recipients: p.Recipients, Subject: p.Subject.ID, Data: p.Data}
		if r.ActorID != nil {
			out[i].Actor = *r.ActorID
		}
	}
	return out
}
