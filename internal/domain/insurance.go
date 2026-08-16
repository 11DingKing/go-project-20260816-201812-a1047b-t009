package domain

import (
	"errors"
	"time"
)

// InsuranceLeadTime is the 24-hour window: a policy must be effective at least
// this long before sailing or release is frozen.
const InsuranceLeadTime = 24 * time.Hour

// PolicyStatus reflects the lifecycle of an insurance policy.
type PolicyStatus string

const (
	PolicyDraft     PolicyStatus = "draft"
	PolicySubmitted PolicyStatus = "submitted"
	PolicyEffective PolicyStatus = "effective"
	PolicyFrozen    PolicyStatus = "frozen"
	PolicyLapsed    PolicyStatus = "lapsed"
)

// Policy underwrites a voyage's cargo against cold-chain loss.
type Policy struct {
	ID             string       `json:"id"`
	VoyageID       string       `json:"voyage_id"`
	BookingID      string       `json:"booking_id"`
	InsuredAmount  float64      `json:"insured_amount"`
	Status         PolicyStatus `json:"status"`
	SpecialistID   string       `json:"specialist_id"`
	IdempotencyKey string       `json:"idempotency_key"`
	SubmittedAt    time.Time    `json:"submitted_at"`
	EffectiveAt    time.Time    `json:"effective_at"`
	FrozenAt       time.Time    `json:"frozen_at"`
	FrozenReason   string       `json:"frozen_reason"`
}

// NewPolicy constructs a submitted policy awaiting underwriting.
func NewPolicy(id, voyageID, bookingID, specialistID string, amount float64, now time.Time, idemKey string) (*Policy, error) {
	if id == "" || voyageID == "" {
		return nil, errors.New("policy id and voyage are required")
	}
	if amount <= 0 {
		return nil, errors.New("insured amount must be positive")
	}
	return &Policy{
		ID:             id,
		VoyageID:       voyageID,
		BookingID:      bookingID,
		InsuredAmount:  amount,
		Status:         PolicySubmitted,
		SpecialistID:   specialistID,
		IdempotencyKey: idemKey,
		SubmittedAt:    now,
	}, nil
}

// RequiredEffectiveBy returns the latest time at which the policy may become
// effective while still satisfying the 24-hour pre-sailing rule.
func (p *Policy) RequiredEffectiveBy(departure time.Time) time.Time {
	return departure.Add(-InsuranceLeadTime)
}

// IsCompliant reports whether the policy is effective in time for the voyage's
// departure. A non-compliant policy freezes release of the booking.
func (p *Policy) IsCompliant(departure time.Time) bool {
	if p.Status != PolicyEffective {
		return false
	}
	required := p.RequiredEffectiveBy(departure)
	return !p.EffectiveAt.After(required)
}

// MakeEffective marks the policy effective at the given time.
func (p *Policy) MakeEffective(at time.Time) error {
	if p.Status != PolicySubmitted && p.Status != PolicyFrozen {
		return ErrInvalidTransition
	}
	p.Status = PolicyEffective
	p.EffectiveAt = at
	return nil
}

// Freeze blocks the policy because the 24-hour lead time was not met.
func (p *Policy) Freeze(reason string, now time.Time) error {
	if p.Status == PolicyEffective || p.Status == PolicyFrozen {
		return nil
	}
	p.Status = PolicyFrozen
	p.FrozenAt = now
	p.FrozenReason = reason
	return nil
}

// ShouldFreeze reports whether the policy must be frozen given the current time
// relative to the voyage departure.
func (p *Policy) ShouldFreeze(departure, now time.Time) bool {
	if p.Status == PolicyEffective || p.Status == PolicyFrozen || p.Status == PolicyLapsed {
		return false
	}
	return now.After(p.RequiredEffectiveBy(departure))
}
