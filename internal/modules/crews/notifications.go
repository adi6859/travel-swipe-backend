package crews

import (
	"context"
	"maps"

	"github.com/google/uuid"

	"github.com/adi6859/travel-swipe-backend/internal/modules/notify"
)

// notify records a crew event for recipients in the caller's transaction.
// Data always carries the crew name, plus extra.
func (s *Service) notify(ctx context.Context, typ string, actor uuid.UUID, c Crew, recipients []uuid.UUID, extra map[string]string) error {
	data := map[string]string{"crew_name": c.Name}
	maps.Copy(data, extra)
	return s.repo.notify(ctx, notify.Event{
		Type: typ, ActorID: actor, Recipients: recipients,
		Subject: notify.Subject{Type: notify.SubjectCrew, ID: c.ID}, Data: data, At: s.clock.Now(),
	})
}

// notifyRoles notifies the crew's active members holding one of roles.
func (s *Service) notifyRoles(ctx context.Context, typ string, actor uuid.UUID, c Crew, roles ...string) error {
	ids, err := s.repo.activeMemberIDs(ctx, c.ID, roles...)
	if err != nil {
		return err
	}
	return s.notify(ctx, typ, actor, c, ids, nil)
}
