// Package worker implements the background tasks that enforce the platform's
// time-sensitive rules: slot lease expiry, temperature alarm SLAs and data
// interruption, insurance freeze, and the failure-recovery retry pipeline.
// Each worker exposes a synchronous RunOnce so behaviour can be tested without
// sleeping.
package worker

import (
	"context"
	"sync"
	"time"

	"github.com/coldchain/freight-dispatch/internal/domain"
	"github.com/coldchain/freight-dispatch/internal/store"
)

// Worker is a single background task.
type Worker interface {
	Name() string
	Interval() time.Duration
	RunOnce(ctx context.Context) error
}

// RetryExecutor replays failed submissions/uploads. It is implemented by the
// service container.
type RetryExecutor interface {
	ExecuteRetry(ctx context.Context, kind domain.RetryKind, entityID string, payload []byte) error
}

// SlotLeaseWorker releases slot claims that exceed the two-hour lock deadline
// and promotes eligible waitlisted bookings into the freed slots.
type SlotLeaseWorker struct {
	store *store.Store
}

func NewSlotLeaseWorker(s *store.Store) *SlotLeaseWorker { return &SlotLeaseWorker{store: s} }

func (*SlotLeaseWorker) Name() string            { return "slot-lease" }
func (*SlotLeaseWorker) Interval() time.Duration { return 30 * time.Second }

func (w *SlotLeaseWorker) RunOnce(ctx context.Context) error {
	return w.store.Mutate(func(m *store.Mutation) error {
		now := m.Clock().Now()
		for _, board := range m.Boards() {
			res := board.Expire(now)
			for _, id := range res.Expired {
				if b := m.Booking(id); b != nil {
					b.MarkSlotReleased(now, "slot lock deadline exceeded")
					m.AppendNotification(domain.NewNotification(m.NextID("ntf"), domain.NotificationSlotReleased, b.CargoOwnerID, id, "slot released after lock timeout", now))
					audit(m, "booking", id, "slot_expired", "system", "slot released after 2h lock deadline", "")
				}
			}
			for _, id := range res.Promoted {
				if b := m.Booking(id); b != nil {
					b.MarkSlotReserved()
					audit(m, "booking", id, "slot_promoted", "system", "promoted from waitlist after lease expiry", "")
				}
			}
		}
		return nil
	})
}

// AlarmWorker raises out-of-range alarms within the 10-minute SLA, detects
// telemetry interruptions beyond 30 minutes and routes them to manual review.
type AlarmWorker struct {
	store *store.Store
}

func NewAlarmWorker(s *store.Store) *AlarmWorker { return &AlarmWorker{store: s} }

func (*AlarmWorker) Name() string            { return "alarm" }
func (*AlarmWorker) Interval() time.Duration { return 15 * time.Second }

func (w *AlarmWorker) RunOnce(ctx context.Context) error {
	return w.store.Mutate(func(m *store.Mutation) error {
		now := m.Clock().Now()
		for _, mon := range m.Monitors() {
			if mon.CheckInterruption(now) {
				reason := "temperature data interrupted for more than 30 minutes"
				_ = mon.MoveToManualReview(reason, "system", now)
				m.AppendNotification(domain.NewNotification(m.NextID("ntf"), domain.NotificationManualIntervention, "insurance_specialist", mon.CargoBatchID, reason, now))
				audit(m, "temp_monitor", mon.CargoBatchID, "manual_review", "system", reason, "")
				continue
			}
			if mon.AlarmOverdue(now) {
				mon.RaiseAlarm(now)
				m.AppendNotification(domain.NewNotification(m.NextID("ntf"), domain.NotificationAlarmSLA, "insurance_specialist", mon.CargoBatchID, "alarm not raised within 10 minutes", now))
				audit(m, "temp_monitor", mon.CargoBatchID, "alarm_sla_breached", "system", "alarm SLA breached", "")
			} else if mon.Status == domain.TempBreached && mon.AlarmRaisedAt.IsZero() {
				mon.RaiseAlarm(now)
				audit(m, "temp_monitor", mon.CargoBatchID, "alarm_raised", "system", "alarm raised by safety-net worker", "")
			}
		}
		return nil
	})
}

// InsuranceWorker freezes policies that are not effective 24 hours before
// sailing, blocking booking release.
type InsuranceWorker struct {
	store *store.Store
}

func NewInsuranceWorker(s *store.Store) *InsuranceWorker { return &InsuranceWorker{store: s} }

func (*InsuranceWorker) Name() string            { return "insurance" }
func (*InsuranceWorker) Interval() time.Duration { return 30 * time.Second }

func (w *InsuranceWorker) RunOnce(ctx context.Context) error {
	return w.store.Mutate(func(m *store.Mutation) error {
		now := m.Clock().Now()
		for _, p := range m.Policies() {
			v := m.Voyage(p.VoyageID)
			if v == nil {
				continue
			}
			if p.ShouldFreeze(v.DepartureAt, now) {
				_ = p.Freeze("policy not effective 24h before sailing", now)
				m.AppendNotification(domain.NewNotification(m.NextID("ntf"), domain.NotificationManualIntervention, "insurance_specialist", p.ID, "release frozen: insurance not compliant", now))
				audit(m, "policy", p.ID, "frozen", "system", "release frozen; policy not effective 24h before sailing", "")
			}
		}
		return nil
	})
}

// RetryWorker replays failed submissions and uploads within the retry window,
// notifying a specialist once attempts are exhausted.
type RetryWorker struct {
	store    *store.Store
	executor RetryExecutor
	retry    domain.RetryConfig
}

func NewRetryWorker(s *store.Store, ex RetryExecutor, retry domain.RetryConfig) *RetryWorker {
	return &RetryWorker{store: s, executor: ex, retry: retry}
}

func (*RetryWorker) Name() string            { return "retry" }
func (*RetryWorker) Interval() time.Duration { return 10 * time.Second }

func (w *RetryWorker) RunOnce(ctx context.Context) error {
	var due []*domain.RetryJob
	_ = w.store.View(func(v *store.View) error {
		due = v.DueRetryJobs(w.store.Clock().Now())
		return nil
	})
	for _, j := range due {
		err := w.executor.ExecuteRetry(ctx, j.Kind, j.EntityID, j.Payload)
		_ = w.store.Mutate(func(m *store.Mutation) error {
			cur := m.Retry(j.Key)
			if cur == nil {
				return nil
			}
			if err == nil {
				cur.RecordSuccess()
				audit(m, "retry", cur.Key, "succeeded", "system", "automated retry succeeded", "")
				return nil
			}
			notified := cur.RecordFailure(err, w.retry, m.Clock().Now())
			if notified {
				m.AppendNotification(domain.NewNotification(m.NextID("ntf"), domain.NotificationManualIntervention, specialistFor(cur.Kind), cur.EntityID, "retry exhausted; manual intervention required: "+err.Error(), m.Clock().Now()))
				audit(m, "retry", cur.Key, "notified", "system", "retry exhausted; specialist notified", "")
			} else {
				audit(m, "retry", cur.Key, "retry_failed", "system", "retry attempt failed: "+err.Error(), "")
			}
			return nil
		})
	}
	return nil
}

func specialistFor(kind domain.RetryKind) string {
	switch kind {
	case domain.RetryBookingSubmit:
		return "booking_specialist"
	case domain.RetryTempUpload:
		return "insurance_specialist"
	default:
		return "specialist"
	}
}

func audit(m *store.Mutation, entityType, entityID, action, actor, detail, correlation string) {
	m.AppendAudit(domain.NewAuditEntry(m.NextID("aud"), entityType, entityID, action, actor, m.Clock().Now(), detail, correlation))
}

// Scheduler runs a set of workers on their intervals until the context is
// cancelled.
type Scheduler struct {
	workers []Worker
	wg      sync.WaitGroup
}

func NewScheduler(workers ...Worker) *Scheduler { return &Scheduler{workers: workers} }

// Start launches a goroutine per worker. It returns immediately; cancellation
// of the context stops all workers.
func (s *Scheduler) Start(ctx context.Context) {
	for _, w := range s.workers {
		s.wg.Add(1)
		go func(w Worker) {
			defer s.wg.Done()
			ticker := time.NewTicker(w.Interval())
			defer ticker.Stop()
			_ = w.RunOnce(ctx)
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					_ = w.RunOnce(ctx)
				}
			}
		}(w)
	}
}

// Wait blocks until all worker goroutines have stopped.
func (s *Scheduler) Wait() { s.wg.Wait() }

// RunOnce runs every worker once sequentially. Used by tests and startup.
func (s *Scheduler) RunOnce(ctx context.Context) error {
	for _, w := range s.workers {
		if err := w.RunOnce(ctx); err != nil {
			return err
		}
	}
	return nil
}
