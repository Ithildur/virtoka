package domain

import (
	"encoding/json"
	"time"
)

// AuditResult is the factual authorization/execution result.
type AuditResult string

const (
	AuditAccepted  AuditResult = "accepted"
	AuditSucceeded AuditResult = "succeeded"
	AuditFailed    AuditResult = "failed"
	AuditDenied    AuditResult = "denied"
	AuditResolved  AuditResult = "resolved"
)

// AuditEvent is append-only and contains only redacted platform facts.
type AuditEvent struct {
	ID                   string          `json:"id"`
	RequestID            string          `json:"request_id"`
	Actor                PrincipalRef    `json:"actor"`
	ActorDisplayName     string          `json:"actor_display_name"`
	ActorEmail           string          `json:"actor_email,omitempty"`
	ImpersonatedUserID   UserID          `json:"impersonated_user_id,omitempty"`
	ImpersonatedUserName string          `json:"impersonated_user_name,omitempty"`
	Action               string          `json:"action"`
	Resource             ResourceRef     `json:"resource"`
	OperationID          OperationID     `json:"operation_id,omitempty"`
	ProviderID           ProviderID      `json:"provider_id,omitempty"`
	HostID               HostID          `json:"host_id,omitzero"`
	ServerID             ServerID        `json:"server_id,omitempty"`
	BindingGeneration    uint64          `json:"binding_generation,omitzero"`
	OwnerID              UserID          `json:"owner_id,omitempty"`
	GroupID              GroupID         `json:"group_id,omitempty"`
	MembershipID         string          `json:"membership_id,omitempty"`
	MembershipGeneration uint64          `json:"membership_generation,omitzero"`
	DelegationID         string          `json:"delegation_id,omitempty"`
	DelegationGeneration uint64          `json:"delegation_generation,omitzero"`
	Before               json.RawMessage `json:"before"`
	After                json.RawMessage `json:"after"`
	Result               AuditResult     `json:"result"`
	CreatedAt            time.Time       `json:"created_at"`
}
