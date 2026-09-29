package domain

import (
	"fmt"
	"time"
)

// ConfigurationEffect is the strongest runtime impact of a typed change.
type ConfigurationEffect string

const (
	ConfigurationEffectLive           ConfigurationEffect = "live"
	ConfigurationEffectRebootRequired ConfigurationEffect = "reboot_required"
	ConfigurationEffectStopRequired   ConfigurationEffect = "stop_required"
)

// ConfigurationChange is one semantic field delta, never a raw Provider key.
type ConfigurationChange struct {
	Field  string              `json:"field"`
	Before any                 `json:"before"`
	After  any                 `json:"after"`
	Effect ConfigurationEffect `json:"effect"`
}

// ServerConfigurationValue contains exactly one Provider-owned typed body.
// PVE keeps its Provider-shaped ServerSpec; Native uses the complete immutable
// NativeConfig directly and never projects it back through ServerSpec.
type ServerConfigurationValue struct {
	PVE    *ServerSpec   `json:"pve,omitzero"`
	Native *NativeConfig `json:"native,omitzero"`
}

// Validate requires exactly one typed Provider body and a matching guest kind.
func (value ServerConfigurationValue) Validate() error {
	if (value.PVE == nil) == (value.Native == nil) {
		return fmt.Errorf("configuration must contain exactly one Provider body")
	}
	if value.Native != nil {
		return value.Native.Validate()
	}
	if value.PVE.Kind != ServerKindPVEQEMU && value.PVE.Kind != ServerKindPVELXC {
		return fmt.Errorf("PVE configuration kind is invalid")
	}
	return value.PVE.Validate()
}

// Kind returns the Server kind fixed by the selected body.
func (value ServerConfigurationValue) Kind() ServerKind {
	if value.Native != nil {
		return ServerKindNativeQEMU
	}
	if value.PVE != nil {
		return value.PVE.Kind
	}
	return ""
}

// Name returns the user-visible machine identity.
func (value ServerConfigurationValue) Name() string {
	if value.Native != nil {
		return value.Native.Name
	}
	if value.PVE != nil {
		return value.PVE.Name
	}
	return ""
}

// ServerConfiguration is one fresh typed Provider configuration revision.
type ServerConfiguration struct {
	ServerID          ServerID                 `json:"server_id"`
	BindingGeneration uint64                   `json:"binding_generation"`
	Current           ServerConfigurationValue `json:"current"`
	Revision          string                   `json:"revision"`
	ProviderRevision  string                   `json:"provider_revision"`
	PendingFields     []string                 `json:"pending_fields,omitempty"`
	ProviderLock      string                   `json:"provider_lock,omitempty"`
	HAState           string                   `json:"ha_state,omitempty"`
	CapturedAt        time.Time                `json:"captured_at"`
}

// ServerConfigurationPlan binds a visible delta to one exact Provider revision.
type ServerConfigurationPlan struct {
	ServerID                ServerID                 `json:"server_id"`
	BindingGeneration       uint64                   `json:"binding_generation"`
	CurrentRevision         string                   `json:"current_revision"`
	CurrentProviderRevision string                   `json:"current_provider_revision"`
	Current                 ServerConfigurationValue `json:"current"`
	Desired                 ServerConfigurationValue `json:"desired"`
	Changes                 []ConfigurationChange    `json:"changes"`
	Effect                  ConfigurationEffect      `json:"effect"`
	DefinitionRebuild       bool                     `json:"definition_rebuild"`
	Reservation             ConfigurationReservation `json:"reservation"`
	Digest                  string                   `json:"digest"`
	CapturedAt              time.Time                `json:"captured_at"`
}

// ConfigurationReservation shows the exact current and desired Host budget.
// Additional is informational; Submit atomically reserves the full After set.
type ConfigurationReservation struct {
	Before     ResourceLimits `json:"before"`
	After      ResourceLimits `json:"after"`
	Additional ResourceLimits `json:"additional"`
}

// ServerConfigurationChange is the immutable input persisted in a configure
// Operation after the user confirms one exact live plan.
type ServerConfigurationChange struct {
	CurrentRevision         string                   `json:"current_revision"`
	CurrentProviderRevision string                   `json:"current_provider_revision"`
	PlanDigest              string                   `json:"plan_digest"`
	ExpectedPending         OperationID              `json:"expected_pending_id,omitempty"`
	Desired                 ServerConfigurationValue `json:"desired"`
}
