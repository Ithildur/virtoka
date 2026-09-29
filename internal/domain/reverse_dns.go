package domain

import (
	"net/netip"
	"time"
)

type ReverseDNSProviderID string

type ReverseDNSProvider struct {
	ID                ReverseDNSProviderID `json:"id"`
	Name              string               `json:"name"`
	Server            string               `json:"server"`
	Zone              string               `json:"zone"`
	KeyName           string               `json:"key_name"`
	Algorithm         string               `json:"algorithm"`
	TTL               uint32               `json:"ttl"`
	TimeoutSeconds    uint8                `json:"timeout_seconds"`
	ApprovalRequired  bool                 `json:"approval_required"`
	CredentialPresent bool                 `json:"credential_present"`
	Lifecycle         string               `json:"lifecycle"`
	CreatedAt         time.Time            `json:"created_at"`
	UpdatedAt         time.Time            `json:"updated_at"`
}

type ReverseDNSState string

const (
	ReverseDNSPending    ReverseDNSState = "pending"
	ReverseDNSApplying   ReverseDNSState = "applying"
	ReverseDNSApplied    ReverseDNSState = "applied"
	ReverseDNSRejected   ReverseDNSState = "rejected"
	ReverseDNSFailed     ReverseDNSState = "failed"
	ReverseDNSSuperseded ReverseDNSState = "superseded"
)

type ReverseDNSRecord struct {
	ID              string               `json:"id"`
	ServerID        ServerID             `json:"server_id"`
	ServerName      string               `json:"server_name"`
	NICID           NICID                `json:"nic_id"`
	AssignmentID    string               `json:"assignment_id"`
	ProviderID      ReverseDNSProviderID `json:"provider_id"`
	Address         netip.Addr           `json:"address"`
	Hostname        string               `json:"hostname"`
	Generation      uint64               `json:"generation"`
	State           ReverseDNSState      `json:"state"`
	RequestedBy     string               `json:"requested_by"`
	RequestedByName string               `json:"requested_by_name"`
	RequestedAt     time.Time            `json:"requested_at"`
	ReviewedBy      string               `json:"reviewed_by,omitempty"`
	ReviewedAt      *time.Time           `json:"reviewed_at,omitempty"`
	ReviewReason    string               `json:"review_reason,omitempty"`
	AttemptedAt     *time.Time           `json:"attempted_at,omitempty"`
	AppliedAt       *time.Time           `json:"applied_at,omitempty"`
	ErrorCode       string               `json:"error_code,omitempty"`
}

type ReverseDNSRuntime struct {
	Provider ReverseDNSProvider
	Secret   []byte
}

type ReverseDNSRevocation struct {
	AssignmentID    string               `json:"assignment_id"`
	SourceRequestID string               `json:"source_request_id"`
	ServerID        ServerID             `json:"server_id"`
	ProviderID      ReverseDNSProviderID `json:"provider_id"`
	Address         netip.Addr           `json:"address"`
	State           ReverseDNSState      `json:"state"`
	AttemptCount    uint64               `json:"attempt_count"`
	NextAttemptAt   time.Time            `json:"next_attempt_at"`
	AttemptedAt     *time.Time           `json:"attempted_at,omitempty"`
	AppliedAt       *time.Time           `json:"applied_at,omitempty"`
	ErrorCode       string               `json:"error_code,omitempty"`
	CreatedAt       time.Time            `json:"created_at"`
	UpdatedAt       time.Time            `json:"updated_at"`
}
