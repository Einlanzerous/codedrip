package generate

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Einlanzerous/codedrip/internal/source"
)

// syncEvery is how often serve re-syncs the sources; drift runs inside sync.
const syncEvery = time.Hour

// Schedule runs until ctx is done: a sync at startup and then hourly, and the
// daily generation at generation.daily_at local time. It logs one line per
// run. A daily_at the loader accepted but that does not parse disables the
// daily run rather than guessing a time.
func (s *Service) Schedule(ctx context.Context) {
	s.syncOnce(ctx)
	syncTick := time.NewTicker(syncEvery)
	defer syncTick.Stop()

	// A nil channel never fires, so with no daily run only the sync ticks.
	var daily <-chan time.Time
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	if next, ok := nextDaily(s.est.Generation.DailyAt, s.now()); ok {
		timer.Reset(time.Until(next))
		daily = timer.C
		s.log.Info("schedule: daily generation armed", "next", next.Format(time.RFC3339))
	} else if s.est.Generation.DailyAt != "" {
		s.log.Warn("schedule: generation.daily_at is not HH:MM; the daily run is off", "daily_at", s.est.Generation.DailyAt)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-syncTick.C:
			s.syncOnce(ctx)
		case <-daily:
			s.dailyOnce(ctx)
			next, _ := nextDaily(s.est.Generation.DailyAt, s.now())
			timer.Reset(time.Until(next))
		}
	}
}

func (s *Service) syncOnce(ctx context.Context) {
	results, err := s.syncer.Sync(ctx)
	switch {
	case errors.Is(err, source.ErrBusy):
		s.log.Info("schedule: sync skipped, one is already running")
		return
	case err != nil:
		s.log.Error("schedule: sync failed", "error", err.Error())
		return
	}
	failed := 0
	for _, r := range results {
		if r.Err != nil {
			failed++
		}
	}
	s.log.Info("schedule: sync done", "sources", len(results), "failed", failed)
}

func (s *Service) dailyOnce(ctx context.Context) {
	jobs, skipped, err := s.DailyRun(ctx)
	switch {
	case err != nil:
		s.log.Error("schedule: daily generation failed", "error", err.Error())
	case skipped != "":
		s.log.Info("schedule: daily generation skipped", "reason", skipped)
	default:
		g := s.est.Generation
		s.log.Info("schedule: daily generation enqueued", "jobs", len(jobs),
			"facts_target", g.FactsPerRun, "cards_target", g.CardsPerRun)
	}
}

// nextDaily is the next local time at hh:mm strictly after now.
func nextDaily(at string, now time.Time) (time.Time, bool) {
	if at == "" {
		return time.Time{}, false
	}
	var h, m int
	if _, err := fmt.Sscanf(at, "%d:%d", &h, &m); err != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return time.Time{}, false
	}
	now = now.Local()
	next := time.Date(now.Year(), now.Month(), now.Day(), h, m, 0, 0, time.Local)
	if !next.After(now) {
		next = next.AddDate(0, 0, 1)
	}
	return next, true
}
