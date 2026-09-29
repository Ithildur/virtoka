package httpboundary

import "github.com/invopop/jsonschema"

// HTTPErrorCode is the stable machine-readable error contract. Adding a code
// requires regenerating the TypeScript boundary and its complete translations.
type HTTPErrorCode string

// JSONSchema describes the same stable codes used by the browser translations.
func (HTTPErrorCode) JSONSchema() *jsonschema.Schema {
	schema := &jsonschema.Schema{Type: "string"}
	for _, code := range CurrentHTTPWireContract().ErrorCodes {
		schema.Enum = append(schema.Enum, code)
	}
	return schema
}

// HTTP error codes are stable cross-language contract values.
const (
	HTTPErrorUnauthorized                    HTTPErrorCode = "unauthorized"
	HTTPErrorIncorrectCurrentPassword        HTTPErrorCode = "incorrect_current_password"
	HTTPErrorMFAChoiceRequired               HTTPErrorCode = "mfa_choice_required"
	HTTPErrorForbidden                       HTTPErrorCode = "forbidden"
	HTTPErrorInvalidRequest                  HTTPErrorCode = "invalid_request"
	HTTPErrorRecentAuthenticationRequired    HTTPErrorCode = "recent_authentication_required"
	HTTPErrorValidationFailed                HTTPErrorCode = "validation_failed"
	HTTPErrorNotFound                        HTTPErrorCode = "not_found"
	HTTPErrorConflict                        HTTPErrorCode = "conflict"
	HTTPErrorHostInterfaceInUse              HTTPErrorCode = "host_interface_in_use"
	HTTPErrorPVEMigrationNetwork             HTTPErrorCode = "pve_migration_network"
	HTTPErrorPVEMigrationNIC                 HTTPErrorCode = "pve_migration_nic_unsupported"
	HTTPErrorNativeMigrationIPChange         HTTPErrorCode = "native_migration_ip_change"
	HTTPErrorPVEMigrationIPChange            HTTPErrorCode = "pve_migration_ip_change"
	HTTPErrorPVEMigrationIPChangeOffline     HTTPErrorCode = "pve_migration_ip_change_offline"
	HTTPErrorPVEMigrationIPChangeUnsupported HTTPErrorCode = "pve_migration_ip_change_unsupported"
	HTTPErrorVirtFusionVersionUnknown        HTTPErrorCode = "virtfusion_version_unknown"
	HTTPErrorVirtFusionVersionTooOld         HTTPErrorCode = "virtfusion_version_too_old"
	HTTPErrorVirtFusionVersionUnsupported    HTTPErrorCode = "virtfusion_version_unsupported"
	HTTPErrorVirtFusionNativeFilters         HTTPErrorCode = "virtfusion_native_filters"
	HTTPErrorVirtFusionRulesUnavailable      HTTPErrorCode = "virtfusion_rules_unavailable"
	HTTPErrorTenantFirewallRequiresNative    HTTPErrorCode = "tenant_firewall_requires_native"
	HTTPErrorSerialConsoleBusy               HTTPErrorCode = "serial_console_busy"
	HTTPErrorSerialConsoleUnavailable        HTTPErrorCode = "serial_console_unavailable"
	HTTPErrorCapacityExceeded                HTTPErrorCode = "capacity_exceeded"
	HTTPErrorCapabilityMissing               HTTPErrorCode = "capability_missing"
	HTTPErrorNodeReenrollmentRequired        HTTPErrorCode = "node_reenrollment_required"
	HTTPErrorNodeStartFailed                 HTTPErrorCode = "node_start_failed"
	HTTPErrorNodeStateIncompatible           HTTPErrorCode = "node_state_incompatible"
	HTTPErrorNodeReleaseIncompatible         HTTPErrorCode = "node_release_incompatible"
	HTTPErrorHostOfflineConfirmationRequired HTTPErrorCode = "host_offline_confirmation_required"
	HTTPErrorNodeInitializationFailed        HTTPErrorCode = "node_initialization_failed"
	HTTPErrorSSHAuthenticationFailed         HTTPErrorCode = "ssh_authentication_failed"
	HTTPErrorSSHEndpointUnreachable          HTTPErrorCode = "ssh_endpoint_unreachable"
	HTTPErrorSSHProtocolInvalid              HTTPErrorCode = "ssh_protocol_invalid"
	HTTPErrorConfigChanged                   HTTPErrorCode = "config_changed"
	HTTPErrorProviderUnavailable             HTTPErrorCode = "provider_unavailable"
	HTTPErrorHostUnreachable                 HTTPErrorCode = "host_unreachable"
	HTTPErrorOperationUncertain              HTTPErrorCode = "operation_uncertain"
	HTTPErrorSecretExpired                   HTTPErrorCode = "secret_expired"
	HTTPErrorMaintenanceMode                 HTTPErrorCode = "maintenance_mode"
	HTTPErrorNotReady                        HTTPErrorCode = "not_ready"
	HTTPErrorUpdateRunning                   HTTPErrorCode = "update_running"
	HTTPErrorAlreadyCurrent                  HTTPErrorCode = "already_current"
	HTTPErrorUpdateUnavailable               HTTPErrorCode = "update_unavailable"
	HTTPErrorRateLimited                     HTTPErrorCode = "rate_limited"
	HTTPErrorInternal                        HTTPErrorCode = "internal_error"
)

// HTTPErrorEnvelope is the only public error response shape.
type HTTPErrorEnvelope struct {
	Error struct {
		Code      HTTPErrorCode `json:"code"`
		Message   string        `json:"message"`
		RequestID string        `json:"request_id"`
	} `json:"error"`
}

// HTTPPage is the common cursor-page response shape.
type HTTPPage[T any] struct {
	Items      []T    `json:"items"`
	NextCursor string `json:"next_cursor,omitempty"`
}

// HTTPWireContract is the versioned common cross-language transport contract.
type HTTPWireContract struct {
	Version    uint64
	ErrorCodes []HTTPErrorCode
}

// CurrentHTTPWireContract returns the shared transport contract.
func CurrentHTTPWireContract() HTTPWireContract {
	return HTTPWireContract{
		Version: 19,
		ErrorCodes: []HTTPErrorCode{
			HTTPErrorUnauthorized, HTTPErrorIncorrectCurrentPassword, HTTPErrorMFAChoiceRequired, HTTPErrorForbidden, HTTPErrorInvalidRequest,
			HTTPErrorRecentAuthenticationRequired, HTTPErrorValidationFailed, HTTPErrorNotFound, HTTPErrorConflict, HTTPErrorHostInterfaceInUse, HTTPErrorPVEMigrationNetwork,
			HTTPErrorPVEMigrationNIC, HTTPErrorNativeMigrationIPChange, HTTPErrorPVEMigrationIPChange, HTTPErrorPVEMigrationIPChangeOffline, HTTPErrorPVEMigrationIPChangeUnsupported,
			HTTPErrorVirtFusionVersionUnknown, HTTPErrorVirtFusionVersionTooOld, HTTPErrorVirtFusionVersionUnsupported, HTTPErrorVirtFusionNativeFilters,
			HTTPErrorVirtFusionRulesUnavailable, HTTPErrorTenantFirewallRequiresNative,
			HTTPErrorSerialConsoleBusy, HTTPErrorSerialConsoleUnavailable,
			HTTPErrorCapacityExceeded, HTTPErrorCapabilityMissing, HTTPErrorNodeReenrollmentRequired,
			HTTPErrorNodeStartFailed, HTTPErrorNodeStateIncompatible, HTTPErrorNodeReleaseIncompatible,
			HTTPErrorHostOfflineConfirmationRequired,
			HTTPErrorNodeInitializationFailed, HTTPErrorSSHAuthenticationFailed,
			HTTPErrorSSHEndpointUnreachable, HTTPErrorSSHProtocolInvalid,
			HTTPErrorConfigChanged, HTTPErrorProviderUnavailable,
			HTTPErrorHostUnreachable, HTTPErrorOperationUncertain, HTTPErrorSecretExpired, HTTPErrorMaintenanceMode,
			HTTPErrorNotReady, HTTPErrorUpdateRunning, HTTPErrorAlreadyCurrent, HTTPErrorUpdateUnavailable,
			HTTPErrorRateLimited, HTTPErrorInternal,
		},
	}
}
