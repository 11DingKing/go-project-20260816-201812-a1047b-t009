package domain

import (
	"errors"
	"time"
)

// BerthDeviationThreshold is the six-hour tolerance: a berth time-window
// deviation beyond this forces automatic rescheduling of subsequent nodes.
const BerthDeviationThreshold = 6 * time.Hour

// PortCallStatus reflects the state of a port arrival node.
type PortCallStatus string

const (
	PortPlanned     PortCallStatus = "planned"
	PortBerthed     PortCallStatus = "berthed"
	PortDeviated    PortCallStatus = "deviated"
	PortRescheduled PortCallStatus = "rescheduled"
)

// PortCall is a single arrival/berth node in a voyage's port plan.
type PortCall struct {
	ID               string         `json:"id"`
	VoyageID         string         `json:"voyage_id"`
	PortID           string         `json:"port_id"`
	Sequence         int            `json:"sequence"`
	ScheduledBerthAt time.Time      `json:"scheduled_berth_at"`
	ActualBerthAt    time.Time      `json:"actual_berth_at"`
	Status           PortCallStatus `json:"status"`
	Deviation        time.Duration  `json:"deviation"`
	RescheduledAt    time.Time      `json:"rescheduled_at"`
	RescheduleReason string         `json:"reschedule_reason"`
}

// NewPortCall constructs a planned port call.
func NewPortCall(id, voyageID, portID string, sequence int, scheduled time.Time) (*PortCall, error) {
	if id == "" || voyageID == "" || portID == "" {
		return nil, errors.New("port call id, voyage and port are required")
	}
	if sequence <= 0 {
		return nil, errors.New("sequence must be positive")
	}
	return &PortCall{
		ID:               id,
		VoyageID:         voyageID,
		PortID:           portID,
		Sequence:         sequence,
		ScheduledBerthAt: scheduled,
		Status:           PortPlanned,
	}, nil
}

// RecordActual records the actual berth time and computes the deviation. It
// returns whether the deviation exceeds the six-hour threshold, requiring
// rescheduling of subsequent nodes.
func (p *PortCall) RecordActual(actual time.Time) (needsReschedule bool) {
	p.ActualBerthAt = actual
	dev := actual.Sub(p.ScheduledBerthAt)
	if dev < 0 {
		dev = -dev
	}
	p.Deviation = dev
	if dev > BerthDeviationThreshold {
		p.Status = PortDeviated
		return true
	}
	p.Status = PortBerthed
	return false
}

// Reschedule shifts the scheduled berth time by the given delta and marks the
// node as rescheduled.
func (p *PortCall) Reschedule(delta time.Duration, now time.Time, reason string) {
	p.ScheduledBerthAt = p.ScheduledBerthAt.Add(delta)
	p.Status = PortRescheduled
	p.RescheduledAt = now
	p.RescheduleReason = reason
}

// PortPlan is the ordered set of port calls for a voyage.
type PortPlan struct {
	VoyageID  string
	PortCalls []*PortCall
}

// NewPortPlan constructs an empty plan for a voyage.
func NewPortPlan(voyageID string) *PortPlan {
	return &PortPlan{VoyageID: voyageID}
}

// Add appends a port call, keeping the plan ordered by sequence.
func (p *PortPlan) Add(pc *PortCall) {
	p.PortCalls = append(p.PortCalls, pc)
}

// Sorted returns the port calls ordered by sequence.
func (p *PortPlan) Sorted() []*PortCall {
	out := make([]*PortCall, len(p.PortCalls))
	copy(out, p.PortCalls)
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].Sequence < out[j-1].Sequence; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// RescheduleAfter shifts every node after the given sequence by the deviation
// recorded on the deviating node. The delta is the signed deviation so a late
// berth pushes subsequent nodes later.
func (p *PortPlan) RescheduleAfter(fromSequence int, now time.Time) []*PortCall {
	var deviating *PortCall
	for _, pc := range p.PortCalls {
		if pc.Sequence == fromSequence {
			deviating = pc
			break
		}
	}
	if deviating == nil || deviating.Status != PortDeviated {
		return nil
	}
	delta := deviating.ActualBerthAt.Sub(deviating.ScheduledBerthAt)
	shifted := make([]*PortCall, 0)
	for _, pc := range p.Sorted() {
		if pc.Sequence > fromSequence {
			pc.Reschedule(delta, now, "auto reschedule after berth deviation")
			shifted = append(shifted, pc)
		}
	}
	return shifted
}
