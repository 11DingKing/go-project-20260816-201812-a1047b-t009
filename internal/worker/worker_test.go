package worker

import (
	"context"
	"testing"
	"time"

	"github.com/coldchain/freight-dispatch/internal/domain"
	"github.com/coldchain/freight-dispatch/internal/service"
	"github.com/coldchain/freight-dispatch/internal/store"
)

func newSvc(t *testing.T, gw service.Gateway, retry domain.RetryConfig) (*service.Container, *domain.FakeClock, *store.Store) {
	t.Helper()
	clock := domain.NewFakeClock(time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC))
	st, _ := store.New(clock, "")
	return service.NewContainer(st, gw, retry), clock, st
}

func mustVoyage(t *testing.T, c *service.Container, clock *domain.FakeClock, slots int) *domain.Voyage {
	t.Helper()
	v, err := c.Voyage.Create(context.Background(), service.CreateVoyageCmd{
		Name:        "Arctic Express",
		Route:       "CN-EU",
		DepartureAt: clock.Now().Add(48 * time.Hour),
		ETA:         clock.Now().Add(96 * time.Hour),
		TotalSlots:  slots,
	})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestSlotLeaseWorkerExpiresReleasedSlot(t *testing.T) {
	c, clock, st := newSvc(t, service.NopGateway{}, domain.DefaultRetryConfig())
	v := mustVoyage(t, c, clock, 1)
	b, _ := c.Booking.CreateDraft(context.Background(), service.CreateBookingCmd{VoyageID: v.ID, CargoOwnerID: "o1", CreditRating: 5, Raw: []byte("{}")})
	c.Booking.Submit(context.Background(), b.ID)
	c.Booking.Confirm(context.Background(), b.ID)
	clock.Advance(2*time.Hour + time.Minute)

	if err := NewSlotLeaseWorker(st).RunOnce(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	got, _ := c.Booking.Get(context.Background(), b.ID)
	if got.Status != domain.BookingReleased {
		t.Fatalf("expected released after lease expiry, got %s", got.Status)
	}
	var notifs []domain.Notification
	_ = st.View(func(v *store.View) error { notifs = v.Notifications(""); return nil })
	if len(notifs) == 0 {
		t.Fatal("expected a slot-released notification")
	}
}

func TestAlarmWorkerInterruptionManualReview(t *testing.T) {
	c, clock, st := newSvc(t, service.NopGateway{}, domain.DefaultRetryConfig())
	v := mustVoyage(t, c, clock, 2)
	batch, _ := c.Temp.CreateBatch(context.Background(), service.CreateBatchCmd{VoyageID: v.ID, CargoOwnerID: "o1", Type: domain.CargoPowerBattery})
	c.Temp.RecordReading(context.Background(), service.RecordReadingCmd{CargoBatchID: batch.ID, Value: 20, RecordedAt: clock.Now(), IdempotencyKey: "r1"})
	clock.Advance(31 * time.Minute)

	if err := NewAlarmWorker(st).RunOnce(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	mon, _, _ := c.Temp.Monitor(context.Background(), batch.ID)
	if mon.Status != domain.TempManualReview {
		t.Fatalf("expected manual review, got %s", mon.Status)
	}
	if mon.ManualReviewReason == "" {
		t.Fatal("expected manual review reason to be recorded")
	}
}

func TestInsuranceWorkerFreezesNonCompliant(t *testing.T) {
	c, clock, st := newSvc(t, service.NopGateway{}, domain.DefaultRetryConfig())
	v := mustVoyage(t, c, clock, 2)
	c.Insurance.Underwrite(context.Background(), service.UnderwriteCmd{VoyageID: v.ID, SpecialistID: "spec", InsuredAmount: 1000})
	clock.Advance(25 * time.Hour)

	if err := NewInsuranceWorker(st).RunOnce(context.Background()); err != nil {
		t.Fatalf("run: %v", err)
	}
	p, _ := c.Insurance.Get(context.Background(), v.ID)
	if p.Status != domain.PolicyFrozen {
		t.Fatalf("expected frozen policy, got %s", p.Status)
	}
}

func TestRetryWorkerExhaustionNotifies(t *testing.T) {
	gw := service.NewFlakyGateway(99, 0)
	retry := domain.RetryConfig{Interval: time.Minute, MaxAttempts: 2}
	c, clock, st := newSvc(t, gw, retry)
	v := mustVoyage(t, c, clock, 2)
	b, _ := c.Booking.CreateDraft(context.Background(), service.CreateBookingCmd{VoyageID: v.ID, CargoOwnerID: "o1", CreditRating: 5, Raw: []byte("{}")})
	c.Booking.Submit(context.Background(), b.ID)

	rw := NewRetryWorker(st, c, retry)
	clock.Advance(2 * time.Minute)
	rw.RunOnce(context.Background())
	clock.Advance(2 * time.Minute)
	rw.RunOnce(context.Background())

	var notifs []domain.Notification
	_ = st.View(func(v *store.View) error { notifs = v.Notifications(""); return nil })
	found := false
	for _, n := range notifs {
		if n.Kind == domain.NotificationManualIntervention {
			found = true
		}
	}
	if !found {
		t.Fatal("expected manual intervention notification after retry exhaustion")
	}
	var job *domain.RetryJob
	_ = st.View(func(v *store.View) error { job = v.Retry("booking_submit:" + b.ID); return nil })
	if job == nil || job.Status != domain.RetryNotified {
		t.Fatalf("expected job notified, got %v", job)
	}
}

func TestSchedulerStopsOnContextCancel(t *testing.T) {
	c, _, st := newSvc(t, service.NopGateway{}, domain.DefaultRetryConfig())
	_ = c
	sched := NewScheduler(NewSlotLeaseWorker(st))
	ctx, cancel := context.WithCancel(context.Background())
	sched.Start(ctx)
	cancel()
	sched.Wait()
}
