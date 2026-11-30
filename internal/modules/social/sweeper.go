package social

import (
	"context"
	"log/slog"
	"time"
)

// RunSweeper persists wave expiry now and then every interval until ctx is
// cancelled. Correctness never depends on it: reads and wave creation treat
// overdue pending waves as expired.
func (s *Service) RunSweeper(ctx context.Context, every time.Duration, log *slog.Logger) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		n, err := s.Sweep(ctx)
		switch {
		case err != nil && ctx.Err() == nil:
			log.WarnContext(ctx, "wave sweep failed", "error", err)
		case n > 0:
			log.InfoContext(ctx, "expired waves", "count", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
