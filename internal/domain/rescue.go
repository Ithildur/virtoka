package domain

import "time"

// RescueState is the durable lifecycle of one temporary rescue boot.
type RescueState string

const (
	RescueStateEntering  RescueState = "entering"
	RescueStateActive    RescueState = "active"
	RescueStateExiting   RescueState = "exiting"
	RescueStateUncertain RescueState = "uncertain"
	RescueStateClosed    RescueState = "closed"
	RescueStateExpired   RescueState = "expired"
	RescueStateFailed    RescueState = "failed"
)

// RescueSession binds one short-lived rescue image to an unchanged Server
// incarnation. Temporary storage identities remain internal to the Node path.
type RescueSession struct {
	ID                string          `json:"id"`
	ServerID          ServerID        `json:"server_id"`
	BindingGeneration uint64          `json:"binding_generation"`
	ImageRevisionID   ImageRevisionID `json:"image_revision_id"`
	EnterOperationID  OperationID     `json:"enter_operation_id"`
	ExitOperationID   OperationID     `json:"exit_operation_id,omitempty"`
	State             RescueState     `json:"state"`
	CreatedAt         time.Time       `json:"created_at"`
	ExpiresAt         time.Time       `json:"expires_at"`
	ActivatedAt       *time.Time      `json:"activated_at,omitempty"`
	ClosedAt          *time.Time      `json:"closed_at,omitempty"`
}

// RescueStatus is the user-visible temporary runtime fact. Provider storage,
// image-copy, and operation-owned object identities stay private.
type RescueStatus struct {
	State       RescueState `json:"state"`
	ExpiresAt   time.Time   `json:"expires_at"`
	ActivatedAt *time.Time  `json:"activated_at,omitempty"`
}

// RescueImageOption is one administrator-published rescue image that matches
// the current Native Guest ABI and has a ready copy on its Host.
type RescueImageOption struct {
	ImageID    string          `json:"image_id"`
	ImageName  string          `json:"image_name"`
	RevisionID ImageRevisionID `json:"revision_id"`
	Revision   uint64          `json:"revision"`
	Family     GuestOSFamily   `json:"family"`
	ExpiresAt  time.Time       `json:"expires_at"`
}

// EnterRescueIntent is the complete user-selected input. Placement, storage,
// credentials, and expiry are resolved transactionally by the platform.
type EnterRescueIntent struct {
	ImageRevisionID ImageRevisionID `json:"image_revision_id"`
}
