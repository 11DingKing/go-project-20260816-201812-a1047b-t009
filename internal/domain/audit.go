package domain

import "time"

// AuditEntry is an immutable record of an operation performed on an entity.
// The full trail is retained for compliance auditing.
type AuditEntry struct {
	ID            string    `json:"id"`
	EntityType    string    `json:"entity_type"`
	EntityID      string    `json:"entity_id"`
	Action        string    `json:"action"`
	Actor         string    `json:"actor"`
	At            time.Time `json:"at"`
	Detail        string    `json:"detail"`
	CorrelationID string    `json:"correlation_id"`
}

// NewAuditEntry constructs an audit entry.
func NewAuditEntry(id, entityType, entityID, action, actor string, at time.Time, detail, correlationID string) AuditEntry {
	return AuditEntry{
		ID:            id,
		EntityType:    entityType,
		EntityID:      entityID,
		Action:        action,
		Actor:         actor,
		At:            at,
		Detail:        detail,
		CorrelationID: correlationID,
	}
}
