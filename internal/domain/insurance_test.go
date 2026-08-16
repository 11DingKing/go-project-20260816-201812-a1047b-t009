package domain

import (
	"testing"
	"time"
)

func TestPolicyCompliantWhenEffectiveInTime(t *testing.T) {
	dep := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	p, _ := NewPolicy("pol1", "vy1", "bk1", "spec", 100000, time.Now(), "")
	if err := p.MakeEffective(dep.Add(-25 * time.Hour)); err != nil {
		t.Fatalf("effective: %v", err)
	}
	if !p.IsCompliant(dep) {
		t.Fatal("expected compliant when effective 25h before sailing")
	}
}

func TestPolicyNonCompliantWhenLate(t *testing.T) {
	dep := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	p, _ := NewPolicy("pol1", "vy1", "bk1", "spec", 100000, time.Now(), "")
	if err := p.MakeEffective(dep.Add(-10 * time.Hour)); err != nil {
		t.Fatalf("effective: %v", err)
	}
	if p.IsCompliant(dep) {
		t.Fatal("expected non-compliant when effective only 10h before sailing")
	}
}

func TestPolicyFreezeAfterLeadTime(t *testing.T) {
	dep := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	p, _ := NewPolicy("pol1", "vy1", "bk1", "spec", 100000, time.Now(), "")
	required := p.RequiredEffectiveBy(dep)
	if p.ShouldFreeze(dep, required.Add(-time.Minute)) {
		t.Fatal("should not freeze before the 24h lead time")
	}
	if !p.ShouldFreeze(dep, required.Add(time.Minute)) {
		t.Fatal("should freeze after the 24h lead time without being effective")
	}
	if err := p.Freeze("not effective 24h before sailing", required.Add(time.Minute)); err != nil {
		t.Fatalf("freeze: %v", err)
	}
	if p.Status != PolicyFrozen {
		t.Fatalf("expected frozen, got %s", p.Status)
	}
	if err := p.Freeze("again", required.Add(time.Minute)); err != nil {
		t.Fatalf("idempotent freeze: %v", err)
	}
}
