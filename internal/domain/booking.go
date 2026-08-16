package domain

import (
	"errors"
	"sort"
	"time"
)

// SlotStatus reflects a booking's claim on a voyage slot.
type SlotStatus string

const (
	SlotNone       SlotStatus = ""
	SlotReserved   SlotStatus = "reserved"   // slot held pending lock completion
	SlotLocked     SlotStatus = "locked"     // slot secured
	SlotReleased   SlotStatus = "released"   // claim relinquished (timeout/cancel)
	SlotWaitlisted SlotStatus = "waitlisted" // competing for a freed slot
)

// BookingStatus is the high-level workflow state of a booking.
type BookingStatus string

const (
	BookingDraft      BookingStatus = "draft"
	BookingSubmitted  BookingStatus = "submitted"
	BookingConfirmed  BookingStatus = "confirmed"
	BookingSlotLocked BookingStatus = "slot_locked"
	BookingDeparted   BookingStatus = "departed"
	BookingReleased   BookingStatus = "released"
	BookingCancelled  BookingStatus = "cancelled"
)

// SlotLockDuration is the two-hour window after confirmation within which a
// slot must be locked or it is released.
const SlotLockDuration = 2 * time.Hour

// Booking is a cargo owner's reservation request against a voyage.
type Booking struct {
	ID               string        `json:"id"`
	VoyageID         string        `json:"voyage_id"`
	CargoOwnerID     string        `json:"cargo_owner_id"`
	CargoBatchID     string        `json:"cargo_batch_id"`
	CreditRating     int           `json:"credit_rating"`
	Status           BookingStatus `json:"status"`
	SlotStatus       SlotStatus    `json:"slot_status"`
	WaitlistPosition int           `json:"waitlist_position"`
	IdempotencyKey   string        `json:"idempotency_key"`
	RawMessage       []byte        `json:"raw_message"`
	Draft            []byte        `json:"draft"`
	CreatedAt        time.Time     `json:"created_at"`
	SubmittedAt      time.Time     `json:"submitted_at"`
	ConfirmedAt      time.Time     `json:"confirmed_at"`
	LockedAt         time.Time     `json:"locked_at"`
	DepartedAt       time.Time     `json:"departed_at"`
	ReleasedAt       time.Time     `json:"released_at"`
	ReleasedReason   string        `json:"released_reason"`
}

// NewBooking constructs a draft booking, retaining the original request payload
// so failed submissions can be retried from the raw message.
func NewBooking(id, voyageID, cargoOwnerID, cargoBatchID string, creditRating int, now time.Time, idemKey string, raw, draft []byte) (*Booking, error) {
	if id == "" || voyageID == "" || cargoOwnerID == "" {
		return nil, errors.New("booking id, voyage and cargo owner are required")
	}
	if creditRating < 0 {
		return nil, errors.New("credit rating must be non-negative")
	}
	return &Booking{
		ID:             id,
		VoyageID:       voyageID,
		CargoOwnerID:   cargoOwnerID,
		CargoBatchID:   cargoBatchID,
		CreditRating:   creditRating,
		Status:         BookingDraft,
		IdempotencyKey: idemKey,
		RawMessage:     raw,
		Draft:          draft,
		CreatedAt:      now,
	}, nil
}

// Submit transitions a draft booking to submitted after successful publication.
func (b *Booking) Submit(now time.Time) error {
	if b.Status != BookingDraft {
		return ErrInvalidTransition
	}
	b.Status = BookingSubmitted
	b.SubmittedAt = now
	return nil
}

// Confirm transitions a submitted booking to confirmed and records the slot
// lock deadline origin.
func (b *Booking) Confirm(now time.Time) error {
	if b.Status != BookingSubmitted {
		return ErrInvalidTransition
	}
	b.Status = BookingConfirmed
	b.ConfirmedAt = now
	return nil
}

// MarkSlotLocked records that the booking's slot has been secured.
func (b *Booking) MarkSlotLocked(now time.Time) error {
	if b.Status != BookingConfirmed {
		return ErrInvalidTransition
	}
	b.Status = BookingSlotLocked
	b.SlotStatus = SlotLocked
	b.LockedAt = now
	return nil
}

// MarkSlotReserved reflects a reserved or promoted slot without a final lock.
func (b *Booking) MarkSlotReserved() {
	if b.Status == BookingConfirmed {
		b.SlotStatus = SlotReserved
	}
}

// MarkWaitlisted reflects that the booking is on the waitlist.
func (b *Booking) MarkWaitlisted(pos int) {
	if b.Status == BookingConfirmed {
		b.SlotStatus = SlotWaitlisted
		b.WaitlistPosition = pos
	}
}

// MarkSlotReleased reflects that the booking's slot claim was released.
func (b *Booking) MarkSlotReleased(now time.Time, reason string) {
	b.SlotStatus = SlotReleased
	b.ReleasedAt = now
	b.ReleasedReason = reason
	if b.Status == BookingConfirmed {
		b.Status = BookingReleased
	}
}

// Depart transitions a slot-locked booking to departed.
func (b *Booking) Depart(now time.Time) error {
	if b.Status != BookingSlotLocked {
		return ErrSlotNotLocked
	}
	b.Status = BookingDeparted
	b.DepartedAt = now
	return nil
}

// Cancel transitions any active booking to cancelled.
func (b *Booking) Cancel(now time.Time, reason string) error {
	switch b.Status {
	case BookingDraft, BookingSubmitted, BookingConfirmed, BookingSlotLocked:
		b.Status = BookingCancelled
		b.ReleasedAt = now
		b.ReleasedReason = reason
		return nil
	default:
		return ErrInvalidTransition
	}
}

// SlotClaim is the per-booking record held by a SlotBoard.
type SlotClaim struct {
	BookingID    string     `json:"booking_id"`
	VoyageID     string     `json:"voyage_id"`
	CargoOwnerID string     `json:"cargo_owner_id"`
	CreditRating int        `json:"credit_rating"`
	RequestedAt  time.Time  `json:"requested_at"`
	Deadline     time.Time  `json:"deadline"`
	LockedAt     time.Time  `json:"locked_at"`
	ReleasedAt   time.Time  `json:"released_at"`
	Status       SlotStatus `json:"status"`
}

// SlotBoard tracks slot occupancy and the waitlist for a single voyage. All
// mutating methods are designed to be invoked while the caller holds the store
// write lock, so contention among concurrent bookings is resolved serially and
// deterministically: bookings that fail to secure a slot fall back to a
// waitlist ordered by request time then credit rating.
type SlotBoard struct {
	VoyageID   string                `json:"voyage_id"`
	TotalSlots int                   `json:"total_slots"`
	Claims     map[string]*SlotClaim `json:"claims"`
	Waitlist   []string              `json:"waitlist"`
}

func NewSlotBoard(voyageID string, totalSlots int) *SlotBoard {
	return &SlotBoard{
		VoyageID:   voyageID,
		TotalSlots: totalSlots,
		Claims:     map[string]*SlotClaim{},
	}
}

// Claim returns the slot claim for a booking, if any.
func (b *SlotBoard) Claim(bookingID string) *SlotClaim {
	return b.Claims[bookingID]
}

func (b *SlotBoard) heldCount() int {
	n := 0
	for _, c := range b.Claims {
		if c.Status == SlotReserved || c.Status == SlotLocked {
			n++
		}
	}
	return n
}

// Available returns the number of unoccupied slots.
func (b *SlotBoard) Available() int {
	a := b.TotalSlots - b.heldCount()
	if a < 0 {
		return 0
	}
	return a
}

// Reserve attempts to hold a slot for a confirmed booking. If no slot is free
// the booking is appended to the waitlist at a position determined by request
// time then credit rating.
func (b *SlotBoard) Reserve(claim SlotClaim) (SlotStatus, int) {
	if claim.BookingID == "" {
		return SlotNone, 0
	}
	claim.VoyageID = b.VoyageID
	if existing, ok := b.Claims[claim.BookingID]; ok {
		switch existing.Status {
		case SlotReserved, SlotLocked:
			return existing.Status, 0
		case SlotWaitlisted:
			return SlotWaitlisted, b.waitlistPosition(claim.BookingID)
		}
	}
	if b.Available() > 0 {
		c := claim
		c.Status = SlotReserved
		b.Claims[claim.BookingID] = &c
		return SlotReserved, 0
	}
	c := claim
	c.Status = SlotWaitlisted
	b.Claims[claim.BookingID] = &c
	b.insertWaitlisted(claim.BookingID)
	return SlotWaitlisted, b.waitlistPosition(claim.BookingID)
}

// CompleteLock finalises a reserved slot into a locked one. It fails if the
// two-hour deadline has passed, releasing the claim instead.
func (b *SlotBoard) CompleteLock(bookingID string, now time.Time) error {
	c, ok := b.Claims[bookingID]
	if !ok {
		return ErrBookingNotFound
	}
	switch c.Status {
	case SlotLocked:
		return nil
	case SlotReserved:
		if now.After(c.Deadline) {
			c.Status = SlotReleased
			c.ReleasedAt = now
			return ErrLockDeadlineExceeded
		}
		c.Status = SlotLocked
		c.LockedAt = now
		return nil
	default:
		return ErrInvalidTransition
	}
}

// Release relinquishes a booking's slot and promotes the highest-priority
// waitlisted booking into the freed slot. It returns the promoted booking id.
func (b *SlotBoard) Release(bookingID string, now time.Time) (string, bool) {
	c, ok := b.Claims[bookingID]
	if !ok {
		return "", false
	}
	if c.Status != SlotReserved && c.Status != SlotLocked {
		return "", false
	}
	c.Status = SlotReleased
	c.ReleasedAt = now
	return b.Promote(now)
}

// Promote advances the highest-priority eligible waitlisted booking into a
// freed slot. Bookings whose own lock deadline has already passed are released
// instead of promoted.
func (b *SlotBoard) Promote(now time.Time) (string, bool) {
	for len(b.Waitlist) > 0 {
		nextID := b.Waitlist[0]
		b.Waitlist = b.Waitlist[1:]
		nc := b.Claims[nextID]
		if nc == nil || nc.Status != SlotWaitlisted {
			continue
		}
		if now.After(nc.Deadline) {
			nc.Status = SlotReleased
			nc.ReleasedAt = now
			continue
		}
		nc.Status = SlotReserved
		return nextID, true
	}
	return "", false
}

// ExpireResult captures the outcome of a lease-expiry sweep.
type ExpireResult struct {
	Expired  []string // booking ids whose claims timed out and were released
	Promoted []string // booking ids promoted from the waitlist into freed slots
}

// Expire releases every reserved/waitlisted claim past its deadline and
// promotes eligible waitlisted bookings into the freed slots.
func (b *SlotBoard) Expire(now time.Time) ExpireResult {
	var res ExpireResult
	for _, c := range b.Claims {
		if (c.Status == SlotReserved || c.Status == SlotWaitlisted) && now.After(c.Deadline) {
			c.Status = SlotReleased
			c.ReleasedAt = now
			res.Expired = append(res.Expired, c.BookingID)
		}
	}
	b.compactWaitlist()
	for b.Available() > 0 && len(b.Waitlist) > 0 {
		nextID, ok := b.Promote(now)
		if !ok {
			break
		}
		res.Promoted = append(res.Promoted, nextID)
	}
	return res
}

func (b *SlotBoard) insertWaitlisted(bookingID string) {
	b.Waitlist = append(b.Waitlist, bookingID)
	b.sortWaitlist()
}

func (b *SlotBoard) compactWaitlist() {
	kept := b.Waitlist[:0]
	for _, id := range b.Waitlist {
		if c := b.Claims[id]; c != nil && c.Status == SlotWaitlisted {
			kept = append(kept, id)
		}
	}
	b.Waitlist = kept
}

func (b *SlotBoard) sortWaitlist() {
	sort.SliceStable(b.Waitlist, func(i, j int) bool {
		ci := b.Claims[b.Waitlist[i]]
		cj := b.Claims[b.Waitlist[j]]
		if !ci.RequestedAt.Equal(cj.RequestedAt) {
			return ci.RequestedAt.Before(cj.RequestedAt)
		}
		if ci.CreditRating != cj.CreditRating {
			return ci.CreditRating > cj.CreditRating
		}
		return ci.BookingID < cj.BookingID
	})
}

func (b *SlotBoard) waitlistPosition(bookingID string) int {
	for i, id := range b.Waitlist {
		if id == bookingID {
			return i + 1
		}
	}
	return 0
}
