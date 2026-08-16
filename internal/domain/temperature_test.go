package domain

import (
	"testing"
	"time"
)

func newTestBatch(t *testing.T) *CargoBatch {
	t.Helper()
	b, err := NewCargoBatch("cb1", "vy1", "bk1", "o1", CargoPowerBattery, "batteries", 0, 0, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestRecordReadingNormalStaysNormal(t *testing.T) {
	batch := newTestBatch(t)
	m := NewTempMonitor(batch)
	now := time.Now()
	m.RecordReading(TemperatureReading{CargoBatchID: "cb1", Value: 20, RecordedAt: now}, batch, now)
	if m.Status != TempNormal {
		t.Fatalf("expected normal, got %s", m.Status)
	}
	if !m.AlarmRaisedAt.IsZero() {
		t.Fatal("no alarm expected for in-range reading")
	}
}

func TestRecordReadingBreachRaisesAlarmWithinSLA(t *testing.T) {
	batch := newTestBatch(t)
	m := NewTempMonitor(batch)
	now := time.Now()
	m.RecordReading(TemperatureReading{CargoBatchID: "cb1", Value: 45, RecordedAt: now}, batch, now)
	if m.Status != TempBreached {
		t.Fatalf("expected breached, got %s", m.Status)
	}
	if !m.AlarmSLADeadline.Equal(now.Add(AlarmSLA)) {
		t.Fatalf("SLA deadline mismatch: %v", m.AlarmSLADeadline)
	}
	if !m.RaiseAlarm(now.Add(2 * time.Minute)) {
		t.Fatal("alarm should be raised")
	}
	if m.AlarmRaisedAt.After(m.AlarmSLADeadline) {
		t.Fatal("alarm raised after SLA deadline")
	}
}

func TestCheckInterruptionMovesToManualReview(t *testing.T) {
	batch := newTestBatch(t)
	m := NewTempMonitor(batch)
	now := time.Now()
	m.RecordReading(TemperatureReading{CargoBatchID: "cb1", Value: 20, RecordedAt: now}, batch, now)
	later := now.Add(31 * time.Minute)
	if !m.CheckInterruption(later) {
		t.Fatal("expected interruption detected after 30 minutes")
	}
	if m.Status != TempInterrupted {
		t.Fatalf("expected interrupted, got %s", m.Status)
	}
	if err := m.MoveToManualReview("temperature data interrupted for more than 30 minutes", "specialist", later); err != nil {
		t.Fatalf("manual review: %v", err)
	}
	if m.Status != TempManualReview || m.ManualReviewReason == "" {
		t.Fatalf("expected manual review with reason, got %s/%q", m.Status, m.ManualReviewReason)
	}
}

func TestAlarmOverdueAfterSLA(t *testing.T) {
	batch := newTestBatch(t)
	m := NewTempMonitor(batch)
	now := time.Now()
	m.RecordReading(TemperatureReading{CargoBatchID: "cb1", Value: -10, RecordedAt: now}, batch, now)
	if m.AlarmOverdue(now.Add(time.Minute)) {
		t.Fatal("should not be overdue before SLA")
	}
	if !m.AlarmOverdue(now.Add(AlarmSLA + time.Minute)) {
		t.Fatal("expected overdue after SLA")
	}
}
