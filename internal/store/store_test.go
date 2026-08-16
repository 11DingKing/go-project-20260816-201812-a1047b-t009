package store

import (
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/coldchain/freight-dispatch/internal/domain"
)

func TestStoreMutateAndView(t *testing.T) {
	clock := domain.NewFakeClock(time.Now())
	st, _ := New(clock, "")
	v, _ := domain.NewVoyage("vy1", "Arctic Express", "CN-EU", clock.Now(), clock.Now().Add(48*time.Hour), 3)
	if err := st.Mutate(func(m *Mutation) error {
		m.PutVoyage(&v)
		m.AppendAudit(domain.NewAuditEntry("a1", "voyage", "vy1", "created", "dispatcher", clock.Now(), "", ""))
		return nil
	}); err != nil {
		t.Fatalf("mutate: %v", err)
	}
	var got *domain.Voyage
	var audit []domain.AuditEntry
	_ = st.View(func(v *View) error {
		got = v.Voyage("vy1")
		audit = v.Audit("voyage", "vy1")
		return nil
	})
	if got == nil || got.Name != "Arctic Express" {
		t.Fatal("voyage not stored")
	}
	if len(audit) != 1 {
		t.Fatalf("expected 1 audit entry, got %d", len(audit))
	}
}

func TestStoreSnapshotRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	clock := domain.NewFakeClock(time.Now())
	st, _ := New(clock, path)
	v, _ := domain.NewVoyage("vy1", "Arctic Express", "CN-EU", clock.Now(), clock.Now().Add(48*time.Hour), 3)
	b, _ := domain.NewBooking("bk1", "vy1", "o1", "", 5, clock.Now(), "k", []byte("raw"), []byte("draft"))
	_ = st.Mutate(func(m *Mutation) error {
		m.PutVoyage(&v)
		m.PutBooking(b)
		m.MarkIdempotent("k", "bk1")
		return nil
	})
	if err := st.Snapshot(); err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	st2, _ := New(domain.RealClock{}, path)
	var got *domain.Voyage
	var bk *domain.Booking
	var idem string
	_ = st2.View(func(v *View) error {
		got = v.Voyage("vy1")
		bk = v.Booking("bk1")
		idem = v.IdempotentEntity("k")
		return nil
	})
	if got == nil || got.Name != "Arctic Express" {
		t.Fatal("voyage not restored from snapshot")
	}
	if bk == nil || string(bk.RawMessage) != "raw" {
		t.Fatal("booking/raw payload not restored")
	}
	if idem != "bk1" {
		t.Fatalf("idempotency not restored: %s", idem)
	}
}

func TestStoreIdempotency(t *testing.T) {
	clock := domain.NewFakeClock(time.Now())
	st, _ := New(clock, "")
	_ = st.Mutate(func(m *Mutation) error { m.MarkIdempotent("key1", "bk1"); return nil })
	var id string
	_ = st.View(func(v *View) error { id = v.IdempotentEntity("key1"); return nil })
	if id != "bk1" {
		t.Fatalf("expected bk1, got %s", id)
	}
}

func TestStoreConcurrentBookingsNoLoss(t *testing.T) {
	clock := domain.NewFakeClock(time.Now())
	st, _ := New(clock, "")
	v, _ := domain.NewVoyage("vy1", "V", "R", clock.Now(), clock.Now().Add(48*time.Hour), 100)
	_ = st.Mutate(func(m *Mutation) error { m.PutVoyage(&v); return nil })

	var wg sync.WaitGroup
	const n = 80
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_ = st.Mutate(func(m *Mutation) error {
				b, _ := domain.NewBooking("bk"+strconv.Itoa(i), "vy1", "o", "", 1, clock.Now(), "", nil, nil)
				m.PutBooking(b)
				return nil
			})
		}(i)
	}
	wg.Wait()
	var count int
	_ = st.View(func(v *View) error {
		for range v.s.bookings {
			count++
		}
		return nil
	})
	if count != n {
		t.Fatalf("expected %d bookings, got %d", n, count)
	}
}
