package domain

import "time"

// ResourceReservationState follows capacity ownership, not Provider power.
type ResourceReservationState string

const (
	ResourceReservationReserved  ResourceReservationState = "reserved"
	ResourceReservationAllocated ResourceReservationState = "allocated"
	ResourceReservationReleased  ResourceReservationState = "released"
	ResourceReservationUncertain ResourceReservationState = "uncertain"
)

// BindingIntentState tracks the identity reserved before a backend exists.
type BindingIntentState string

const (
	BindingIntentReserved  BindingIntentState = "reserved"
	BindingIntentBound     BindingIntentState = "bound"
	BindingIntentReleased  BindingIntentState = "released"
	BindingIntentUncertain BindingIntentState = "uncertain"
)

// BindingIntent is the crash-recoverable ownership identity written before
// Provider creation. PVE VMID is a separate late allocation; Native UUID is
// fixed here because Manager can generate it before dispatch.
type BindingIntent struct {
	OperationID      OperationID        `json:"operation_id"`
	ServerID         ServerID           `json:"server_id"`
	ProviderID       ProviderID         `json:"provider_id"`
	HostID           HostID             `json:"host_id"`
	Generation       uint64             `json:"generation"`
	IncarnationID    string             `json:"incarnation_id"`
	BackendKind      ServerKind         `json:"backend_kind"`
	PVEGuestType     PVEGuestType       `json:"pve_guest_type,omitempty"`
	NativeDomainUUID string             `json:"native_domain_uuid,omitempty"`
	State            BindingIntentState `json:"state"`
	BindingID        string             `json:"binding_id,omitempty"`
	CreatedAt        time.Time          `json:"created_at"`
	UpdatedAt        time.Time          `json:"updated_at"`
	ReleasedAt       *time.Time         `json:"released_at,omitempty"`
}

// ResourceReservation is the durable compute placement claim for a Server.
// It remains allocated for the backend incarnation and is released only after
// confirmed destruction or an explicit no-side-effect resolution.
type ResourceReservation struct {
	ID          string                   `json:"id"`
	OperationID OperationID              `json:"operation_id"`
	ProviderID  ProviderID               `json:"provider_id"`
	HostID      HostID                   `json:"host_id"`
	ServerID    ServerID                 `json:"server_id"`
	Resources   ResourceLimits           `json:"resources"`
	State       ResourceReservationState `json:"state"`
	CreatedAt   time.Time                `json:"created_at"`
	UpdatedAt   time.Time                `json:"updated_at"`
	ReleasedAt  *time.Time               `json:"released_at,omitempty"`
}

// ProvisionServerIntent is the complete immutable selection made by the
// control plane before placement resources are reserved.
type ProvisionServerIntent struct {
	Name               string                  `json:"name"`
	OwnerID            UserID                  `json:"owner_id"`
	PlanRevisionID     PlanRevisionID          `json:"plan_revision_id"`
	ProviderID         ProviderID              `json:"provider_id,omitempty"`
	AvailabilityZoneID AvailabilityZoneID      `json:"availability_zone_id"`
	HostID             HostID                  `json:"host_id"`
	SSHKeyIDs          []string                `json:"ssh_key_ids,omitempty"`
	ImageID            string                  `json:"image_id,omitempty"`
	ServerKind         ServerKind              `json:"server_kind,omitempty"`
	StoragePool        StoragePoolID           `json:"storage_pool_id,omitempty"`
	StorageLocation    StorageLocationID       `json:"storage_location_id,omitempty"`
	Networks           []NetworkAttachmentSpec `json:"networks,omitempty"`
	Timezone           string                  `json:"timezone,omitempty"`
}

// ReinstallServerIntent selects a catalog image for a new
// backend incarnation of an existing Server. Owner, entitlement, and Usage
// Cycle are deliberately absent because reinstall must not replace them.
type ReinstallServerIntent struct {
	ImageID        string   `json:"image_id"`
	SSHKeyIDs      []string `json:"ssh_key_ids,omitempty"`
	FormatAllDisks bool     `json:"format_all_disks,omitzero"`
	Timezone       string   `json:"timezone,omitempty"`
}

// InstallServerIntent selects the first system for an awaiting Server.
type InstallServerIntent struct {
	ImageID   string   `json:"image_id"`
	Timezone  string   `json:"timezone,omitempty"`
	SSHKeyIDs []string `json:"ssh_key_ids,omitempty"`
}

// PasswordResetIntent records the non-secret facts of a guest password reset.
type PasswordResetIntent struct {
	ServerID  ServerID `json:"server_id"`
	Username  string   `json:"username"`
	Crypted   bool     `json:"crypted"`
	Generated bool     `json:"generated"`
}

// MigrationMode makes Provider-specific downtime and storage semantics
// explicit. A Driver may accept only the modes whose contract it implements;
// the Manager never silently substitutes another mode.
type MigrationMode string

const (
	// MigrationCold stops a Native guest through its local Driver before a
	// direct Node-to-Node copy. PVE uses its provider-specific modes below.
	MigrationCold MigrationMode = "cold"
	// MigrationHybrid moves a running Native guest and copies its non-shared
	// writable storage through the hypervisor migration data plane.
	MigrationHybrid     MigrationMode = "hybrid"
	PVEMigrationOffline MigrationMode = "offline"
	PVEMigrationOnline  MigrationMode = "online"
	PVEMigrationRestart MigrationMode = "restart"
)

// MigrateServerIntent fixes the destination and the Provider-specific current
// configuration revision shown in the confirmation plan.
type MigrateServerIntent struct {
	TargetHostID     HostID        `json:"target_host_id"`
	ExpectedRevision string        `json:"expected_revision"`
	Mode             MigrationMode `json:"mode"`
	// PreserveIP requires exact addresses for cold migrations between PVE and Native.
	PreserveIP bool `json:"preserve_ip"`
	// AllowIPChange confirms replacement addresses when migrating between hosts of the same backend kind.
	AllowIPChange bool `json:"allow_ip_change,omitzero"`
}

// NativeMigrationResolveDecision is the only permitted human choice after a
// cold migration can no longer prove one automatic outcome.
type NativeMigrationResolveDecision string

const (
	NativeMigrationKeepSource      NativeMigrationResolveDecision = "keep_source"
	NativeMigrationKeepDestination NativeMigrationResolveDecision = "keep_destination"
)

// NativeMigrationResolveIntent binds a human decision to the uncertain parent
// and to its independently replayable endpoint, policy, and cleanup writes.
type NativeMigrationResolveIntent struct {
	MigrationOperationID       OperationID                    `json:"migration_operation_id"`
	Decision                   NativeMigrationResolveDecision `json:"decision"`
	EndpointRecoverOperationID OperationID                    `json:"endpoint_recover_operation_id"`
	PolicyApplyOperationID     OperationID                    `json:"policy_apply_operation_id"`
	DiscardEndpointOperationID OperationID                    `json:"discard_endpoint_operation_id"`
}

// RebindServerIntent selects the exact drift inventory fact that an
// administrator accepts as the Server's new PVE Host placement. Rebinding
// advances only the Binding generation; the backend incarnation is unchanged.
type RebindServerIntent struct {
	InventoryID        string `json:"inventory_id"`
	ExpectedGeneration uint64 `json:"expected_generation"`
	ExpectedDigest     string `json:"expected_digest"`
}

// ImportServerIntent is an administrator-confirmed mapping from one existing
// unclaimed PVE backend into platform commercial and resource identities.
// ExpectedDigest prevents the confirmation screen from becoming a stale write.
type ImportServerIntent struct {
	InventoryID     string                    `json:"inventory_id"`
	OwnerID         UserID                    `json:"owner_id"`
	PlanRevisionID  PlanRevisionID            `json:"plan_revision_id"`
	ExpectedDigest  string                    `json:"expected_digest"`
	NetworkMappings []PVEImportNetworkMapping `json:"network_mappings"`
	StorageMappings []PVEImportStorageMapping `json:"storage_mappings"`
}

// PVEImportNetworkMapping maps one inspected PVE NIC to an existing platform
// Network whose Host binding exactly matches its bridge and VLAN.
type PVEImportNetworkMapping struct {
	DeviceIndex uint8     `json:"device_index"`
	NetworkID   NetworkID `json:"network_id"`
}

// PVEImportStorageMapping maps one inspected PVE disk to an existing PVE
// StoragePool with the same local storage identity.
type PVEImportStorageMapping struct {
	Device string        `json:"device"`
	PoolID StoragePoolID `json:"pool_id"`
}

// NativeImportCandidateID identifies one immutable read-only libvirt
// observation prepared for an explicit adoption decision.
type NativeImportCandidateID string

// NativeImportServerIntent contains only administrator-owned commercial and
// resource mappings. Provider facts remain pinned by CandidateID.
type NativeImportServerIntent struct {
	CandidateID     NativeImportCandidateID      `json:"candidate_id"`
	Name            string                       `json:"name"`
	CreatedAt       time.Time                    `json:"created_at"`
	CreatedAtSource ServerCreatedAtSource        `json:"created_at_source"`
	OwnerID         UserID                       `json:"owner_id"`
	PlanRevisionID  PlanRevisionID               `json:"plan_revision_id"`
	DiskMappings    []NativeImportDiskMapping    `json:"disk_mappings"`
	NetworkMappings []NativeImportNetworkMapping `json:"network_mappings"`
}

// NativeImportDiskMapping selects the one system disk and ordered data disks
// from the exact candidate. It never supplies a host path.
type NativeImportDiskMapping struct {
	Device string `json:"device"`
	Role   string `json:"role"`
}

// NativeImportNetworkMapping maps one observed interface index to an existing
// logical Network whose Host binding must match the observed bridge and VLAN.
type NativeImportNetworkMapping struct {
	DeviceIndex uint8     `json:"device_index"`
	NetworkID   NetworkID `json:"network_id"`
}
