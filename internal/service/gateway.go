package service

import (
	"context"
	"sync"

	"github.com/coldchain/freight-dispatch/internal/domain"
)

// Gateway is the downstream system boundary. Booking submissions and telemetry
// uploads are published through it; failures trigger the retry pipeline. The
// default implementation always succeeds, keeping the service self-contained,
// while tests inject failing variants.
type Gateway interface {
	PublishBooking(ctx context.Context, b domain.Booking) error
	PublishReading(ctx context.Context, r domain.TemperatureReading) error
}

// NopGateway succeeds for every call.
type NopGateway struct{}

func (NopGateway) PublishBooking(context.Context, domain.Booking) error            { return nil }
func (NopGateway) PublishReading(context.Context, domain.TemperatureReading) error { return nil }

// FlakyGateway fails the first N calls of each kind then succeeds, modelling a
// transient downstream outage. It is safe for concurrent use.
type FlakyGateway struct {
	mu             sync.Mutex
	bookingFails   int
	readingFails   int
	bookingAttempt int
	readingAttempt int
}

// NewFlakyGateway returns a gateway that fails the first bookingFails booking
// publishes and readingFails reading publishes.
func NewFlakyGateway(bookingFails, readingFails int) *FlakyGateway {
	return &FlakyGateway{bookingFails: bookingFails, readingFails: readingFails}
}

func (g *FlakyGateway) PublishBooking(_ context.Context, _ domain.Booking) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.bookingAttempt++
	if g.bookingAttempt <= g.bookingFails {
		return errDownstreamUnavailable
	}
	return nil
}

func (g *FlakyGateway) PublishReading(_ context.Context, _ domain.TemperatureReading) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.readingAttempt++
	if g.readingAttempt <= g.readingFails {
		return errDownstreamUnavailable
	}
	return nil
}
