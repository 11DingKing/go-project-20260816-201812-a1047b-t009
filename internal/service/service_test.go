package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/coldchain/freight-dispatch/internal/domain"
	"github.com/coldchain/freight-dispatch/internal/store"
)

func newContainer(t *testing.T, gw Gateway, retry domain.RetryConfig) (*Container, *domain.FakeClock, *store.Store) {
	t.Helper()
	clock := domain.NewFakeClock(time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC))
	st, err := store.New(clock, "")
	if err != nil {
		t.Fatal(err)
	}
	return NewContainer(st, gw, retry), clock, st
}

func mustVoyage(t *testing.T, c *Container, slots int) *domain.Voyage {
	t.Helper()
	v, err := c.Voyage.Create(context.Background(), CreateVoyageCmd{
		Name:        "Arctic Express",
		Route:       "CN-EU",
		DepartureAt: c.Clock.Now().Add(48 * time.Hour),
		ETA:         c.Clock.Now().Add(96 * time.Hour),
		TotalSlots:  slots,
	})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func mustConfirmedLocked(t *testing.T, c *Container, voyageID, owner string, credit int) *domain.Booking {
	t.Helper()
	b, err := c.Booking.CreateDraft(context.Background(), CreateBookingCmd{VoyageID: voyageID, CargoOwnerID: owner, CreditRating: credit, Raw: []byte("{}")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Booking.Submit(context.Background(), b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Booking.Confirm(context.Background(), b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Booking.CompleteLock(context.Background(), b.ID); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestBookingSubmitRetryRecovery(t *testing.T) {
	gw := NewFlakyGateway(1, 0)
	c, clock, _ := newContainer(t, gw, domain.RetryConfig{Interval: time.Minute, MaxAttempts: 3})
	v := mustVoyage(t, c, 2)
	b, err := c.Booking.CreateDraft(context.Background(), CreateBookingCmd{VoyageID: v.ID, CargoOwnerID: "o1", CreditRating: 5, Raw: []byte("{}")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Booking.Submit(context.Background(), b.ID); err == nil {
		t.Fatal("expected submit to fail on first publish")
	}
	var job *domain.RetryJob
	_ = c.Store.View(func(v *store.View) error {
		job = v.Retry(retryKey(domain.RetryBookingSubmit, b.ID))
		return nil
	})
	if job == nil {
		t.Fatal("expected retry job to be scheduled")
	}
	clock.Advance(2 * time.Minute)
	if err := c.ExecuteRetry(context.Background(), domain.RetryBookingSubmit, b.ID, nil); err != nil {
		t.Fatalf("retry: %v", err)
	}
	got, _ := c.Booking.Get(context.Background(), b.ID)
	if got.Status != domain.BookingSubmitted {
		t.Fatalf("expected submitted after retry, got %s", got.Status)
	}
}

func TestBookingDepartRequiresInsurance(t *testing.T) {
	c, clock, _ := newContainer(t, NopGateway{}, domain.DefaultRetryConfig())
	v := mustVoyage(t, c, 2)
	b := mustConfirmedLocked(t, c, v.ID, "o1", 5)
	if _, err := c.Booking.Depart(context.Background(), b.ID); !errors.Is(err, domain.ErrInsuranceNotCompliant) {
		t.Fatalf("expected insurance error, got %v", err)
	}
	if _, err := c.Insurance.Underwrite(context.Background(), UnderwriteCmd{VoyageID: v.ID, SpecialistID: "spec", InsuredAmount: 100000}); err != nil {
		t.Fatal(err)
	}
	eff := v.DepartureAt.Add(-25 * time.Hour).Unix()
	if _, err := c.Insurance.MakeEffective(context.Background(), v.ID, eff); err != nil {
		t.Fatal(err)
	}
	clock.Advance(49 * time.Hour)
	if _, err := c.Booking.Depart(context.Background(), b.ID); err != nil {
		t.Fatalf("depart should succeed with compliant insurance: %v", err)
	}
}

func TestTempUploadRetryRecovery(t *testing.T) {
	gw := NewFlakyGateway(0, 1)
	c, clock, _ := newContainer(t, gw, domain.RetryConfig{Interval: time.Minute, MaxAttempts: 3})
	v := mustVoyage(t, c, 2)
	batch, err := c.Temp.CreateBatch(context.Background(), CreateBatchCmd{VoyageID: v.ID, CargoOwnerID: "o1", Type: domain.CargoPowerBattery})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Temp.RecordReading(context.Background(), RecordReadingCmd{CargoBatchID: batch.ID, Value: 20, RecordedAt: clock.Now(), IdempotencyKey: "read1"}); err == nil {
		t.Fatal("expected reading publish to fail")
	}
	key := retryKey(domain.RetryTempUpload, "read1")
	var job *domain.RetryJob
	_ = c.Store.View(func(v *store.View) error { job = v.Retry(key); return nil })
	if job == nil {
		t.Fatal("expected retry job for reading")
	}
	clock.Advance(2 * time.Minute)
	if err := c.ExecuteRetry(context.Background(), domain.RetryTempUpload, "read1", job.Payload); err != nil {
		t.Fatalf("retry: %v", err)
	}
	mon, _, _ := c.Temp.Monitor(context.Background(), batch.ID)
	if mon.LastValue != 20 {
		t.Fatalf("expected reading applied, got %v", mon.LastValue)
	}
}

func TestConcurrentConfirmContention(t *testing.T) {
	c, _, _ := newContainer(t, NopGateway{}, domain.DefaultRetryConfig())
	v := mustVoyage(t, c, 2)
	var ids []string
	for i := 0; i < 5; i++ {
		b, _ := c.Booking.CreateDraft(context.Background(), CreateBookingCmd{VoyageID: v.ID, CargoOwnerID: "o", CreditRating: i, Raw: []byte("{}")})
		c.Booking.Submit(context.Background(), b.ID)
		ids = append(ids, b.ID)
	}
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			_, _ = c.Booking.Confirm(context.Background(), id)
		}(id)
	}
	wg.Wait()
	avail, booked, total, waitlist, _ := c.Voyage.Slots(context.Background(), v.ID)
	if total != 2 || booked != 2 || waitlist != 3 || avail != 0 {
		t.Fatalf("expected 2 booked/3 waitlist/0 avail, got booked=%d waitlist=%d avail=%d total=%d", booked, waitlist, avail, total)
	}
}
