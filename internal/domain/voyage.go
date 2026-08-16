package domain

import (
	"errors"
	"time"
)

// VoyageStatus represents the lifecycle state of a shipping voyage.
type VoyageStatus string

const (
	VoyageScheduled VoyageStatus = "scheduled"
	VoyageDeparted  VoyageStatus = "departed"
	VoyageArrived   VoyageStatus = "arrived"
	VoyageCancelled VoyageStatus = "cancelled"
)

// Voyage is a scheduled sailing such as the China-Europe Arctic Express. It
// owns a fixed number of temperature-controlled slots that bookings compete
// for.
type Voyage struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Route       string       `json:"route"`
	DepartureAt time.Time    `json:"departure_at"`
	ETA         time.Time    `json:"eta"`
	TotalSlots  int          `json:"total_slots"`
	Status      VoyageStatus `json:"status"`
}

// NewVoyage validates and constructs a voyage.
func NewVoyage(id, name, route string, departureAt, eta time.Time, totalSlots int) (Voyage, error) {
	if id == "" || name == "" {
		return Voyage{}, errors.New("voyage id and name are required")
	}
	if totalSlots <= 0 {
		return Voyage{}, errors.New("total slots must be positive")
	}
	if !eta.After(departureAt) {
		return Voyage{}, errors.New("eta must be after departure")
	}
	return Voyage{
		ID:          id,
		Name:        name,
		Route:       route,
		DepartureAt: departureAt,
		ETA:         eta,
		TotalSlots:  totalSlots,
		Status:      VoyageScheduled,
	}, nil
}

// Depart marks the voyage as sailed.
func (v *Voyage) Depart(now time.Time) error {
	if v.Status == VoyageDeparted || v.Status == VoyageArrived {
		return nil
	}
	if v.Status != VoyageScheduled {
		return ErrInvalidTransition
	}
	if now.Before(v.DepartureAt) {
		return errors.New("departure before scheduled time")
	}
	v.Status = VoyageDeparted
	return nil
}
