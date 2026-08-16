package domain

import (
	"testing"
	"time"
)

func TestRecordActualWithinTolerance(t *testing.T) {
	sched := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	pc, _ := NewPortCall("pc1", "vy1", "portA", 1, sched)
	needs := pc.RecordActual(sched.Add(3 * time.Hour))
	if needs {
		t.Fatal("should not need reschedule within 6h tolerance")
	}
	if pc.Status != PortBerthed {
		t.Fatalf("expected berthed, got %s", pc.Status)
	}
	if pc.Deviation != 3*time.Hour {
		t.Fatalf("expected 3h deviation, got %v", pc.Deviation)
	}
}

func TestRecordActualDeviationReschedulesSubsequent(t *testing.T) {
	base := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	plan := NewPortPlan("vy1")
	pc1, _ := NewPortCall("pc1", "vy1", "A", 1, base)
	pc2, _ := NewPortCall("pc2", "vy1", "B", 2, base.Add(24*time.Hour))
	pc3, _ := NewPortCall("pc3", "vy1", "C", 3, base.Add(48*time.Hour))
	plan.Add(pc1)
	plan.Add(pc3)
	plan.Add(pc2)
	needs := pc1.RecordActual(base.Add(8 * time.Hour))
	if !needs {
		t.Fatal("expected reschedule needed for 8h deviation")
	}
	if pc1.Status != PortDeviated {
		t.Fatal("expected deviated")
	}
	shifted := plan.RescheduleAfter(1, base.Add(8*time.Hour))
	if len(shifted) != 2 {
		t.Fatalf("expected 2 subsequent nodes shifted, got %d", len(shifted))
	}
	want := base.Add(24 * time.Hour).Add(8 * time.Hour)
	if !pc2.ScheduledBerthAt.Equal(want) {
		t.Fatalf("pc2 not shifted by 8h: got %v want %v", pc2.ScheduledBerthAt, want)
	}
	if pc2.Status != PortRescheduled {
		t.Fatal("pc2 should be rescheduled")
	}
}
