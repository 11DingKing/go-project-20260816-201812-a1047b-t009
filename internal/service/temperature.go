package service

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/coldchain/freight-dispatch/internal/domain"
	"github.com/coldchain/freight-dispatch/internal/store"
)

// TemperatureService orchestrates the cold-chain telemetry workflow.
type TemperatureService struct {
	c *Container
}

// CreateBatchCmd captures a cargo batch definition.
type CreateBatchCmd struct {
	VoyageID       string
	BookingID      string
	CargoOwnerID   string
	Type           domain.CargoType
	Description    string
	MinTemp        float64
	MaxTemp        float64
	IdempotencyKey string
}

// CreateBatch registers a cargo batch and its temperature monitor.
func (s *TemperatureService) CreateBatch(ctx context.Context, cmd CreateBatchCmd) (*domain.CargoBatch, error) {
	var out *domain.CargoBatch
	err := s.c.Store.Mutate(func(m *store.Mutation) error {
		if cmd.IdempotencyKey != "" {
			if id := m.IdempotentEntity(cmd.IdempotencyKey); id != "" {
				out = m.Batch(id)
				return nil
			}
		}
		if m.Voyage(cmd.VoyageID) == nil {
			return domain.ErrVoyageNotFound
		}
		b, err := domain.NewCargoBatch(m.NextID("cb"), cmd.VoyageID, cmd.BookingID, cmd.CargoOwnerID, cmd.Type, cmd.Description, cmd.MinTemp, cmd.MaxTemp, m.Clock().Now())
		if err != nil {
			return err
		}
		m.PutBatch(b)
		m.PutMonitor(domain.NewTempMonitor(b))
		m.MarkIdempotent(cmd.IdempotencyKey, b.ID)
		audit(m, "cargo_batch", b.ID, "batch_created", cmd.CargoOwnerID, "cargo batch registered", "")
		out = b
		return nil
	})
	return out, err
}

// RecordReadingCmd captures an incoming temperature telemetry sample.
type RecordReadingCmd struct {
	CargoBatchID   string
	Value          float64
	RecordedAt     time.Time
	Raw            []byte
	IdempotencyKey string
}

// RecordReading publishes telemetry to the downstream monitor and, on success,
// ingests it. A breach (out of -5C..40C) raises an alarm within the 10-minute
// SLA. On publish failure the raw payload is retained and a retry scheduled.
func (s *TemperatureService) RecordReading(ctx context.Context, cmd RecordReadingCmd) (*domain.TempMonitor, error) {
	var batch *domain.CargoBatch
	_ = s.c.Store.View(func(v *store.View) error {
		batch = v.Batch(cmd.CargoBatchID)
		return nil
	})
	if batch == nil {
		return nil, domain.ErrBatchNotFound
	}
	reading := domain.TemperatureReading{
		ID:           s.c.Store.Clock().Now().Format("20060102150405.000000000"),
		CargoBatchID: cmd.CargoBatchID,
		Value:        cmd.Value,
		RecordedAt:   cmd.RecordedAt,
		ReceivedAt:   s.c.Store.Clock().Now(),
		Breached:     !batch.Contains(cmd.Value),
		Raw:          cmd.Raw,
	}
	if cmd.IdempotencyKey != "" {
		reading.ID = cmd.IdempotencyKey
	}
	if err := s.c.Gateway.PublishReading(ctx, reading); err != nil {
		s.scheduleReadingRetry(reading, err)
		return nil, err
	}
	var out *domain.TempMonitor
	_ = s.c.Store.Mutate(func(m *store.Mutation) error {
		if readingExists(m, reading.ID) {
			out = m.Monitor(cmd.CargoBatchID)
			return nil
		}
		return applyReading(m, reading)
	})
	if out == nil {
		_ = s.c.Store.View(func(v *store.View) error {
			out = v.Monitor(cmd.CargoBatchID)
			return nil
		})
	}
	return out, nil
}

// AcknowledgeBreach clears an active breach after human confirmation.
func (s *TemperatureService) AcknowledgeBreach(ctx context.Context, batchID, reviewer string) (*domain.TempMonitor, error) {
	var out *domain.TempMonitor
	err := s.c.Store.Mutate(func(m *store.Mutation) error {
		mon := m.Monitor(batchID)
		if mon == nil {
			return domain.ErrBatchNotFound
		}
		now := m.Clock().Now()
		if err := mon.AcknowledgeBreach(reviewer, now); err != nil {
			return err
		}
		audit(m, "temp_monitor", batchID, "breach_acknowledged", reviewer, "temperature breach acknowledged", "")
		out = mon
		return nil
	})
	return out, err
}

// Monitor returns the live monitor for a batch.
func (s *TemperatureService) Monitor(ctx context.Context, batchID string) (*domain.TempMonitor, []domain.TemperatureReading, error) {
	var mon *domain.TempMonitor
	var readings []domain.TemperatureReading
	err := s.c.Store.View(func(v *store.View) error {
		mon = v.Monitor(batchID)
		if mon == nil {
			return domain.ErrBatchNotFound
		}
		readings = v.Readings(batchID)
		return nil
	})
	return mon, readings, err
}

func (s *TemperatureService) scheduleReadingRetry(r domain.TemperatureReading, cause error) {
	payload, err := json.Marshal(r)
	if err != nil {
		return
	}
	_ = s.c.Store.Mutate(func(m *store.Mutation) error {
		key := retryKey(domain.RetryTempUpload, r.ID)
		if m.Retry(key) != nil {
			return nil
		}
		job := domain.NewRetryJob(key, domain.RetryTempUpload, r.ID, payload, s.c.Retry, m.Clock().Now())
		job.LastError = cause.Error()
		m.PutRetry(job)
		audit(m, "temp_monitor", r.CargoBatchID, "upload_failed_retry_scheduled", "system", "reading publish failed; retry scheduled: "+cause.Error(), "")
		return nil
	})
}

// readingExists reports whether a reading id has already been ingested.
func readingExists(m *store.Mutation, id string) bool {
	return m.HasReading(id)
}

// applyReading ingests a reading, updates the monitor and, on breach, raises an
// alarm immediately to satisfy the 10-minute SLA.
func applyReading(m *store.Mutation, r domain.TemperatureReading) error {
	batch := m.Batch(r.CargoBatchID)
	if batch == nil {
		return domain.ErrBatchNotFound
	}
	mon := m.Monitor(r.CargoBatchID)
	if mon == nil {
		mon = domain.NewTempMonitor(batch)
		m.PutMonitor(mon)
	}
	now := m.Clock().Now()
	mon.RecordReading(r, batch, now)
	m.AppendReading(r)
	if r.Breached {
		if mon.RaiseAlarm(now) {
			audit(m, "temp_monitor", r.CargoBatchID, "alarm_raised", "system", fmt.Sprintf("temperature %.2f out of range; alarm raised within SLA", r.Value), "")
		}
	} else {
		audit(m, "temp_monitor", r.CargoBatchID, "reading_recorded", "system", fmt.Sprintf("reading %.2fC recorded", r.Value), "")
	}
	return nil
}
