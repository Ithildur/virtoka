package domain

import (
	"encoding/json"
	"time"
)

// OperationID is the stable identity of one durable side effect.
type OperationID string

// PrincipalKind identifies the authentication domain that requested an action.
type PrincipalKind string

const (
	PrincipalKindUser     PrincipalKind = "user"
	PrincipalKindAPIToken PrincipalKind = "api_token"
	PrincipalKindSystem   PrincipalKind = "system"
)

// Valid reports whether kind is one of the platform's resource identities.
// Transport and persistence layers must use this single vocabulary.
func (kind ResourceKind) Valid() bool {
	switch kind {
	case ResourceKindProvider, ResourceKindAvailabilityZone, ResourceKindHost, ResourceKindServer, ResourceKindBackend,
		ResourceKindNetwork, ResourceKindNetworkInterface, ResourceKindHostNetwork, ResourceKindNICPolicy,
		ResourceKindReverseDNSProvider, ResourceKindReverseDNSRecord,
		ResourceKindVolume, ResourceKindMediaAssignment, ResourceKindBackup,
		ResourceKindUsageLedger, ResourceKindUsageCycle, ResourceKindRelease,
		ResourceKindPlanRevision, ResourceKindProfileRevision, ResourceKindCatalogImage,
		ResourceKindImageRevision, ResourceKindImageSubscription, ResourceKindStoragePool, ResourceKindStorageLocation,
		ResourceKindObjectEndpoint, ResourceKindBackupRepository, ResourceKindAuthentication,
		ResourceKindSystemSetting, ResourceKindUser, ResourceKindGroup, ResourceKindGroupMembership,
		ResourceKindServerDelegation, ResourceKindRescueSession, ResourceKindLiveMigrationSession,
		ResourceKindMigrationRetention,
		ResourceKindPlan, ResourceKindBackupPlan, ResourceKindBackupPlanRevision, ResourceKindProfile,
		ResourceKindMaintenance:
		return true
	default:
		return false
	}
}

// PrincipalRef is the actor snapshot stored with an Operation or Audit event.
type PrincipalRef struct {
	Kind PrincipalKind `json:"kind"`
	ID   string        `json:"id"`
	Role Role          `json:"role"`
}

// ResourceKind identifies a lockable platform resource.
type ResourceKind string

const (
	ResourceKindProvider             ResourceKind = "provider"
	ResourceKindAvailabilityZone     ResourceKind = "availability_zone"
	ResourceKindHost                 ResourceKind = "host"
	ResourceKindServer               ResourceKind = "server"
	ResourceKindBackend              ResourceKind = "backend"
	ResourceKindNetwork              ResourceKind = "network"
	ResourceKindNetworkInterface     ResourceKind = "network_interface"
	ResourceKindHostNetwork          ResourceKind = "host_network"
	ResourceKindNICPolicy            ResourceKind = "nic_policy"
	ResourceKindReverseDNSProvider   ResourceKind = "reverse_dns_provider"
	ResourceKindReverseDNSRecord     ResourceKind = "reverse_dns_record"
	ResourceKindVolume               ResourceKind = "volume"
	ResourceKindMediaAssignment      ResourceKind = "media_assignment"
	ResourceKindBackup               ResourceKind = "backup"
	ResourceKindUsageLedger          ResourceKind = "usage_ledger"
	ResourceKindUsageCycle           ResourceKind = "usage_cycle"
	ResourceKindRelease              ResourceKind = "release"
	ResourceKindPlanRevision         ResourceKind = "plan_revision"
	ResourceKindProfileRevision      ResourceKind = "profile_revision"
	ResourceKindCatalogImage         ResourceKind = "catalog_image"
	ResourceKindImageRevision        ResourceKind = "image_revision"
	ResourceKindImageSubscription    ResourceKind = "image_subscription"
	ResourceKindStoragePool          ResourceKind = "storage_pool"
	ResourceKindStorageLocation      ResourceKind = "storage_location"
	ResourceKindObjectEndpoint       ResourceKind = "object_endpoint"
	ResourceKindBackupRepository     ResourceKind = "backup_repository"
	ResourceKindAuthentication       ResourceKind = "authentication"
	ResourceKindSystemSetting        ResourceKind = "system_setting"
	ResourceKindUser                 ResourceKind = "user"
	ResourceKindGroup                ResourceKind = "group"
	ResourceKindGroupMembership      ResourceKind = "group_membership"
	ResourceKindServerDelegation     ResourceKind = "server_delegation"
	ResourceKindRescueSession        ResourceKind = "rescue_session"
	ResourceKindLiveMigrationSession ResourceKind = "live_migration_session"
	ResourceKindMigrationRetention   ResourceKind = "migration_retention"
	ResourceKindPlan                 ResourceKind = "plan"
	ResourceKindBackupPlan           ResourceKind = "backup_plan"
	ResourceKindBackupPlanRevision   ResourceKind = "backup_plan_revision"
	ResourceKindProfile              ResourceKind = "provisioning_profile"
	ResourceKindMaintenance          ResourceKind = "maintenance"
)

// ResourceRef is a typed platform resource reference.
type ResourceRef struct {
	Kind ResourceKind `json:"kind"`
	ID   string       `json:"id"`
}

// OperationType identifies a typed domain action.
type OperationType string

const (
	OperationTypeServerPreallocate    OperationType = "server.preallocate"
	OperationTypeServerProvision      OperationType = "server.provision"
	OperationTypeServerImport         OperationType = "server.import"
	OperationTypeServerSuspend        OperationType = "server.suspend"
	OperationTypeServerUnsuspend      OperationType = "server.unsuspend"
	OperationTypeServerStart          OperationType = "server.start"
	OperationTypeServerShutdown       OperationType = "server.shutdown"
	OperationTypeServerPowerOff       OperationType = "server.power_off"
	OperationTypeServerReboot         OperationType = "server.reboot"
	OperationTypeServerConfigure      OperationType = "server.configure"
	OperationTypeServerNormalize      OperationType = "server.normalize"
	OperationTypeServerReinstall      OperationType = "server.reinstall"
	OperationTypeServerRescueEnter    OperationType = "server.rescue.enter"
	OperationTypeServerRescueExit     OperationType = "server.rescue.exit"
	OperationTypeServerDestroy        OperationType = "server.destroy"
	OperationTypeServerUnlock         OperationType = "server.unlock"
	OperationTypeServerMigrate        OperationType = "server.migrate"
	OperationTypeServerMigrateFinish  OperationType = "server.migrate.finish"
	OperationTypeServerMigrateResolve OperationType = "server.migrate.resolve"
	OperationTypeServerRebind         OperationType = "server.rebind"
	OperationTypeServerPasswordReset  OperationType = "server.password_reset"
	OperationTypeServerVolumeGrow     OperationType = "server.volume.grow"
	OperationTypeServerVolumeChange   OperationType = "server.volume.change"
	OperationTypeServerNICChange      OperationType = "server.nic.change"
	OperationTypeServerMediaMount     OperationType = "server.media.mount"
	OperationTypeServerMediaEject     OperationType = "server.media.eject"
	OperationTypeBackupCreate         OperationType = "backup.create"
	OperationTypeBackupVerify         OperationType = "backup.verify"
	OperationTypeBackupDelete         OperationType = "backup.delete"
	OperationTypeBackupRestore        OperationType = "backup.restore"
	OperationTypeImageImport          OperationType = "image.import"
	OperationTypeImageDelete          OperationType = "image.delete"
	OperationTypeHostRemove           OperationType = "host.remove"
	OperationTypeHostWorkspaceCleanup OperationType = "host.workspace.cleanup"
	OperationTypeHostIdentityRotate   OperationType = "host.identity.rotate"
	OperationTypeHostNetworkApply     OperationType = "host.network.apply"
	OperationTypeHostNICPolicyApply   OperationType = "host.nic_policy.apply"
	OperationTypeUsageFinalize        OperationType = "usage.finalize"
	OperationTypeReleaseUpdate        OperationType = "release.update"
)

// OperationState is the durable execution state.
type OperationState string

const (
	OperationStateQueued          OperationState = "queued"
	OperationStateRunning         OperationState = "running"
	OperationStateCancelRequested OperationState = "cancel_requested"
	OperationStateSucceeded       OperationState = "succeeded"
	OperationStateFailed          OperationState = "failed"
	OperationStateCancelled       OperationState = "cancelled"
	OperationStateUncertain       OperationState = "uncertain"
)

// Terminal reports whether no automatic transition may leave the state.
func (state OperationState) Terminal() bool {
	switch state {
	case OperationStateSucceeded, OperationStateFailed, OperationStateCancelled:
		return true
	default:
		return false
	}
}

// Operation is the Manager-side durable fact for one side effect.
type Operation struct {
	ID                  OperationID     `json:"id"`
	Type                OperationType   `json:"type"`
	Actor               PrincipalRef    `json:"actor"`
	Resources           []ResourceRef   `json:"resources"`
	InputDigest         string          `json:"input_digest"`
	Input               json.RawMessage `json:"input"`
	BindingGeneration   uint64          `json:"binding_generation,omitzero"`
	State               OperationState  `json:"state"`
	Attention           string          `json:"attention,omitempty"`
	Phase               string          `json:"phase"`
	DispatchCount       uint32          `json:"dispatch_count"`
	ProviderTaskRef     string          `json:"provider_task_ref,omitempty"`
	RetryOf             OperationID     `json:"retry_of,omitempty"`
	CancellationAllowed bool            `json:"cancellation_allowed"`
	RetryAllowed        bool            `json:"retry_allowed"`
	ErrorCode           string          `json:"error_code,omitempty"`
	ErrorMessage        string          `json:"error_message,omitempty"`
	CreatedAt           time.Time       `json:"created_at"`
	StartedAt           *time.Time      `json:"started_at,omitempty"`
	FinishedAt          *time.Time      `json:"finished_at,omitempty"`
}

// OperationLock is a durable typed lock held until terminal fact or audited resolve.
type OperationLock struct {
	OperationID OperationID `json:"operation_id"`
	Resource    ResourceRef `json:"resource"`
	Generation  uint64      `json:"generation,omitzero"`
	AcquiredAt  time.Time   `json:"acquired_at"`
}

// OperationStep is an append-only execution phase fact.
type OperationStep struct {
	OperationID OperationID     `json:"operation_id"`
	Sequence    uint64          `json:"sequence"`
	Phase       string          `json:"phase"`
	State       string          `json:"state"`
	Detail      json.RawMessage `json:"detail"`
	CreatedAt   time.Time       `json:"created_at"`
}

// IdempotencyRecord maps one principal-scoped request key digest to an Operation.
type IdempotencyRecord struct {
	PrincipalID   string      `json:"principal_id"`
	Method        string      `json:"method"`
	ResourceScope string      `json:"resource_scope"`
	KeyHash       string      `json:"-"`
	InputDigest   string      `json:"input_digest"`
	OperationID   OperationID `json:"operation_id"`
	CreatedAt     time.Time   `json:"created_at"`
	ExpiresAt     time.Time   `json:"expires_at"`
}

// OperationIdempotency is the principal-scoped deduplication contract for one side effect.
type OperationIdempotency struct {
	Method        string
	ResourceScope string
	KeyHash       [32]byte
	ExpiresAt     time.Time
}

// OperationCreate is the complete durable Provider-neutral side-effect intent.
type OperationCreate struct {
	Type  OperationType
	Actor PrincipalRef
	Input json.RawMessage
	// TerminationGrace keeps a billing termination cancellable before dispatch.
	TerminationGrace bool
	// ExpectedOwner pins the authorization read across the write transaction.
	// System work and administrative intents without an Owner check leave it empty.
	ExpectedOwner UserID
	// IdempotencyInput is the normalized client intent when the durable
	// Operation input also contains Manager-selected facts such as placement.
	// Empty means Input is also the idempotency contract.
	IdempotencyInput    json.RawMessage
	BindingGeneration   uint64
	Resources           []ResourceRef
	Locks               []OperationLock
	RetryOf             OperationID
	CancellationAllowed bool
	RetryAllowed        bool
	Idempotency         OperationIdempotency
	RequestID           string
}

// SecretDirection distinguishes input supplied to a Provider from output claimed by a principal.
type SecretDirection string

const (
	SecretDirectionInput  SecretDirection = "input"
	SecretDirectionOutput SecretDirection = "output"
)

// OperationSecretPurpose identifies the only allowed use of an encrypted secret.
type OperationSecretPurpose string

const (
	OperationSecretInitialCredential OperationSecretPurpose = "initial_credential"
	OperationSecretRescueCredential  OperationSecretPurpose = "rescue_credential"
	OperationSecretPasswordReset     OperationSecretPurpose = "password_reset"
	OperationSecretCloudInit         OperationSecretPurpose = "cloud_init"
	OperationSecretConsole           OperationSecretPurpose = "console"
	OperationSecretImageSource       OperationSecretPurpose = "image_source"
	OperationSecretBackupRepository  OperationSecretPurpose = "backup_repository_key"
)

// OperationSecretRetention defines whether successful output remains readable
// until it is replaced, or follows the ordinary one-time/expiry lifecycle.
type OperationSecretRetention string

const (
	OperationSecretUntilExpiry   OperationSecretRetention = "until_expiry"
	OperationSecretUntilReplaced OperationSecretRetention = "until_replaced"
)

// OperationSecretState is the one-way lifecycle of an Operation secret.
type OperationSecretState string

const (
	OperationSecretStateCreated   OperationSecretState = "created"
	OperationSecretStateDelivered OperationSecretState = "delivered"
	OperationSecretStateApplied   OperationSecretState = "applied"
	OperationSecretStateClaimed   OperationSecretState = "claimed"
	OperationSecretStateExpired   OperationSecretState = "expired"
)

// OperationSecret contains encrypted, purpose-bound secret material.
type OperationSecret struct {
	ID            string                   `json:"id"`
	OperationID   OperationID              `json:"operation_id"`
	Direction     SecretDirection          `json:"direction"`
	Purpose       OperationSecretPurpose   `json:"purpose"`
	Retention     OperationSecretRetention `json:"retention"`
	State         OperationSecretState     `json:"state"`
	CipherVersion uint32                   `json:"cipher_version"`
	KeyVersion    uint32                   `json:"key_version"`
	Ciphertext    []byte                   `json:"-"`
	CreatedAt     time.Time                `json:"created_at"`
	ExpiresAt     time.Time                `json:"expires_at"`
	DeliveredAt   *time.Time               `json:"delivered_at,omitempty"`
	AppliedAt     *time.Time               `json:"applied_at,omitempty"`
	ClaimedAt     *time.Time               `json:"claimed_at,omitempty"`
}
