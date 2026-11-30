package notify

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"

	"github.com/adi6859/travel-swipe-backend/internal/modules/matching"
	"github.com/adi6859/travel-swipe-backend/internal/modules/safety"
	"github.com/adi6859/travel-swipe-backend/internal/platform/database"
)

// Repository is the PostgreSQL store for the inbox. Methods join the
// caller's transaction when one is present in ctx.
type Repository struct {
	db *sqlx.DB
}

func NewRepository(db *sqlx.DB) *Repository {
	return &Repository{db: db}
}

// visibleSQL holds for notifications (alias n) of recipient $1 whose actor,
// if any, is active and not in a block relationship with the recipient.
var visibleSQL = `n.recipient_id = $1 AND (n.actor_id IS NULL OR (
	EXISTS (SELECT 1 FROM users a WHERE a.id = n.actor_id AND a.status = 'active' AND a.deleted_at IS NULL)
	AND ` + safety.NotBlockedSQL("$1", "n.actor_id") + `))`

const notificationColumns = `n.id, n.recipient_id, n.actor_id, n.type, n.category, n.subject_type, n.subject_id, n.data, n.created_at, n.read_at`

// list returns up to limit visible notifications after pos, newest first.
func (r *Repository) list(ctx context.Context, recipient uuid.UUID, after *listPos, limit int) ([]Notification, error) {
	keyset, args := "TRUE", []any{recipient, limit}
	if after != nil {
		keyset = `(n.created_at, n.id) < ($3, $4)`
		args = append(args, time.UnixMicro(after.At), after.ID)
	}
	rows := []Notification{}
	err := database.Conn(ctx, r.db).SelectContext(ctx, &rows, `
		SELECT `+notificationColumns+` FROM notifications n
		WHERE `+visibleSQL+` AND `+keyset+`
		ORDER BY n.created_at DESC, n.id DESC
		LIMIT $2`, args...)
	return rows, err
}

func (r *Repository) unread(ctx context.Context, recipient uuid.UUID) (int, error) {
	var n int
	err := database.Conn(ctx, r.db).GetContext(ctx, &n, `
		SELECT count(*) FROM notifications n WHERE `+visibleSQL+` AND n.read_at IS NULL`, recipient)
	return n, err
}

func (r *Repository) markRead(ctx context.Context, recipient uuid.UUID, ids []uuid.UUID, now time.Time) error {
	keys := make([]string, len(ids))
	for i, id := range ids {
		keys[i] = id.String()
	}
	_, err := database.Conn(ctx, r.db).ExecContext(ctx, `
		UPDATE notifications SET read_at = $3
		WHERE recipient_id = $1 AND id = ANY($2::uuid[]) AND read_at IS NULL`, recipient, keys, now)
	return err
}

func (r *Repository) markAllRead(ctx context.Context, recipient uuid.UUID, now time.Time) error {
	_, err := database.Conn(ctx, r.db).ExecContext(ctx, `
		UPDATE notifications SET read_at = $2 WHERE recipient_id = $1 AND read_at IS NULL`, recipient, now)
	return err
}

// cards loads public cards of the given users.
func (r *Repository) cards(ctx context.Context, ids []uuid.UUID) ([]matching.Traveller, error) {
	rows := []matching.Traveller{}
	if len(ids) == 0 {
		return rows, nil
	}
	keys := make([]string, len(ids))
	for i, id := range ids {
		keys[i] = id.String()
	}
	err := database.Conn(ctx, r.db).SelectContext(ctx, &rows, `
		SELECT u.id AS user_id, up.display_name, up.avatar_url, up.avatar_meta, up.date_of_birth, up.gender, up.home_city
		FROM users u JOIN user_profiles up ON up.user_id = u.id
		WHERE u.id = ANY($1::uuid[])`, keys)
	return rows, err
}
