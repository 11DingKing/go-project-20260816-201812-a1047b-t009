package transport

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coldchain/freight-dispatch/internal/domain"
	"github.com/coldchain/freight-dispatch/internal/service"
	"github.com/coldchain/freight-dispatch/internal/store"
	"github.com/coldchain/freight-dispatch/internal/worker"
)

func newServer(t *testing.T) (*Server, *service.Container, *domain.FakeClock) {
	t.Helper()
	clock := domain.NewFakeClock(time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC))
	st, _ := store.New(clock, "")
	svc := service.NewContainer(st, service.NopGateway{}, domain.RetryConfig{Interval: time.Minute, MaxAttempts: 3})
	return New(svc, worker.NewScheduler()), svc, clock
}

func doRequest(t *testing.T, method, url string, body any, headers ...string) (int, []byte) {
	t.Helper()
	var r io.Reader
	if body != nil {
		buf, _ := json.Marshal(body)
		r = bytes.NewReader(buf)
	}
	req, err := http.NewRequest(method, url, r)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func TestHTTPVoyageBookingIdempotency(t *testing.T) {
	s, _, clock := newServer(t)
	srv := httptest.NewServer(s)
	defer srv.Close()
	dep := clock.Now().Add(48 * time.Hour).Unix()
	eta := clock.Now().Add(96 * time.Hour).Unix()
	status, body := doRequest(t, "POST", srv.URL+"/voyages", map[string]any{"name": "Arctic Express", "route": "CN-EU", "departure_at": dep, "eta": eta, "total_slots": 2})
	if status != http.StatusOK {
		t.Fatalf("create voyage: %d %s", status, body)
	}
	var vy domain.Voyage
	json.Unmarshal(body, &vy)
	if vy.ID == "" {
		t.Fatal("expected voyage id")
	}
	status, body = doRequest(t, "POST", srv.URL+"/bookings", map[string]any{"voyage_id": vy.ID, "cargo_owner_id": "o1", "credit_rating": 5}, "Idempotency-Key", "k1")
	if status != http.StatusOK {
		t.Fatalf("create booking: %d %s", status, body)
	}
	var bk domain.Booking
	json.Unmarshal(body, &bk)
	if bk.Status != domain.BookingDraft {
		t.Fatalf("expected draft, got %s", bk.Status)
	}
	_, body2 := doRequest(t, "POST", srv.URL+"/bookings", map[string]any{"voyage_id": vy.ID, "cargo_owner_id": "o1", "credit_rating": 5}, "Idempotency-Key", "k1")
	var bk2 domain.Booking
	json.Unmarshal(body2, &bk2)
	if bk2.ID != bk.ID {
		t.Fatal("idempotency should return the same booking id")
	}
}

func TestHTTPNotFound(t *testing.T) {
	s, _, _ := newServer(t)
	srv := httptest.NewServer(s)
	defer srv.Close()
	status, _ := doRequest(t, "GET", srv.URL+"/bookings/nope", nil)
	if status != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", status)
	}
}

func TestHTTPBookingDepartFlow(t *testing.T) {
	s, _, clock := newServer(t)
	srv := httptest.NewServer(s)
	defer srv.Close()
	dep := clock.Now().Add(48 * time.Hour)
	eta := clock.Now().Add(96 * time.Hour)
	_, body := doRequest(t, "POST", srv.URL+"/voyages", map[string]any{"name": "V", "route": "R", "departure_at": dep.Unix(), "eta": eta.Unix(), "total_slots": 2})
	var vy domain.Voyage
	json.Unmarshal(body, &vy)
	_, body = doRequest(t, "POST", srv.URL+"/bookings", map[string]any{"voyage_id": vy.ID, "cargo_owner_id": "o1", "credit_rating": 5}, "Idempotency-Key", "kb1")
	var bk domain.Booking
	json.Unmarshal(body, &bk)
	doRequest(t, "POST", srv.URL+"/bookings/"+bk.ID+"/submit", nil)
	doRequest(t, "POST", srv.URL+"/bookings/"+bk.ID+"/confirm", nil)
	doRequest(t, "POST", srv.URL+"/bookings/"+bk.ID+"/lock", nil)

	status, _ := doRequest(t, "POST", srv.URL+"/bookings/"+bk.ID+"/depart", nil)
	if status != http.StatusConflict {
		t.Fatalf("expected depart blocked by insurance (409), got %d", status)
	}
	doRequest(t, "POST", srv.URL+"/voyages/"+vy.ID+"/insurance", map[string]any{"specialist_id": "s", "insured_amount": 1000})
	doRequest(t, "POST", srv.URL+"/voyages/"+vy.ID+"/insurance/effective", map[string]any{"effective_at": dep.Add(-25 * time.Hour).Unix()})

	clock.Advance(49 * time.Hour)
	status, _ = doRequest(t, "POST", srv.URL+"/bookings/"+bk.ID+"/depart", nil)
	if status != http.StatusOK {
		t.Fatalf("expected depart success with compliant insurance, got %d", status)
	}
}

func TestHTTPRecordReadingBreach(t *testing.T) {
	s, _, clock := newServer(t)
	srv := httptest.NewServer(s)
	defer srv.Close()
	dep := clock.Now().Add(48 * time.Hour)
	_, body := doRequest(t, "POST", srv.URL+"/voyages", map[string]any{"name": "V", "route": "R", "departure_at": dep.Unix(), "eta": dep.Add(48 * time.Hour).Unix(), "total_slots": 2})
	var vy domain.Voyage
	json.Unmarshal(body, &vy)
	status, body := doRequest(t, "POST", srv.URL+"/cargo-batches", map[string]any{"voyage_id": vy.ID, "cargo_owner_id": "o1", "type": domain.CargoPowerBattery}, "Idempotency-Key", "cb1")
	if status != http.StatusOK {
		t.Fatalf("create batch: %d %s", status, body)
	}
	var cb domain.CargoBatch
	json.Unmarshal(body, &cb)
	status, _ = doRequest(t, "POST", srv.URL+"/cargo-batches/"+cb.ID+"/readings", map[string]any{"value": 45.0, "recorded_at": clock.Now().Unix()}, "Idempotency-Key", "r1")
	if status != http.StatusOK {
		t.Fatalf("record reading: %d", status)
	}
	_, body = doRequest(t, "GET", srv.URL+"/cargo-batches/"+cb.ID+"/monitor", nil)
	var res struct {
		Monitor *domain.TempMonitor `json:"monitor"`
	}
	json.Unmarshal(body, &res)
	if res.Monitor == nil || res.Monitor.Status != domain.TempBreached {
		t.Fatalf("expected breached monitor, got %+v", res.Monitor)
	}
	if res.Monitor.AlarmRaisedAt.IsZero() {
		t.Fatal("expected alarm raised within 10-minute SLA")
	}
}
