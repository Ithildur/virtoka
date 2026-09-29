package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"time"
)

// LiveMigrationSessionID identifies one non-resumable hypervisor migration.
// It is deliberately separate from DataTransferID: a live migration cannot be
// resumed from a byte offset after the source VM execution state has moved.
type LiveMigrationSessionID string

// LiveMigrationState is the Manager's durable coordinator fact. Each phase is
// a committed libvirt protocol boundary, not a transport request attempt.
type LiveMigrationState string

const (
	LiveMigrationReserved             LiveMigrationState = "reserved"
	LiveMigrationSourceBeginning      LiveMigrationState = "source_beginning"
	LiveMigrationSourceReady          LiveMigrationState = "source_ready"
	LiveMigrationDestinationPreparing LiveMigrationState = "destination_preparing"
	LiveMigrationDestinationReady     LiveMigrationState = "destination_ready"
	LiveMigrationSourceMigrating      LiveMigrationState = "source_migrating"
	LiveMigrationDestinationFinishing LiveMigrationState = "destination_finishing"
	LiveMigrationDestinationPaused    LiveMigrationState = "destination_paused"
	LiveMigrationSourceMeterClosing   LiveMigrationState = "source_meter_closing"
	LiveMigrationSourceConfirming     LiveMigrationState = "source_confirming"
	LiveMigrationSourceConfirmed      LiveMigrationState = "source_confirmed"
	LiveMigrationPolicyApplying       LiveMigrationState = "policy_applying"
	LiveMigrationBindingSwitching     LiveMigrationState = "binding_switching"
	LiveMigrationMeterStarting        LiveMigrationState = "meter_starting"
	LiveMigrationDestinationResuming  LiveMigrationState = "destination_resuming"
	LiveMigrationSourceRetained       LiveMigrationState = "source_retained"
	LiveMigrationSucceeded            LiveMigrationState = "succeeded"
	LiveMigrationFailed               LiveMigrationState = "failed"
	LiveMigrationUncertain            LiveMigrationState = "uncertain"
	LiveMigrationResolved             LiveMigrationState = "resolved"
)

// Terminal reports whether automatic coordination may no longer leave state.
func (state LiveMigrationState) Terminal() bool {
	switch state {
	case LiveMigrationSucceeded, LiveMigrationFailed, LiveMigrationResolved:
		return true
	default:
		return false
	}
}

// LiveMigrationOutcome is the strongest endpoint fact proven after a phase.
// Network failure alone never changes this value.
type LiveMigrationOutcome string

const (
	LiveMigrationOutcomeSourceCurrent      LiveMigrationOutcome = "source_current"
	LiveMigrationOutcomeDestinationPaused  LiveMigrationOutcome = "destination_paused"
	LiveMigrationOutcomeDestinationStopped LiveMigrationOutcome = "destination_stopped"
	LiveMigrationOutcomeDestinationActive  LiveMigrationOutcome = "destination_running"
	LiveMigrationOutcomeUncertain          LiveMigrationOutcome = "uncertain"
)

// LiveMigrationSession preserves one Native backend incarnation while its
// Binding generation and Host placement change. Protocol cookies and private
// keys are endpoint-local ephemeral state and never appear in this record.
type LiveMigrationSession struct {
	ID                    LiveMigrationSessionID `json:"id"`
	OperationID           OperationID            `json:"operation_id"`
	ServerID              ServerID               `json:"server_id"`
	ProviderID            ProviderID             `json:"provider_id"`
	SourceHostID          HostID                 `json:"source_host_id"`
	DestinationHostID     HostID                 `json:"destination_host_id"`
	SourceGeneration      uint64                 `json:"source_generation"`
	DestinationGeneration uint64                 `json:"destination_generation"`
	IncarnationID         string                 `json:"incarnation_id"`
	DomainUUID            string                 `json:"domain_uuid"`
	Mode                  MigrationMode          `json:"mode"`
	ExpectedRevision      string                 `json:"expected_revision"`
	ABIDigest             string                 `json:"abi_digest"`
	AuthorizationDigest   string                 `json:"authorization_digest,omitempty"`
	State                 LiveMigrationState     `json:"state"`
	Outcome               LiveMigrationOutcome   `json:"outcome"`
	ErrorCode             string                 `json:"error_code,omitempty"`
	CreatedAt             time.Time              `json:"created_at"`
	ExpiresAt             time.Time              `json:"expires_at"`
	UpdatedAt             time.Time              `json:"updated_at"`
	FinishedAt            *time.Time             `json:"finished_at,omitempty"`
}

// MigrationABIDigest identifies the guest-visible hardware contract that must
// remain byte-for-byte equivalent at the destination. Host paths, platform
// object IDs, bridges, rate limits, and other placement policy are omitted.
func (config NativeConfig) MigrationABIDigest() (string, error) {
	if err := config.Validate(); err != nil {
		return "", err
	}
	type migrationDiskABI struct {
		Role        string           `json:"role"`
		DeviceIndex uint8            `json:"device_index"`
		Serial      string           `json:"serial,omitempty"`
		Format      string           `json:"format"`
		Bus         string           `json:"bus"`
		Target      string           `json:"target"`
		Address     string           `json:"address,omitempty"`
		ReadOnly    bool             `json:"read_only"`
		Management  NativeManagement `json:"management"`
	}
	type migrationNICABI struct {
		DeviceIndex uint8            `json:"device_index"`
		MAC         string           `json:"mac"`
		Model       string           `json:"model"`
		Address     string           `json:"address,omitempty"`
		Management  NativeManagement `json:"management"`
	}
	type migrationMediaABI struct {
		Device     string           `json:"device"`
		Bus        string           `json:"bus"`
		Address    string           `json:"address,omitempty"`
		Management NativeManagement `json:"management"`
	}
	abi := struct {
		SchemaVersion uint32                 `json:"schema_version"`
		Machine       NativeMachineABI       `json:"machine"`
		CPU           NativeCPUProfile       `json:"cpu"`
		Resources     NativeResourceEnvelope `json:"resources"`
		Firmware      NativeFirmwarePolicy   `json:"firmware"`
		Boot          NativeBootPolicy       `json:"boot"`
		Balloon       NativeBalloonPolicy    `json:"balloon"`
		GuestAgent    NativeGuestAgentPolicy `json:"guest_agent"`
		OSInit        NativeOSInitPolicy     `json:"os_init"`
		HyperV        NativeHyperVPolicy     `json:"hyper_v"`
		Console       NativeConsolePolicy    `json:"console"`
		Controllers   []NativeController     `json:"controllers"`
		Disks         []migrationDiskABI     `json:"disks"`
		NICs          []migrationNICABI      `json:"nics"`
		Media         []migrationMediaABI    `json:"media"`
		Unknown       *NativeUnknownConfig   `json:"unknown,omitzero"`
	}{
		SchemaVersion: config.SchemaVersion, Machine: config.Machine, CPU: config.CPU,
		Resources: config.Resources, Firmware: config.Firmware, Boot: config.Boot,
		Balloon: config.Balloon, GuestAgent: config.GuestAgent, OSInit: config.OSInit,
		HyperV: config.HyperV, Console: config.Console, Controllers: config.Controllers,
		Disks: make([]migrationDiskABI, len(config.Disks)),
		NICs:  make([]migrationNICABI, len(config.NICs)),
		Media: make([]migrationMediaABI, len(config.Media)), Unknown: config.Unknown,
	}
	for index, disk := range config.Disks {
		abi.Disks[index] = migrationDiskABI{Role: disk.Role, DeviceIndex: disk.DeviceIndex,
			Serial: disk.Serial, Format: disk.Format, Bus: disk.Bus, Target: disk.Target,
			Address: disk.Address, ReadOnly: disk.ReadOnly, Management: disk.Management}
	}
	for index, nic := range config.NICs {
		abi.NICs[index] = migrationNICABI{DeviceIndex: nic.DeviceIndex, MAC: nic.MAC,
			Model: nic.Model, Address: nic.Address, Management: nic.Management}
	}
	for index, media := range config.Media {
		abi.Media[index] = migrationMediaABI{Device: media.Device, Bus: media.Bus,
			Address: media.Address, Management: media.Management}
	}
	raw, err := json.Marshal(abi)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}
