package domain

import (
	"testing"
	"time"
)

func TestSlotBoardReserveAndLock(t *testing.T) {
	b := NewSlotBoard("vy1", 2)
	now := time.Now()
	status, _ := b.Reserve(SlotClaim{BookingID: "b1", CargoOwnerID: "o1", CreditRating: 5, RequestedAt: now, Deadline: now.Add(SlotLockDuration)})
	if status != SlotReserved {
		t.Fatalf("expected reserved, got %s", status)
	}
	if b.Available() != 1 {
		t.Fatalf("expected 1 available, got %d", b.Available())
	}
	if err := b.CompleteLock("b1", now.Add(time.Minute)); err != nil {
		t.Fatalf("lock: %v", err)
	}
	if b.Claim("b1").Status != SlotLocked {
		t.Fatal("expected locked")
	}
	if err := b.CompleteLock("b1", now.Add(time.Minute)); err != nil {
		t.Fatalf("idempotent lock: %v", err)
	}
}

func TestSlotBoardWaitlistCreditPriority(t *testing.T) {
	b := NewSlotBoard("vy1", 1)
	now := time.Now()
	mk := func(id string, credit int) SlotClaim {
		return SlotClaim{BookingID: id, CargoOwnerID: "o", CreditRating: credit, RequestedAt: now, Deadline: now.Add(SlotLockDuration)}
	}
	if s, _ := b.Reserve(mk("a", 5)); s != SlotReserved {
		t.Fatal("a should get the slot")
	}
	if s, pos := b.Reserve(mk("b", 8)); s != SlotWaitlisted || pos != 1 {
		t.Fatalf("b waitlist pos=%d s=%s", pos, s)
	}
	if s, pos := b.Reserve(mk("c", 3)); s != SlotWaitlisted || pos != 2 {
		t.Fatalf("c waitlist pos=%d s=%s", pos, s)
	}
	promoted, ok := b.Release("a", now.Add(time.Minute))
	if !ok || promoted != "b" {
		t.Fatalf("expected b promoted (higher credit at equal time), got %s ok=%v", promoted, ok)
	}
	if b.Claim("b").Status != SlotReserved {
		t.Fatal("b should be reserved after promotion")
	}
}

func TestSlotBoardExpireReleasesAndPromotes(t *testing.T) {
	b := NewSlotBoard("vy1", 1)
	now := time.Now()
	b.Reserve(SlotClaim{BookingID: "a", CargoOwnerID: "o", CreditRating: 5, RequestedAt: now, Deadline: now.Add(SlotLockDuration)})
	b.Reserve(SlotClaim{BookingID: "b", CargoOwnerID: "o", CreditRating: 5, RequestedAt: now.Add(30 * time.Minute), Deadline: now.Add(SlotLockDuration + 30*time.Minute)})
	res := b.Expire(now.Add(SlotLockDuration + time.Minute))
	if len(res.Expired) != 1 || res.Expired[0] != "a" {
		t.Fatalf("expected a expired, got %v", res.Expired)
	}
	if len(res.Promoted) != 1 || res.Promoted[0] != "b" {
		t.Fatalf("expected b promoted, got %v", res.Promoted)
	}
	if b.Claim("b").Status != SlotReserved {
		t.Fatal("b should be reserved after promotion")
	}
}

func TestCompleteLockDeadlineExceeded(t *testing.T) {
	b := NewSlotBoard("vy1", 1)
	now := time.Now()
	b.Reserve(SlotClaim{BookingID: "a", CargoOwnerID: "o", CreditRating: 5, RequestedAt: now, Deadline: now.Add(SlotLockDuration)})
	err := b.CompleteLock("a", now.Add(SlotLockDuration+time.Minute))
	if err != ErrLockDeadlineExceeded {
		t.Fatalf("expected deadline exceeded, got %v", err)
	}
	if b.Claim("a").Status != SlotReleased {
		t.Fatal("expected released after deadline")
	}
}

func TestSlotBoardExpireReleasesExpiredWaitlist(t *testing.T) {
	b := NewSlotBoard("vy1", 1)
	now := time.Now()
	deadline := now.Add(SlotLockDuration)
	b.Reserve(SlotClaim{BookingID: "a", CargoOwnerID: "o", CreditRating: 5, RequestedAt: now, Deadline: deadline})
	b.Reserve(SlotClaim{BookingID: "b", CargoOwnerID: "o", CreditRating: 5, RequestedAt: now, Deadline: deadline})
	res := b.Expire(now.Add(SlotLockDuration + time.Minute))
	expired := map[string]bool{}
	for _, id := range res.Expired {
		expired[id] = true
	}
	if !expired["a"] || !expired["b"] {
		t.Fatalf("expected both expired, got %v", res.Expired)
	}
	if len(res.Promoted) != 0 {
		t.Fatalf("expected no promotions, got %v", res.Promoted)
	}
}
