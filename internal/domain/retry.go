package domain

import "time"

// RetryKind enumerates the operations that support automatic retry.
type RetryKind string

const (
	RetryBookingSubmit RetryKind = "booking_submit"
	RetryTempUpload    RetryKind = "temp_upload"
)

// RetryStatus reflects the state of a retryable operation.
type RetryStatus string

const (
	RetryPending   RetryStatus = "pending"
	RetrySucceeded RetryStatus = "succeeded"
	RetryFailed    RetryStatus = "failed"
	RetryNotified  RetryStatus = "notified"
)

// RetryConfig governs the failure-recovery behaviour for submissions and data
// uploads: the system retains the draft and raw payload, retries within the
// configured interval, and notifies a specialist after exhausting attempts.
type RetryConfig struct {
	Interval    time.Duration
	MaxAttempts int
}

// DefaultRetryConfig matches the three-minute retry window with a bounded
// number of attempts before specialist notification.
func DefaultRetryConfig() RetryConfig {
	return RetryConfig{Interval: 3 * time.Minute, MaxAttempts: 3}
}

// RetryJob retains the original payload of a failed submission or upload so it
// can be replayed. The raw payload and draft are preserved for auditability.
type RetryJob struct {
	Key         string      `json:"key"`
	Kind        RetryKind   `json:"kind"`
	EntityID    string      `json:"entity_id"`
	Payload     []byte      `json:"payload"`
	Attempts    int         `json:"attempts"`
	MaxAttempts int         `json:"max_attempts"`
	NextRetryAt time.Time   `json:"next_retry_at"`
	Status      RetryStatus `json:"status"`
	LastError   string      `json:"last_error"`
	CreatedAt   time.Time   `json:"created_at"`
}

// NewRetryJob constructs a pending retry job.
func NewRetryJob(key string, kind RetryKind, entityID string, payload []byte, cfg RetryConfig, now time.Time) *RetryJob {
	return &RetryJob{
		Key:         key,
		Kind:        kind,
		EntityID:    entityID,
		Payload:     payload,
		MaxAttempts: cfg.MaxAttempts,
		NextRetryAt: now.Add(cfg.Interval),
		Status:      RetryPending,
		CreatedAt:   now,
	}
}

// IsDue reports whether the job is ready to be retried at the given time.
func (j *RetryJob) IsDue(now time.Time) bool {
	return j.Status == RetryPending && !j.NextRetryAt.After(now)
}

// RecordFailure schedules the next attempt or, once attempts are exhausted,
// marks the job as requiring manual intervention.
func (j *RetryJob) RecordFailure(err error, cfg RetryConfig, now time.Time) bool {
	j.Attempts++
	j.LastError = err.Error()
	if j.Attempts >= j.MaxAttempts {
		j.Status = RetryNotified
		return true
	}
	j.NextRetryAt = now.Add(cfg.Interval)
	return false
}

// RecordSuccess marks the job as succeeded.
func (j *RetryJob) RecordSuccess() {
	j.Status = RetrySucceeded
}

// NotificationKind enumerates human-in-the-loop notifications.
type NotificationKind string

const (
	NotificationManualIntervention NotificationKind = "manual_intervention"
	NotificationSlotReleased       NotificationKind = "slot_released"
	NotificationAlarmSLA           NotificationKind = "alarm_sla_breached"
)

// Notification directs a specialist to perform manual intervention.
type Notification struct {
	ID           string           `json:"id"`
	Kind         NotificationKind `json:"kind"`
	Target       string           `json:"target"`
	EntityID     string           `json:"entity_id"`
	Reason       string           `json:"reason"`
	CreatedAt    time.Time        `json:"created_at"`
	Acknowledged bool             `json:"acknowledged"`
}

// NewNotification constructs a notification.
func NewNotification(id string, kind NotificationKind, target, entityID, reason string, now time.Time) Notification {
	return Notification{
		ID:        id,
		Kind:      kind,
		Target:    target,
		EntityID:  entityID,
		Reason:    reason,
		CreatedAt: now,
	}
}
