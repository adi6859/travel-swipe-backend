package nearby

import (
	"context"
	"log/slog"
	"time"
)

// RunSweeper deletes expired locations now and then every interval until ctx
// is cancelled. Discovery never depends on it: locations older than a day are
// ignored regardless.
func (s *Service) RunSweeper(ctx context.Context, every time.Duration, log *slog.Logger) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		n, err := s.Sweep(ctx)
		switch {
		case err != nil && ctx.Err() == nil:
			log.WarnContext(ctx, "location sweep failed", "error", err)
		case n > 0:
			log.InfoContext(ctx, "deleted stale locations", "count", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
