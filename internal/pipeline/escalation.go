package pipeline

import (
	"context"
	"log/slog"
	"time"

	"github.com/Mi-Bee-Studio/MiBeeBell/internal/store"
	"github.com/Mi-Bee-Studio/MiBeeBell/pkg/bellapi"
)

// Service owns escalation timers: schedules them when an error-level
// notification is created, fires them when due (severity → critical),
// and lets resolved events cancel pending ones. Timers are persisted
// (escalations table) so they survive restarts (ADR-019).
type Service struct {
	store  *store.DB
	logger *slog.Logger
	clock  func() time.Time
	// OnFire runs after an escalation fired (M4 dispatches escalate_to
	// channels here).
	OnFire func(ctx context.Context, e store.Escalation)
}

// NewService builds the escalation service.
func NewService(db *store.DB, logger *slog.Logger, clock func() time.Time) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	if clock == nil {
		clock = time.Now
	}
	return &Service{store: db, logger: logger, clock: clock}
}

// Schedule persists a new timer.
func (s *Service) Schedule(ctx context.Context, notificationID, dedupKey string, after time.Duration) error {
	e := &store.Escalation{
		NotificationID: notificationID,
		DedupKey:       dedupKey,
		DueAt:          s.clock().Add(after),
	}
	if err := s.store.InsertEscalation(ctx, e); err != nil {
		return err
	}
	s.logger.Info("escalation scheduled",
		"notification_id", notificationID, "dedup_key", dedupKey, "due_at", e.DueAt.Format(time.RFC3339))
	return nil
}

// Sweep fires all due timers once; the Run loop calls it periodically.
func (s *Service) Sweep(ctx context.Context) error {
	due, err := s.store.DueEscalations(ctx, s.clock(), 50)
	if err != nil {
		return err
	}
	for _, e := range due {
		if err := s.store.MarkEscalationFired(ctx, e.ID); err != nil {
			s.logger.Warn("mark escalation fired failed", "id", e.ID, "err", err)
			continue
		}
		if err := s.store.MarkNotificationEscalated(ctx, e.NotificationID, bellapi.SeverityCritical); err != nil {
			s.logger.Warn("mark notification escalated failed", "id", e.NotificationID, "err", err)
		}
		s.logger.Warn("escalation fired", "notification_id", e.NotificationID, "dedup_key", e.DedupKey)
		if s.OnFire != nil {
			s.OnFire(ctx, e)
		}
	}
	return nil
}

// Run sweeps every interval until ctx is done (30s in production).
func (s *Service) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := s.Sweep(ctx); err != nil {
				s.logger.Warn("escalation sweep failed", "err", err)
			}
		}
	}
}
