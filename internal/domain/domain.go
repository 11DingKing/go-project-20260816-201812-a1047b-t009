// Package domain defines the core business entities, value objects and state
// machines for the cold-chain freight forwarding scheduling platform.
//
// The model is deliberately self-contained: it has no dependency on storage,
// transport or external services so that it can be exercised in isolation.
package domain

import (
	"errors"
	"fmt"
	"sync/atomic"
	"time"
)

// Clock abstracts the wall clock so that time-sensitive workflows (slot lease
// expiry, temperature SLAs, retry backoff) can be tested deterministically
// without sleeping.
type Clock interface {
	Now() time.Time
}

// RealClock returns the actual system time.
type RealClock struct{}

func (RealClock) Now() time.Time { return time.Now() }

// FakeClock is a controllable clock used by tests. It is safe for concurrent
// use because the workers read it while holding the store lock.
type FakeClock struct {
	t time.Time
}

func NewFakeClock(t time.Time) *FakeClock { return &FakeClock{t: t} }

func (c *FakeClock) Now() time.Time { return c.t }

func (c *FakeClock) Advance(d time.Duration) { c.t = c.t.Add(d) }

func (c *FakeClock) Set(t time.Time) { c.t = t }

var idCounter uint64

// NewID returns a process-unique identifier with the given prefix.
func NewID(prefix string) string {
	n := atomic.AddUint64(&idCounter, 1)
	return fmt.Sprintf("%s-%d-%d", prefix, time.Now().UnixNano(), n)
}

// Domain errors. They are sentinel values so callers can use errors.Is.
var (
	ErrNotFound              = errors.New("entity not found")
	ErrVoyageNotFound        = errors.New("voyage not found")
	ErrBookingNotFound       = errors.New("booking not found")
	ErrBatchNotFound         = errors.New("cargo batch not found")
	ErrPolicyNotFound        = errors.New("insurance policy not found")
	ErrPortCallNotFound      = errors.New("port call not found")
	ErrInvalidTransition     = errors.New("invalid state transition")
	ErrSlotNotLocked         = errors.New("slot not locked")
	ErrLockDeadlineExceeded  = errors.New("slot lock deadline exceeded")
	ErrInsuranceNotCompliant = errors.New("insurance policy not compliant")
	ErrPolicyExists          = errors.New("insurance policy already exists for voyage")
	ErrAlarmSLABreached      = errors.New("temperature alarm SLA breached")
	ErrAlreadyManualReview   = errors.New("monitor already in manual review")
)
