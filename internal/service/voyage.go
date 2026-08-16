package service

import (
	"context"
	"time"

	"github.com/coldchain/freight-dispatch/internal/domain"
	"github.com/coldchain/freight-dispatch/internal/store"
)

// VoyageService handles voyage lifecycle CRUD.
type VoyageService struct {
	c *Container
}

// CreateVoyageCmd captures a new voyage definition.
type CreateVoyageCmd struct {
	Name        string
	Route       string
	DepartureAt time.Time
	ETA         time.Time
	TotalSlots  int
}

// Create registers a new voyage.
func (s *VoyageService) Create(ctx context.Context, cmd CreateVoyageCmd) (*domain.Voyage, error) {
	var out *domain.Voyage
	err := s.c.Store.Mutate(func(m *store.Mutation) error {
		vv, err := domain.NewVoyage(m.NextID("vy"), cmd.Name, cmd.Route, cmd.DepartureAt, cmd.ETA, cmd.TotalSlots)
		if err != nil {
			return err
		}
		m.PutVoyage(&vv)
		audit(m, "voyage", vv.ID, "voyage_created", "port_dispatcher", "voyage created", "")
		out = &vv
		return nil
	})
	return out, err
}

// Get returns a voyage.
func (s *VoyageService) Get(ctx context.Context, id string) (*domain.Voyage, error) {
	var out *domain.Voyage
	err := s.c.Store.View(func(v *store.View) error {
		vy := v.Voyage(id)
		if vy == nil {
			return domain.ErrVoyageNotFound
		}
		out = vy
		return nil
	})
	return out, err
}

// Slots returns the slot board summary for a voyage.
func (s *VoyageService) Slots(ctx context.Context, voyageID string) (available, booked, total int, waitlist int, err error) {
	err = s.c.Store.View(func(v *store.View) error {
		vy := v.Voyage(voyageID)
		if vy == nil {
			return domain.ErrVoyageNotFound
		}
		total = vy.TotalSlots
		board := v.Board(voyageID)
		if board != nil {
			booked = board.TotalSlots - board.Available()
			available = board.Available()
			waitlist = len(board.Waitlist)
		} else {
			available = total
		}
		return nil
	})
	return
}
