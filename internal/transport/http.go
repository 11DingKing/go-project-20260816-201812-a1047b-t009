// Package transport exposes the platform over HTTP using the standard library
// router. It is a thin adapter: request validation and state transitions live
// in the service and domain layers.
package transport

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/coldchain/freight-dispatch/internal/domain"
	"github.com/coldchain/freight-dispatch/internal/service"
	"github.com/coldchain/freight-dispatch/internal/store"
	"github.com/coldchain/freight-dispatch/internal/worker"
)

// Server wires the service container and background scheduler to HTTP handlers.
type Server struct {
	svc       *service.Container
	scheduler *worker.Scheduler
	handler   http.Handler
}

// New constructs a Server with a pre-built router.
func New(svc *service.Container, sched *worker.Scheduler) *Server {
	s := &Server{svc: svc, scheduler: sched}
	s.handler = s.buildRoutes()
	return s
}

// ServeHTTP routes requests through the configured mux.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

// Handler returns the configured HTTP mux.
func (s *Server) Handler() http.Handler { return s.handler }

func (s *Server) buildRoutes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.healthz)

	mux.HandleFunc("POST /voyages", s.createVoyage)
	mux.HandleFunc("GET /voyages/{id}", s.getVoyage)
	mux.HandleFunc("GET /voyages/{id}/slots", s.getSlots)

	mux.HandleFunc("POST /bookings", s.createBooking)
	mux.HandleFunc("GET /bookings/{id}", s.getBooking)
	mux.HandleFunc("POST /bookings/{id}/submit", s.submitBooking)
	mux.HandleFunc("POST /bookings/{id}/confirm", s.confirmBooking)
	mux.HandleFunc("POST /bookings/{id}/lock", s.lockBooking)
	mux.HandleFunc("POST /bookings/{id}/cancel", s.cancelBooking)
	mux.HandleFunc("POST /bookings/{id}/depart", s.departBooking)

	mux.HandleFunc("POST /cargo-batches", s.createBatch)
	mux.HandleFunc("POST /cargo-batches/{id}/readings", s.recordReading)
	mux.HandleFunc("GET /cargo-batches/{id}/monitor", s.getMonitor)

	mux.HandleFunc("POST /voyages/{id}/insurance", s.underwrite)
	mux.HandleFunc("POST /voyages/{id}/insurance/effective", s.makeEffective)
	mux.HandleFunc("GET /voyages/{id}/insurance", s.getInsurance)

	mux.HandleFunc("POST /voyages/{id}/port-calls", s.planPortCall)
	mux.HandleFunc("POST /port-calls/{id}/berth", s.recordBerth)
	mux.HandleFunc("GET /voyages/{id}/port-calls", s.getPortCalls)

	mux.HandleFunc("GET /audit", s.getAudit)
	mux.HandleFunc("GET /notifications", s.getNotifications)
	mux.HandleFunc("POST /admin/run-once", s.runOnce)
	return mux
}

func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

type createVoyageReq struct {
	Name        string `json:"name"`
	Route       string `json:"route"`
	DepartureAt int64  `json:"departure_at"`
	ETA         int64  `json:"eta"`
	TotalSlots  int    `json:"total_slots"`
}

func (s *Server) createVoyage(w http.ResponseWriter, r *http.Request) {
	req, err := decode[createVoyageReq](r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	v, err := s.svc.Voyage.Create(r.Context(), service.CreateVoyageCmd{
		Name:        req.Name,
		Route:       req.Route,
		DepartureAt: time.Unix(req.DepartureAt, 0),
		ETA:         time.Unix(req.ETA, 0),
		TotalSlots:  req.TotalSlots,
	})
	respond(w, v, err)
}

func (s *Server) getVoyage(w http.ResponseWriter, r *http.Request) {
	v, err := s.svc.Voyage.Get(r.Context(), r.PathValue("id"))
	respond(w, v, err)
}

func (s *Server) getSlots(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	avail, booked, total, waitlist, err := s.svc.Voyage.Slots(r.Context(), id)
	if err != nil {
		writeErr(w, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{
		"total": total, "booked": booked, "available": avail, "waitlist": waitlist,
	})
}

type createBookingReq struct {
	VoyageID     string `json:"voyage_id"`
	CargoOwnerID string `json:"cargo_owner_id"`
	CargoBatchID string `json:"cargo_batch_id"`
	CreditRating int    `json:"credit_rating"`
}

func (s *Server) createBooking(w http.ResponseWriter, r *http.Request) {
	req, err := decode[createBookingReq](r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	raw, _ := json.Marshal(req)
	b, err := s.svc.Booking.CreateDraft(r.Context(), service.CreateBookingCmd{
		VoyageID:       req.VoyageID,
		CargoOwnerID:   req.CargoOwnerID,
		CargoBatchID:   req.CargoBatchID,
		CreditRating:   req.CreditRating,
		IdempotencyKey: r.Header.Get("Idempotency-Key"),
		Raw:            raw,
		Draft:          raw,
	})
	respond(w, b, err)
}

func (s *Server) getBooking(w http.ResponseWriter, r *http.Request) {
	b, err := s.svc.Booking.Get(r.Context(), r.PathValue("id"))
	respond(w, b, err)
}

func (s *Server) submitBooking(w http.ResponseWriter, r *http.Request) {
	b, err := s.svc.Booking.Submit(r.Context(), r.PathValue("id"))
	respond(w, b, err)
}

func (s *Server) confirmBooking(w http.ResponseWriter, r *http.Request) {
	b, err := s.svc.Booking.Confirm(r.Context(), r.PathValue("id"))
	respond(w, b, err)
}

func (s *Server) lockBooking(w http.ResponseWriter, r *http.Request) {
	b, err := s.svc.Booking.CompleteLock(r.Context(), r.PathValue("id"))
	respond(w, b, err)
}

func (s *Server) cancelBooking(w http.ResponseWriter, r *http.Request) {
	b, err := s.svc.Booking.Cancel(r.Context(), r.PathValue("id"), "cancelled via api")
	respond(w, b, err)
}

func (s *Server) departBooking(w http.ResponseWriter, r *http.Request) {
	b, err := s.svc.Booking.Depart(r.Context(), r.PathValue("id"))
	respond(w, b, err)
}

type createBatchReq struct {
	VoyageID     string           `json:"voyage_id"`
	BookingID    string           `json:"booking_id"`
	CargoOwnerID string           `json:"cargo_owner_id"`
	Type         domain.CargoType `json:"type"`
	Description  string           `json:"description"`
	MinTemp      float64          `json:"min_temp"`
	MaxTemp      float64          `json:"max_temp"`
}

func (s *Server) createBatch(w http.ResponseWriter, r *http.Request) {
	req, err := decode[createBatchReq](r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	b, err := s.svc.Temp.CreateBatch(r.Context(), service.CreateBatchCmd{
		VoyageID:       req.VoyageID,
		BookingID:      req.BookingID,
		CargoOwnerID:   req.CargoOwnerID,
		Type:           req.Type,
		Description:    req.Description,
		MinTemp:        req.MinTemp,
		MaxTemp:        req.MaxTemp,
		IdempotencyKey: r.Header.Get("Idempotency-Key"),
	})
	respond(w, b, err)
}

type recordReadingReq struct {
	Value      float64 `json:"value"`
	RecordedAt int64   `json:"recorded_at"`
}

func (s *Server) recordReading(w http.ResponseWriter, r *http.Request) {
	req, err := decode[recordReadingReq](r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	raw, _ := json.Marshal(req)
	mon, err := s.svc.Temp.RecordReading(r.Context(), service.RecordReadingCmd{
		CargoBatchID:   r.PathValue("id"),
		Value:          req.Value,
		RecordedAt:     time.Unix(req.RecordedAt, 0),
		Raw:            raw,
		IdempotencyKey: r.Header.Get("Idempotency-Key"),
	})
	respond(w, mon, err)
}

func (s *Server) getMonitor(w http.ResponseWriter, r *http.Request) {
	mon, readings, err := s.svc.Temp.Monitor(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"monitor": mon, "readings": readings})
}

type underwriteReq struct {
	BookingID     string  `json:"booking_id"`
	SpecialistID  string  `json:"specialist_id"`
	InsuredAmount float64 `json:"insured_amount"`
}

func (s *Server) underwrite(w http.ResponseWriter, r *http.Request) {
	req, err := decode[underwriteReq](r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	p, err := s.svc.Insurance.Underwrite(r.Context(), service.UnderwriteCmd{
		VoyageID:       r.PathValue("id"),
		BookingID:      req.BookingID,
		SpecialistID:   req.SpecialistID,
		InsuredAmount:  req.InsuredAmount,
		IdempotencyKey: r.Header.Get("Idempotency-Key"),
	})
	respond(w, p, err)
}

type effectiveReq struct {
	EffectiveAt int64 `json:"effective_at"`
}

func (s *Server) makeEffective(w http.ResponseWriter, r *http.Request) {
	req, err := decode[effectiveReq](r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	p, err := s.svc.Insurance.MakeEffective(r.Context(), r.PathValue("id"), req.EffectiveAt)
	respond(w, p, err)
}

func (s *Server) getInsurance(w http.ResponseWriter, r *http.Request) {
	p, err := s.svc.Insurance.Get(r.Context(), r.PathValue("id"))
	respond(w, p, err)
}

type planPortCallReq struct {
	PortID           string `json:"port_id"`
	Sequence         int    `json:"sequence"`
	ScheduledBerthAt int64  `json:"scheduled_berth_at"`
}

func (s *Server) planPortCall(w http.ResponseWriter, r *http.Request) {
	req, err := decode[planPortCallReq](r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	pc, err := s.svc.Berth.PlanPortCall(r.Context(), service.PlanPortCallCmd{
		VoyageID:         r.PathValue("id"),
		PortID:           req.PortID,
		Sequence:         req.Sequence,
		ScheduledBerthAt: time.Unix(req.ScheduledBerthAt, 0),
	})
	respond(w, pc, err)
}

type berthReq struct {
	ActualBerthAt int64 `json:"actual_berth_at"`
}

func (s *Server) recordBerth(w http.ResponseWriter, r *http.Request) {
	req, err := decode[berthReq](r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	pc, shifted, err := s.svc.Berth.RecordActual(r.Context(), r.PathValue("id"), time.Unix(req.ActualBerthAt, 0))
	if err != nil {
		writeErr(w, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"port_call": pc, "rescheduled": shifted})
}

func (s *Server) getPortCalls(w http.ResponseWriter, r *http.Request) {
	pcs, err := s.svc.Berth.Plan(r.Context(), r.PathValue("id"))
	respond(w, pcs, err)
}

func (s *Server) getAudit(w http.ResponseWriter, r *http.Request) {
	entityType := r.URL.Query().Get("type")
	entityID := r.URL.Query().Get("id")
	var entries []domain.AuditEntry
	_ = s.svc.Store.View(func(v *store.View) error {
		entries = v.Audit(entityType, entityID)
		return nil
	})
	writeJSON(w, http.StatusOK, entries)
}

func (s *Server) getNotifications(w http.ResponseWriter, r *http.Request) {
	target := r.URL.Query().Get("target")
	var notifs []domain.Notification
	_ = s.svc.Store.View(func(v *store.View) error {
		notifs = v.Notifications(target)
		return nil
	})
	writeJSON(w, http.StatusOK, notifs)
}

func (s *Server) runOnce(w http.ResponseWriter, r *http.Request) {
	if err := s.scheduler.RunOnce(r.Context()); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func respond(w http.ResponseWriter, v any, err error) {
	if err != nil {
		writeErr(w, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func decode[T any](r *http.Request) (T, error) {
	var v T
	err := json.NewDecoder(r.Body).Decode(&v)
	return v, err
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func statusFor(err error) int {
	switch {
	case errors.Is(err, domain.ErrNotFound),
		errors.Is(err, domain.ErrVoyageNotFound),
		errors.Is(err, domain.ErrBookingNotFound),
		errors.Is(err, domain.ErrBatchNotFound),
		errors.Is(err, domain.ErrPolicyNotFound),
		errors.Is(err, domain.ErrPortCallNotFound):
		return http.StatusNotFound
	case errors.Is(err, domain.ErrInvalidTransition),
		errors.Is(err, domain.ErrSlotNotLocked),
		errors.Is(err, domain.ErrLockDeadlineExceeded),
		errors.Is(err, domain.ErrInsuranceNotCompliant),
		errors.Is(err, domain.ErrPolicyExists),
		errors.Is(err, domain.ErrAlreadyManualReview):
		return http.StatusConflict
	default:
		return http.StatusBadRequest
	}
}
