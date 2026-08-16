// Package store provides an in-memory, lock-protected repository with a JSON
// file snapshot. It is the single source of truth for all aggregates and
// serialises every mutation so concurrent workflows observe a consistent state.
package store

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/coldchain/freight-dispatch/internal/domain"
)

// Store is the concurrency boundary for the platform. All reads go through View
// (RLock) and all writes through Mutate (Lock); compound operations performed
// inside a single Mutate closure are atomic.
type Store struct {
	mu           sync.RWMutex
	clock        domain.Clock
	snapshotPath string
	dirty        bool

	voyages       map[string]*domain.Voyage
	bookings      map[string]*domain.Booking
	boards        map[string]*domain.SlotBoard
	batches       map[string]*domain.CargoBatch
	monitors      map[string]*domain.TempMonitor
	readings      []domain.TemperatureReading
	policies      map[string]*domain.Policy
	portPlans     map[string]*domain.PortPlan
	audit         []domain.AuditEntry
	retries       map[string]*domain.RetryJob
	notifications []domain.Notification
	idem          map[string]string
}

// New constructs a store. If snapshotPath is non-empty and a snapshot exists,
// it is loaded on startup.
func New(clock domain.Clock, snapshotPath string) (*Store, error) {
	s := &Store{
		clock:        clock,
		snapshotPath: snapshotPath,
		voyages:      map[string]*domain.Voyage{},
		bookings:     map[string]*domain.Booking{},
		boards:       map[string]*domain.SlotBoard{},
		batches:      map[string]*domain.CargoBatch{},
		monitors:     map[string]*domain.TempMonitor{},
		policies:     map[string]*domain.Policy{},
		portPlans:    map[string]*domain.PortPlan{},
		retries:      map[string]*domain.RetryJob{},
		idem:         map[string]string{},
	}
	if snapshotPath != "" {
		if err := s.load(snapshotPath); err != nil && !errors.Is(err, errNoSnapshot) {
			return nil, fmt.Errorf("load snapshot: %w", err)
		}
	}
	return s, nil
}

// Clock returns the store's clock.
func (s *Store) Clock() domain.Clock { return s.clock }

// View runs fn under a read lock with access to a read-only snapshot of state.
func (s *Store) View(fn func(*View) error) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return fn(&View{s: s})
}

// Mutate runs fn under a write lock with read/write access. If fn returns an
// error no dirty flag is set, but partial mutations are not rolled back:
// callers must validate preconditions before mutating.
func (s *Store) Mutate(fn func(*Mutation) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := fn(&Mutation{&View{s: s}}); err != nil {
		return err
	}
	s.dirty = true
	return nil
}

// Snapshot persists state to disk if there are pending changes.
func (s *Store) Snapshot() error {
	s.mu.Lock()
	dirty := s.dirty
	s.dirty = false
	path := s.snapshotPath
	data := snapshotData{
		Voyages:       s.voyages,
		Bookings:      s.bookings,
		Boards:        s.boards,
		Batches:       s.batches,
		Monitors:      s.monitors,
		Readings:      s.readings,
		Policies:      s.policies,
		PortPlans:     s.portPlans,
		Audit:         s.audit,
		Retries:       s.retries,
		Notifications: s.notifications,
		Idem:          s.idem,
	}
	s.mu.Unlock()
	if !dirty || path == "" {
		return nil
	}
	return saveSnapshot(path, &data)
}

// View exposes read-only accessors over the locked store.
type View struct {
	s *Store
}

func (v *View) Clock() domain.Clock { return v.s.clock }

func (v *View) Voyage(id string) *domain.Voyage           { return v.s.voyages[id] }
func (v *View) Booking(id string) *domain.Booking         { return v.s.bookings[id] }
func (v *View) Board(voyageID string) *domain.SlotBoard   { return v.s.boards[voyageID] }
func (v *View) Batch(id string) *domain.CargoBatch        { return v.s.batches[id] }
func (v *View) Monitor(id string) *domain.TempMonitor     { return v.s.monitors[id] }
func (v *View) Policy(id string) *domain.Policy           { return v.s.policies[id] }
func (v *View) PortPlan(voyageID string) *domain.PortPlan { return v.s.portPlans[voyageID] }
func (v *View) Retry(key string) *domain.RetryJob         { return v.s.retries[key] }

// VoyageBookings returns all bookings for a voyage.
func (v *View) VoyageBookings(voyageID string) []*domain.Booking {
	var out []*domain.Booking
	for _, b := range v.s.bookings {
		if b.VoyageID == voyageID {
			out = append(out, b)
		}
	}
	return out
}

// PolicyByVoyage returns the policy covering a voyage, if any.
func (v *View) PolicyByVoyage(voyageID string) *domain.Policy {
	return v.s.policies[voyageID]
}

// DueRetryJobs returns pending retry jobs ready at or before now.
func (v *View) DueRetryJobs(now time.Time) []*domain.RetryJob {
	var out []*domain.RetryJob
	for _, j := range v.s.retries {
		if j.IsDue(now) {
			out = append(out, j)
		}
	}
	return out
}

// Voyages returns all voyages.
func (v *View) Voyages() []*domain.Voyage {
	out := make([]*domain.Voyage, 0, len(v.s.voyages))
	for _, vy := range v.s.voyages {
		out = append(out, vy)
	}
	return out
}

// Boards returns all slot boards.
func (v *View) Boards() []*domain.SlotBoard {
	out := make([]*domain.SlotBoard, 0, len(v.s.boards))
	for _, b := range v.s.boards {
		out = append(out, b)
	}
	return out
}

// Monitors returns all temperature monitors.
func (v *View) Monitors() []*domain.TempMonitor {
	out := make([]*domain.TempMonitor, 0, len(v.s.monitors))
	for _, m := range v.s.monitors {
		out = append(out, m)
	}
	return out
}

// Policies returns all insurance policies.
func (v *View) Policies() []*domain.Policy {
	out := make([]*domain.Policy, 0, len(v.s.policies))
	for _, p := range v.s.policies {
		out = append(out, p)
	}
	return out
}

// Readings returns temperature readings for a batch.
func (v *View) Readings(batchID string) []domain.TemperatureReading {
	var out []domain.TemperatureReading
	for _, r := range v.s.readings {
		if r.CargoBatchID == batchID {
			out = append(out, r)
		}
	}
	return out
}

// Reading returns a reading by id, if present.
func (v *View) Reading(id string) *domain.TemperatureReading {
	for i := range v.s.readings {
		if v.s.readings[i].ID == id {
			return &v.s.readings[i]
		}
	}
	return nil
}

// HasReading reports whether a reading id has been ingested.
func (v *View) HasReading(id string) bool { return v.Reading(id) != nil }

// PortCallByID returns a port call and its owning plan by id.
func (v *View) PortCallByID(id string) (*domain.PortCall, *domain.PortPlan) {
	for _, plan := range v.s.portPlans {
		for _, pc := range plan.PortCalls {
			if pc.ID == id {
				return pc, plan
			}
		}
	}
	return nil, nil
}

// Audit returns audit entries for an entity.
func (v *View) Audit(entityType, entityID string) []domain.AuditEntry {
	var out []domain.AuditEntry
	for _, e := range v.s.audit {
		if e.EntityType == entityType && (entityID == "" || e.EntityID == entityID) {
			out = append(out, e)
		}
	}
	return out
}

// AuditAll returns the full audit trail.
func (v *View) AuditAll() []domain.AuditEntry {
	out := make([]domain.AuditEntry, len(v.s.audit))
	copy(out, v.s.audit)
	return out
}

// Notifications returns notifications, optionally filtered by target.
func (v *View) Notifications(target string) []domain.Notification {
	var out []domain.Notification
	for _, n := range v.s.notifications {
		if target == "" || n.Target == target {
			out = append(out, n)
		}
	}
	return out
}

// IdempotentEntity returns the entity id previously associated with a key, if any.
func (v *View) IdempotentEntity(key string) string {
	return v.s.idem[key]
}

// Mutation extends View with write accessors. It is only constructed by Mutate,
// so it always runs under the write lock.
type Mutation struct {
	*View
}

func (m *Mutation) NextID(prefix string) string { return domain.NewID(prefix) }

func (m *Mutation) PutVoyage(v *domain.Voyage)         { m.s.voyages[v.ID] = v }
func (m *Mutation) PutBooking(b *domain.Booking)       { m.s.bookings[b.ID] = b }
func (m *Mutation) PutBatch(b *domain.CargoBatch)      { m.s.batches[b.ID] = b }
func (m *Mutation) PutMonitor(mon *domain.TempMonitor) { m.s.monitors[mon.CargoBatchID] = mon }
func (m *Mutation) PutPolicy(p *domain.Policy)         { m.s.policies[p.VoyageID] = p }
func (m *Mutation) PutRetry(j *domain.RetryJob)        { m.s.retries[j.Key] = j }
func (m *Mutation) PutPortPlan(p *domain.PortPlan)     { m.s.portPlans[p.VoyageID] = p }
func (m *Mutation) DeleteRetry(key string)             { delete(m.s.retries, key) }

func (m *Mutation) AppendReading(r domain.TemperatureReading) {
	m.s.readings = append(m.s.readings, r)
}

func (m *Mutation) AppendAudit(e domain.AuditEntry) {
	m.s.audit = append(m.s.audit, e)
}

func (m *Mutation) AppendNotification(n domain.Notification) {
	m.s.notifications = append(m.s.notifications, n)
}

// EnsureBoard returns the slot board for a voyage, creating it on first access.
func (m *Mutation) EnsureBoard(voyageID string, totalSlots int) *domain.SlotBoard {
	if b, ok := m.s.boards[voyageID]; ok {
		return b
	}
	b := domain.NewSlotBoard(voyageID, totalSlots)
	m.s.boards[voyageID] = b
	return b
}

// EnsurePortPlan returns the port plan for a voyage, creating it if absent.
func (m *Mutation) EnsurePortPlan(voyageID string) *domain.PortPlan {
	if p, ok := m.s.portPlans[voyageID]; ok {
		return p
	}
	p := domain.NewPortPlan(voyageID)
	m.s.portPlans[voyageID] = p
	return p
}

// MarkIdempotent associates an idempotency key with an entity id.
func (m *Mutation) MarkIdempotent(key, entityID string) {
	if key == "" {
		return
	}
	m.s.idem[key] = entityID
}

// AckNotification marks a notification acknowledged.
func (m *Mutation) AckNotification(id string) {
	for i := range m.s.notifications {
		if m.s.notifications[i].ID == id {
			m.s.notifications[i].Acknowledged = true
			return
		}
	}
}
