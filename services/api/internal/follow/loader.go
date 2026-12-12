package follow

import (
	"context"
	"log/slog"
	"time"

	"github.com/squelch/squelch/services/api/internal/store"
)

// DataLoader reads facilities and live feeds (store.PG.FollowData).
type DataLoader func(ctx context.Context) ([]store.FacilityRow, []store.FollowFeedRow, error)

// LoadIndex builds the index once into e.
func LoadIndex(ctx context.Context, e *Engine, load DataLoader, log *slog.Logger) error {
	facs, feeds, err := load(ctx)
	if err != nil {
		mLoad.WithLabelValues("error").Inc()
		return err
	}
	idx, errs := BuildIndex(facs, feeds)
	for _, err := range errs {
		if log != nil {
			log.Warn("facility geometry skipped", "component", "follow", "err", err)
		}
	}
	e.SetIndex(idx)
	mLoad.WithLabelValues("ok").Inc()
	return nil
}

// RunIndex reloads the index every interval (new feeds, kill switch, legal-status flips).
func RunIndex(ctx context.Context, e *Engine, load DataLoader, every time.Duration, log *slog.Logger) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			c, cancel := context.WithTimeout(ctx, 10*time.Second)
			if err := LoadIndex(c, e, load, log); err != nil && ctx.Err() == nil && log != nil {
				log.Warn("facility reload failed; keeping the previous index", "component", "follow", "err", err)
			}
			cancel()
		}
	}
}
