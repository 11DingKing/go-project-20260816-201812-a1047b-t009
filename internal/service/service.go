// Package service implements the application orchestration for the four
// workflows (booking, temperature monitoring, insurance, berth planning) on top
// of the domain model and store. It owns the downstream gateway, the retry
// pipeline and cross-workflow state coordination.
package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/coldchain/freight-dispatch/internal/domain"
	"github.com/coldchain/freight-dispatch/internal/store"
)

var errDownstreamUnavailable = errors.New("downstream system unavailable")

// Container wires the shared dependencies and exposes the four workflow
// services plus the retry executor used by the background worker.
type Container struct {
	Store   *store.Store
	Clock   domain.Clock
	Gateway Gateway
	Retry   domain.RetryConfig

	Voyage    *VoyageService
	Booking   *BookingService
	Temp      *TemperatureService
	Insurance *InsuranceService
	Berth     *BerthService
}

// NewContainer constructs a fully wired service container.
func NewContainer(st *store.Store, gw Gateway, retry domain.RetryConfig) *Container {
	c := &Container{Store: st, Clock: st.Clock(), Gateway: gw, Retry: retry}
	c.Voyage = &VoyageService{c: c}
	c.Booking = &BookingService{c: c}
	c.Temp = &TemperatureService{c: c}
	c.Insurance = &InsuranceService{c: c}
	c.Berth = &BerthService{c: c}
	return c
}

// audit appends an audit entry within an active mutation.
func audit(m *store.Mutation, entityType, entityID, action, actor, detail, correlation string) {
	m.AppendAudit(domain.NewAuditEntry(m.NextID("aud"), entityType, entityID, action, actor, m.Clock().Now(), detail, correlation))
}

func retryKey(kind domain.RetryKind, entityID string) string {
	return string(kind) + ":" + entityID
}

// ExecuteRetry replays a previously failed submission or upload. It is invoked
// by the retry worker; on success it applies the deferred state transition,
// while the worker records the job outcome.
func (c *Container) ExecuteRetry(ctx context.Context, kind domain.RetryKind, entityID string, payload []byte) error {
	switch kind {
	case domain.RetryBookingSubmit:
		return c.retryBookingSubmit(ctx, entityID)
	case domain.RetryTempUpload:
		return c.retryTempUpload(ctx, entityID, payload)
	default:
		return fmt.Errorf("unknown retry kind: %s", kind)
	}
}

func (c *Container) retryBookingSubmit(ctx context.Context, entityID string) error {
	var snap domain.Booking
	var found bool
	_ = c.Store.View(func(v *store.View) error {
		if b := v.Booking(entityID); b != nil {
			snap = *b
			found = true
		}
		return nil
	})
	if !found {
		return domain.ErrBookingNotFound
	}
	if err := c.Gateway.PublishBooking(ctx, snap); err != nil {
		return err
	}
	return c.Store.Mutate(func(m *store.Mutation) error {
		b := m.Booking(entityID)
		if b == nil {
			return domain.ErrBookingNotFound
		}
		if b.Status == domain.BookingDraft {
			if err := b.Submit(m.Clock().Now()); err != nil {
				return err
			}
			audit(m, "booking", b.ID, "submitted", "system", "booking submitted via automated retry", "")
		}
		return nil
	})
}

func (c *Container) retryTempUpload(ctx context.Context, entityID string, payload []byte) error {
	var r domain.TemperatureReading
	if err := json.Unmarshal(payload, &r); err != nil {
		return fmt.Errorf("decode reading payload: %w", err)
	}
	if err := c.Gateway.PublishReading(ctx, r); err != nil {
		return err
	}
	return c.Store.Mutate(func(m *store.Mutation) error {
		if readingExists(m, r.ID) {
			return nil
		}
		return applyReading(m, r)
	})
}
