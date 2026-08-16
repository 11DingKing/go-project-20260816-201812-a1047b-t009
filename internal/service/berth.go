package service

import (
	"context"
	"time"

	"github.com/coldchain/freight-dispatch/internal/domain"
	"github.com/coldchain/freight-dispatch/internal/store"
)

// BerthService orchestrates the port arrival planning workflow.
type BerthService struct {
	c *Container
}

// PlanPortCallCmd captures a planned berth node.
type PlanPortCallCmd struct {
	VoyageID         string
	PortID           string
	Sequence         int
	ScheduledBerthAt time.Time
}

// PlanPortCall adds a berth node to a voyage's port plan.
func (s *BerthService) PlanPortCall(ctx context.Context, cmd PlanPortCallCmd) (*domain.PortCall, error) {
	var out *domain.PortCall
	err := s.c.Store.Mutate(func(m *store.Mutation) error {
		if m.Voyage(cmd.VoyageID) == nil {
			return domain.ErrVoyageNotFound
		}
		pc, err := domain.NewPortCall(m.NextID("pc"), cmd.VoyageID, cmd.PortID, cmd.Sequence, cmd.ScheduledBerthAt)
		if err != nil {
			return err
		}
		plan := m.EnsurePortPlan(cmd.VoyageID)
		plan.Add(pc)
		audit(m, "port_call", pc.ID, "planned", "port_dispatcher", "port call planned", "")
		out = pc
		return nil
	})
	return out, err
}

// RecordActual records the actual berth time for a node. A deviation beyond six
// hours triggers automatic rescheduling of all subsequent nodes.
func (s *BerthService) RecordActual(ctx context.Context, portCallID string, actual time.Time) (*domain.PortCall, []string, error) {
	var out *domain.PortCall
	var shifted []string
	err := s.c.Store.Mutate(func(m *store.Mutation) error {
		pc, plan := findPortCall(m, portCallID)
		if pc == nil {
			return domain.ErrPortCallNotFound
		}
		needsReschedule := pc.RecordActual(actual)
		now := m.Clock().Now()
		if needsReschedule {
			shiftedPCs := plan.RescheduleAfter(pc.Sequence, now)
			for _, sp := range shiftedPCs {
				shifted = append(shifted, sp.ID)
				audit(m, "port_call", sp.ID, "rescheduled", "system", "auto rescheduled after berth deviation >6h", "")
			}
			audit(m, "port_call", pc.ID, "deviated", "port_dispatcher", "berth deviation exceeded 6h threshold", "")
		} else {
			audit(m, "port_call", pc.ID, "berthed", "port_dispatcher", "vessel berthed within tolerance", "")
		}
		out = pc
		return nil
	})
	return out, shifted, err
}

// Plan returns the ordered port plan for a voyage.
func (s *BerthService) Plan(ctx context.Context, voyageID string) ([]*domain.PortCall, error) {
	var out []*domain.PortCall
	err := s.c.Store.View(func(v *store.View) error {
		plan := v.PortPlan(voyageID)
		if plan == nil {
			return nil
		}
		out = plan.Sorted()
		return nil
	})
	return out, err
}

func findPortCall(m *store.Mutation, id string) (*domain.PortCall, *domain.PortPlan) {
	return m.PortCallByID(id)
}
