package service

import (
	"context"
	"time"

	"github.com/coldchain/freight-dispatch/internal/domain"
	"github.com/coldchain/freight-dispatch/internal/store"
)

// InsuranceService orchestrates the insurance underwriting workflow.
type InsuranceService struct {
	c *Container
}

// UnderwriteCmd captures an insurance specialist's underwriting request.
type UnderwriteCmd struct {
	VoyageID       string
	BookingID      string
	SpecialistID   string
	InsuredAmount  float64
	IdempotencyKey string
}

// Underwrite creates a submitted policy for a voyage. Only one policy per voyage
// is allowed so that the 24-hour pre-sailing rule can be enforced centrally.
func (s *InsuranceService) Underwrite(ctx context.Context, cmd UnderwriteCmd) (*domain.Policy, error) {
	var out *domain.Policy
	err := s.c.Store.Mutate(func(m *store.Mutation) error {
		if cmd.IdempotencyKey != "" {
			if id := m.IdempotentEntity(cmd.IdempotencyKey); id != "" {
				if p := m.Policy(id); p != nil {
					out = p
					return nil
				}
			}
		}
		v := m.Voyage(cmd.VoyageID)
		if v == nil {
			return domain.ErrVoyageNotFound
		}
		if existing := m.PolicyByVoyage(cmd.VoyageID); existing != nil {
			return domain.ErrPolicyExists
		}
		p, err := domain.NewPolicy(m.NextID("pol"), cmd.VoyageID, cmd.BookingID, cmd.SpecialistID, cmd.InsuredAmount, m.Clock().Now(), cmd.IdempotencyKey)
		if err != nil {
			return err
		}
		m.PutPolicy(p)
		m.MarkIdempotent(cmd.IdempotencyKey, p.ID)
		audit(m, "policy", p.ID, "underwritten", cmd.SpecialistID, "insurance policy submitted for underwriting", "")
		out = p
		return nil
	})
	return out, err
}

// MakeEffective marks a policy effective at the given time.
func (s *InsuranceService) MakeEffective(ctx context.Context, voyageID string, effectiveAt int64) (*domain.Policy, error) {
	var out *domain.Policy
	err := s.c.Store.Mutate(func(m *store.Mutation) error {
		p := m.PolicyByVoyage(voyageID)
		if p == nil {
			return domain.ErrPolicyNotFound
		}
		if err := p.MakeEffective(time.Unix(effectiveAt, 0)); err != nil {
			return err
		}
		v := m.Voyage(voyageID)
		compliant := p.IsCompliant(v.DepartureAt)
		audit(m, "policy", p.ID, "effective", p.SpecialistID, "policy made effective; compliant="+boolStr(compliant), "")
		out = p
		return nil
	})
	return out, err
}

// Get returns the policy for a voyage.
func (s *InsuranceService) Get(ctx context.Context, voyageID string) (*domain.Policy, error) {
	var out *domain.Policy
	err := s.c.Store.View(func(v *store.View) error {
		p := v.PolicyByVoyage(voyageID)
		if p == nil {
			return domain.ErrPolicyNotFound
		}
		out = p
		return nil
	})
	return out, err
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}
