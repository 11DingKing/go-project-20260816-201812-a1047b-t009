package service

import (
	"context"
	"errors"
	"time"

	"github.com/coldchain/freight-dispatch/internal/domain"
	"github.com/coldchain/freight-dispatch/internal/store"
)

// BookingService orchestrates the booking workflow.
type BookingService struct {
	c *Container
}

// CreateBookingCmd captures a cargo owner's booking request.
type CreateBookingCmd struct {
	VoyageID       string
	CargoOwnerID   string
	CargoBatchID   string
	CreditRating   int
	IdempotencyKey string
	Raw            []byte
	Draft          []byte
}

// CreateDraft persists a draft booking together with the raw request payload.
// It is idempotent on IdempotencyKey.
func (s *BookingService) CreateDraft(ctx context.Context, cmd CreateBookingCmd) (*domain.Booking, error) {
	var out *domain.Booking
	err := s.c.Store.Mutate(func(m *store.Mutation) error {
		if cmd.IdempotencyKey != "" {
			if id := m.IdempotentEntity(cmd.IdempotencyKey); id != "" {
				out = m.Booking(id)
				return nil
			}
		}
		if m.Voyage(cmd.VoyageID) == nil {
			return domain.ErrVoyageNotFound
		}
		b, err := domain.NewBooking(m.NextID("bk"), cmd.VoyageID, cmd.CargoOwnerID, cmd.CargoBatchID, cmd.CreditRating, m.Clock().Now(), cmd.IdempotencyKey, cmd.Raw, cmd.Draft)
		if err != nil {
			return err
		}
		m.PutBooking(b)
		m.MarkIdempotent(cmd.IdempotencyKey, b.ID)
		audit(m, "booking", b.ID, "draft_created", cmd.CargoOwnerID, "booking draft created", "")
		out = b
		return nil
	})
	return out, err
}

// Submit publishes a draft booking to the downstream system. On failure it
// retains the draft and raw payload and schedules an automatic retry.
func (s *BookingService) Submit(ctx context.Context, id string) (*domain.Booking, error) {
	snap, err := s.snapshotBooking(id)
	if err != nil {
		return nil, err
	}
	if snap.Status != domain.BookingDraft {
		return nil, domain.ErrInvalidTransition
	}
	if err := s.c.Gateway.PublishBooking(ctx, snap); err != nil {
		s.scheduleRetry(domain.RetryBookingSubmit, id, snap.RawMessage, err)
		return nil, err
	}
	var out *domain.Booking
	_ = s.c.Store.Mutate(func(m *store.Mutation) error {
		b := m.Booking(id)
		if b == nil {
			return domain.ErrBookingNotFound
		}
		if err := b.Submit(m.Clock().Now()); err != nil {
			return err
		}
		audit(m, "booking", b.ID, "submitted", b.CargoOwnerID, "booking published and submitted", "")
		out = b
		return nil
	})
	return out, nil
}

// Confirm transitions a submitted booking to confirmed and reserves a slot.
// When slots are exhausted the booking falls back to the waitlist.
func (s *BookingService) Confirm(ctx context.Context, id string) (*domain.Booking, error) {
	var out *domain.Booking
	err := s.c.Store.Mutate(func(m *store.Mutation) error {
		b := m.Booking(id)
		if b == nil {
			return domain.ErrBookingNotFound
		}
		now := m.Clock().Now()
		if err := b.Confirm(now); err != nil {
			return err
		}
		v := m.Voyage(b.VoyageID)
		if v == nil {
			return domain.ErrVoyageNotFound
		}
		board := m.EnsureBoard(b.VoyageID, v.TotalSlots)
		claim := domain.SlotClaim{
			BookingID:    b.ID,
			CargoOwnerID: b.CargoOwnerID,
			CreditRating: b.CreditRating,
			RequestedAt:  now,
			Deadline:     now.Add(domain.SlotLockDuration),
		}
		status, pos := board.Reserve(claim)
		switch status {
		case domain.SlotReserved:
			b.MarkSlotReserved()
		case domain.SlotWaitlisted:
			b.MarkWaitlisted(pos)
		case domain.SlotLocked:
			_ = b.MarkSlotLocked(now)
		}
		audit(m, "booking", b.ID, "confirmed", b.CargoOwnerID, "booking confirmed; slot "+string(status), "")
		out = b
		return nil
	})
	return out, err
}

// CompleteLock finalises a reserved slot within the two-hour deadline.
func (s *BookingService) CompleteLock(ctx context.Context, id string) (*domain.Booking, error) {
	var out *domain.Booking
	err := s.c.Store.Mutate(func(m *store.Mutation) error {
		b := m.Booking(id)
		if b == nil {
			return domain.ErrBookingNotFound
		}
		board := m.Board(b.VoyageID)
		if board == nil {
			return domain.ErrSlotNotLocked
		}
		now := m.Clock().Now()
		if err := board.CompleteLock(id, now); err != nil {
			if errors.Is(err, domain.ErrLockDeadlineExceeded) {
				b.MarkSlotReleased(now, "slot lock deadline exceeded")
				s.promoteAfter(m, board, now)
				audit(m, "booking", id, "lock_failed", b.CargoOwnerID, "slot lock deadline exceeded; released", "")
			}
			return err
		}
		if err := b.MarkSlotLocked(now); err != nil {
			return err
		}
		audit(m, "booking", b.ID, "slot_locked", b.CargoOwnerID, "slot locked within deadline", "")
		out = b
		return nil
	})
	return out, err
}

// Cancel relinquishes the booking's slot and promotes the next waitlisted one.
func (s *BookingService) Cancel(ctx context.Context, id, reason string) (*domain.Booking, error) {
	var out *domain.Booking
	err := s.c.Store.Mutate(func(m *store.Mutation) error {
		b := m.Booking(id)
		if b == nil {
			return domain.ErrBookingNotFound
		}
		now := m.Clock().Now()
		if err := b.Cancel(now, reason); err != nil {
			return err
		}
		if board := m.Board(b.VoyageID); board != nil {
			b.MarkSlotReleased(now, reason)
			s.promoteAfter(m, board, now)
		}
		audit(m, "booking", b.ID, "cancelled", b.CargoOwnerID, "booking cancelled: "+reason, "")
		out = b
		return nil
	})
	return out, err
}

// Depart releases the booking for sailing. It requires a locked slot and a
// compliant insurance policy (effective at least 24 hours before sailing);
// otherwise release is frozen.
func (s *BookingService) Depart(ctx context.Context, id string) (*domain.Booking, error) {
	var out *domain.Booking
	err := s.c.Store.Mutate(func(m *store.Mutation) error {
		b := m.Booking(id)
		if b == nil {
			return domain.ErrBookingNotFound
		}
		if b.Status != domain.BookingSlotLocked {
			return domain.ErrSlotNotLocked
		}
		v := m.Voyage(b.VoyageID)
		if v == nil {
			return domain.ErrVoyageNotFound
		}
		policy := m.PolicyByVoyage(b.VoyageID)
		if policy == nil || !policy.IsCompliant(v.DepartureAt) {
			audit(m, "booking", b.ID, "depart_blocked", "system", "departure frozen: insurance not compliant", "")
			return domain.ErrInsuranceNotCompliant
		}
		now := m.Clock().Now()
		if err := b.Depart(now); err != nil {
			return err
		}
		if err := v.Depart(now); err != nil {
			return err
		}
		audit(m, "booking", b.ID, "departed", b.CargoOwnerID, "booking departed; insurance compliant", "")
		out = b
		return nil
	})
	return out, err
}

// Get returns a booking.
func (s *BookingService) Get(ctx context.Context, id string) (*domain.Booking, error) {
	var out *domain.Booking
	err := s.c.Store.View(func(v *store.View) error {
		b := v.Booking(id)
		if b == nil {
			return domain.ErrBookingNotFound
		}
		out = b
		return nil
	})
	return out, err
}

func (s *BookingService) snapshotBooking(id string) (domain.Booking, error) {
	var snap domain.Booking
	var found bool
	err := s.c.Store.View(func(v *store.View) error {
		b := v.Booking(id)
		if b == nil {
			return domain.ErrBookingNotFound
		}
		snap = *b
		found = true
		return nil
	})
	if err != nil {
		return domain.Booking{}, err
	}
	if !found {
		return domain.Booking{}, domain.ErrBookingNotFound
	}
	return snap, nil
}

func (s *BookingService) scheduleRetry(kind domain.RetryKind, entityID string, payload []byte, cause error) {
	_ = s.c.Store.Mutate(func(m *store.Mutation) error {
		key := retryKey(kind, entityID)
		if m.Retry(key) != nil {
			return nil
		}
		job := domain.NewRetryJob(key, kind, entityID, payload, s.c.Retry, m.Clock().Now())
		job.LastError = cause.Error()
		m.PutRetry(job)
		audit(m, "booking", entityID, "submit_failed_retry_scheduled", "system", "publish failed; retry scheduled: "+cause.Error(), "")
		return nil
	})
}

// promoteAfter promotes a waitlisted booking into a freed slot and updates its
// reflected status.
func (s *BookingService) promoteAfter(m *store.Mutation, board *domain.SlotBoard, now time.Time) {
	promoted, ok := board.Promote(now)
	if !ok {
		return
	}
	pb := m.Booking(promoted)
	if pb == nil {
		return
	}
	pb.MarkSlotReserved()
	audit(m, "booking", promoted, "slot_promoted", "system", "promoted from waitlist after slot release", "")
}
