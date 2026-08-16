package domain

import (
	"errors"
	"time"
)

// Default temperature envelope for cold-chain cargo in degrees Celsius.
const (
	DefaultMinTemp        = -5.0
	DefaultMaxTemp        = 40.0
	AlarmSLA              = 10 * time.Minute
	InterruptionThreshold = 30 * time.Minute
)

// CargoType enumerates the high-value temperature-sensitive goods handled.
type CargoType string

const (
	CargoEnergyStorageCabinet CargoType = "energy_storage_cabinet"
	CargoPowerBattery         CargoType = "power_battery"
	CargoPharma               CargoType = "pharma"
)

// CargoBatch is a shipment of temperature-sensitive goods attached to a voyage.
type CargoBatch struct {
	ID           string    `json:"id"`
	VoyageID     string    `json:"voyage_id"`
	BookingID    string    `json:"booking_id"`
	CargoOwnerID string    `json:"cargo_owner_id"`
	Type         CargoType `json:"type"`
	Description  string    `json:"description"`
	MinTemp      float64   `json:"min_temp"`
	MaxTemp      float64   `json:"max_temp"`
	CreatedAt    time.Time `json:"created_at"`
}

// NewCargoBatch constructs a batch, defaulting the temperature envelope to the
// platform-wide -5C..40C range when not specified.
func NewCargoBatch(id, voyageID, bookingID, cargoOwnerID string, t CargoType, desc string, min, max float64, now time.Time) (*CargoBatch, error) {
	if id == "" || voyageID == "" {
		return nil, errors.New("batch id and voyage are required")
	}
	if min >= max {
		min, max = DefaultMinTemp, DefaultMaxTemp
	}
	return &CargoBatch{
		ID:           id,
		VoyageID:     voyageID,
		BookingID:    bookingID,
		CargoOwnerID: cargoOwnerID,
		Type:         t,
		Description:  desc,
		MinTemp:      min,
		MaxTemp:      max,
		CreatedAt:    now,
	}, nil
}

// Contains reports whether a temperature value is within the allowed envelope.
func (b *CargoBatch) Contains(value float64) bool {
	return value >= b.MinTemp && value <= b.MaxTemp
}

// TemperatureReading is a single telemetry sample for a cargo batch.
type TemperatureReading struct {
	ID           string    `json:"id"`
	CargoBatchID string    `json:"cargo_batch_id"`
	Value        float64   `json:"value"`
	RecordedAt   time.Time `json:"recorded_at"`
	ReceivedAt   time.Time `json:"received_at"`
	Breached     bool      `json:"breached"`
	Raw          []byte    `json:"raw"`
}

// TempMonitorStatus reflects the operational state of a batch's telemetry.
type TempMonitorStatus string

const (
	TempNormal       TempMonitorStatus = "normal"
	TempBreached     TempMonitorStatus = "breached"
	TempInterrupted  TempMonitorStatus = "interrupted"
	TempManualReview TempMonitorStatus = "manual_review"
)

// TempMonitor tracks the live thermal state of a cargo batch.
type TempMonitor struct {
	CargoBatchID       string            `json:"cargo_batch_id"`
	MinTemp            float64           `json:"min_temp"`
	MaxTemp            float64           `json:"max_temp"`
	LastReadingAt      time.Time         `json:"last_reading_at"`
	LastValue          float64           `json:"last_value"`
	Status             TempMonitorStatus `json:"status"`
	BreachDetectedAt   time.Time         `json:"breach_detected_at"`
	AlarmRaisedAt      time.Time         `json:"alarm_raised_at"`
	AlarmSLADeadline   time.Time         `json:"alarm_sla_deadline"`
	InterruptionSince  time.Time         `json:"interruption_since"`
	ManualReviewAt     time.Time         `json:"manual_review_at"`
	ManualReviewReason string            `json:"manual_review_reason"`
	ReviewedBy         string            `json:"reviewed_by"`
}

// NewTempMonitor creates a monitor for a batch.
func NewTempMonitor(b *CargoBatch) *TempMonitor {
	return &TempMonitor{
		CargoBatchID: b.ID,
		MinTemp:      b.MinTemp,
		MaxTemp:      b.MaxTemp,
		Status:       TempNormal,
	}
}

// RecordReading ingests a reading, updating the last-reading clock and, when the
// value is out of range, opening a breach with a 10-minute alarm SLA deadline.
func (m *TempMonitor) RecordReading(r TemperatureReading, batch *CargoBatch, now time.Time) {
	m.LastReadingAt = r.RecordedAt
	m.LastValue = r.Value
	// A fresh reading clears a prior interruption.
	if m.Status == TempInterrupted {
		m.Status = TempNormal
		m.InterruptionSince = time.Time{}
	}
	if !batch.Contains(r.Value) {
		r.Breached = true
		if m.Status != TempBreached && m.Status != TempManualReview {
			m.Status = TempBreached
			m.BreachDetectedAt = r.RecordedAt
			m.AlarmSLADeadline = r.RecordedAt.Add(AlarmSLA)
		}
	} else if m.Status == TempBreached {
		// Value back in range: clear the active breach (alarm remains recorded).
		m.Status = TempNormal
	}
}

// RaiseAlarm records that an out-of-range alarm has been raised. It is
// idempotent.
func (m *TempMonitor) RaiseAlarm(now time.Time) bool {
	if m.Status != TempBreached && m.Status != TempManualReview {
		return false
	}
	if !m.AlarmRaisedAt.IsZero() {
		return false
	}
	m.AlarmRaisedAt = now
	return true
}

// AlarmOverdue reports whether the 10-minute SLA for raising an alarm has
// passed without the alarm being raised.
func (m *TempMonitor) AlarmOverdue(now time.Time) bool {
	if m.AlarmRaisedAt.IsZero() && !m.AlarmSLADeadline.IsZero() {
		return now.After(m.AlarmSLADeadline)
	}
	return false
}

// CheckInterruption flags the monitor as interrupted when no reading has
// arrived for more than 30 minutes.
func (m *TempMonitor) CheckInterruption(now time.Time) bool {
	if m.LastReadingAt.IsZero() || m.Status == TempManualReview {
		return false
	}
	if now.Sub(m.LastReadingAt) > InterruptionThreshold {
		if m.Status != TempInterrupted {
			m.Status = TempInterrupted
			m.InterruptionSince = m.LastReadingAt.Add(InterruptionThreshold)
		}
		return true
	}
	return false
}

// MoveToManualReview transfers the monitor to manual review, recording the
// reason. Temperature data interruption beyond 30 minutes triggers this.
func (m *TempMonitor) MoveToManualReview(reason, reviewer string, now time.Time) error {
	if m.Status == TempManualReview {
		return ErrAlreadyManualReview
	}
	m.Status = TempManualReview
	m.ManualReviewAt = now
	m.ManualReviewReason = reason
	m.ReviewedBy = reviewer
	return nil
}

// AcknowledgeBreach closes a breach after human confirmation.
func (m *TempMonitor) AcknowledgeBreach(reviewer string, now time.Time) error {
	if m.Status != TempBreached && m.Status != TempManualReview {
		return ErrInvalidTransition
	}
	m.Status = TempNormal
	m.ReviewedBy = reviewer
	m.ManualReviewReason = ""
	return nil
}
