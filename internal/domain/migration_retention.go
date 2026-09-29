package domain

import "time"

// MigrationRetentionKind identifies the concrete migration coordinator that
// owns the retained source endpoint.
type MigrationRetentionKind string

const (
	MigrationRetentionNative MigrationRetentionKind = "native_cold"
	MigrationRetentionCross  MigrationRetentionKind = "cross_provider"
	MigrationRetentionHybrid MigrationRetentionKind = "native_hybrid"
)

// MigrationAutoStart is the observed result of the single destination start
// attempt. It is independent from source retention.
type MigrationAutoStart string

const (
	MigrationAutoStartSucceeded MigrationAutoStart = "succeeded"
	MigrationAutoStartFailed    MigrationAutoStart = "failed"
)

// MigrationRetentionState is the lifecycle of the retained source endpoint.
type MigrationRetentionState string

const (
	MigrationSourceRetained MigrationRetentionState = "retained"
	MigrationSourceCleaning MigrationRetentionState = "cleaning"
)

// MigrationRetention is the one product-visible fact that keeps a Server in
// migration state after its placement has switched.
type MigrationRetention struct {
	MigrationOperationID OperationID             `json:"-"`
	ServerID             ServerID                `json:"server_id"`
	Kind                 MigrationRetentionKind  `json:"kind"`
	SourceHostID         HostID                  `json:"-"`
	AutoStart            MigrationAutoStart      `json:"auto_start"`
	State                MigrationRetentionState `json:"state"`
	CleanupOperationID   OperationID             `json:"cleanup_operation_id,omitempty"`
	CreatedAt            time.Time               `json:"created_at"`
}
