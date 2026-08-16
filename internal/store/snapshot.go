package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"

	"github.com/coldchain/freight-dispatch/internal/domain"
)

var errNoSnapshot = errors.New("no snapshot file")

type snapshotData struct {
	Voyages       map[string]*domain.Voyage      `json:"voyages"`
	Bookings      map[string]*domain.Booking     `json:"bookings"`
	Boards        map[string]*domain.SlotBoard   `json:"boards"`
	Batches       map[string]*domain.CargoBatch  `json:"batches"`
	Monitors      map[string]*domain.TempMonitor `json:"monitors"`
	Readings      []domain.TemperatureReading    `json:"readings"`
	Policies      map[string]*domain.Policy      `json:"policies"`
	PortPlans     map[string]*domain.PortPlan    `json:"port_plans"`
	Audit         []domain.AuditEntry            `json:"audit"`
	Retries       map[string]*domain.RetryJob    `json:"retries"`
	Notifications []domain.Notification          `json:"notifications"`
	Idem          map[string]string              `json:"idem"`
}

var snapshotSeq uint64

func saveSnapshot(path string, data *snapshotData) error {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	buf, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	seq := atomic.AddUint64(&snapshotSeq, 1)
	tmp := path + ".tmp." + itoa(seq)
	if err := os.WriteFile(tmp, buf, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (s *Store) load(path string) error {
	buf, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return errNoSnapshot
		}
		return err
	}
	var data snapshotData
	if err := json.Unmarshal(buf, &data); err != nil {
		return err
	}
	if data.Voyages != nil {
		s.voyages = data.Voyages
	}
	if data.Bookings != nil {
		s.bookings = data.Bookings
	}
	if data.Boards != nil {
		s.boards = data.Boards
	}
	if data.Batches != nil {
		s.batches = data.Batches
	}
	if data.Monitors != nil {
		s.monitors = data.Monitors
	}
	s.readings = data.Readings
	if data.Policies != nil {
		s.policies = data.Policies
	}
	if data.PortPlans != nil {
		s.portPlans = data.PortPlans
	}
	s.audit = data.Audit
	if data.Retries != nil {
		s.retries = data.Retries
	}
	s.notifications = data.Notifications
	if data.Idem != nil {
		s.idem = data.Idem
	}
	return nil
}

func itoa(n uint64) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
