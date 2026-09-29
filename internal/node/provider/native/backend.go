package native

import (
	"context"
	"net"

	"github.com/Ithildur/virtoka/internal/domain"
)

// Backend owns one short-lived qemu:///system session. The Driver speaks only
// these typed primitives; neither Manager input nor public API data can select
// a libvirt URI, socket, XML document, or host path.
type Backend interface {
	Do(context.Context, func(Session) error) error
}

// Session is the narrow libvirt surface used by the Native Driver.
type Session interface {
	Versions() (libvirt uint64, qemu uint64, err error)
	Capabilities() (string, error)
	DomainCapabilities(architecture, machine string) (string, error)
	NodeInfo() (memoryKiB uint64, cpus uint32, error error)
	Domains() ([]DomainRef, error)
	DomainByUUID(string) (DomainRef, error)
	DomainXML(DomainRef) (string, error)
	DomainLiveXML(DomainRef) (string, error)
	DomainState(DomainRef) (domain.PowerState, error)
	DomainPowerStates([]DomainRef) (map[string]domain.PowerState, error)
	DomainRuntimeStats([]DomainRef) (map[string]DomainRuntimeStats, error)
	DomainAutostart(DomainRef) (bool, error)
	VNCConnection(DomainRef) (net.Addr, string, error)
	VNCCredential(DomainRef) (string, error)
	SetDomainAutostart(DomainRef, bool) error
	RenameDomain(DomainRef, string) (DomainRef, error)
	SetDomainDescription(DomainRef, string) error
	SetDomainResources(DomainRef, domain.NativeResourceEnvelope, domain.NativeResourceEnvelope) error
	SetDomainGuestAgent(DomainRef, bool) error
	SetDomainOwnership(DomainRef, ownershipXML, bool) error
	AttachDomainDisk(DomainRef, string, bool) error
	DetachDomainDisk(DomainRef, string, bool) error
	AttachDomainInterface(DomainRef, string, bool) error
	DetachDomainInterface(DomainRef, string, bool) error
	DefineDomain(string) (DomainRef, error)
	StartDomain(DomainRef) error
	ShutdownDomain(DomainRef) error
	PowerOffDomain(DomainRef) error
	SetUserPassword(DomainRef, string, string, bool) error
	UndefineDomain(DomainRef) error
	UndefineDomainForReinstall(DomainRef) error
	DomainCheckpoint(DomainRef, string) (DomainCheckpointState, bool, error)
	BeginDomainBackup(DomainRef, string, string) error
	SetDomainBackupSpeed(DomainRef, string, uint64) error
	DomainBackupState(DomainRef) (BackupJobState, error)
}

// SecureDomainSession is used only while creating or verifying one encrypted
// recovery package. Ordinary inventory and configuration reads stay redacted.
type SecureDomainSession interface {
	DomainSecureXML(DomainRef) (string, error)
}

// DomainInterfaceUpdateSession is required only for online removal of one
// recognized adopted nwfilter binding. The document is derived from the
// current local interface; no raw Manager input reaches this boundary.
type DomainInterfaceUpdateSession interface {
	UpdateDomainInterfaceLive(DomainRef, string) error
}

// GuestFilesystemSession is optional because read-only/adoption backends may
// not support QEMU Guest Agent commands. The production libvirt session only
// exposes the three fixed filesystem-freeze operations needed by backups.
type GuestFilesystemSession interface {
	GuestFilesystemStatus(DomainRef) (string, error)
	FreezeGuestFilesystems(DomainRef) error
	ThawGuestFilesystems(DomainRef) error
}

// GuestNetworkSession is the single allowlisted Guest Agent read used to
// prove a managed guest has consumed its expected network configuration.
type GuestNetworkSession interface {
	GuestNetworkInterfaces(DomainRef) ([]GuestNetworkInterface, error)
}

// GuestNetworkInterface is the bounded raw shape returned by
// guest-network-get-interfaces. The Driver canonicalizes it before RPC.
type GuestNetworkInterface struct {
	Name      string
	MAC       string
	Addresses []GuestNetworkAddress
}

type GuestNetworkAddress struct {
	Address string
	Family  string
	Prefix  uint8
}

// DomainPauseSession is required only when a running backup contains mutable
// firmware state. Suspending vCPUs gives the disk backup point and NVRAM copy
// one bounded consistency boundary; an already paused domain is left paused.
type DomainPauseSession interface {
	SuspendDomain(DomainRef) error
	ResumeDomain(DomainRef) error
}

// DomainLiveMigrationSession is the client-coordinated libvirt v3 surface.
// Definitions and cookies are Provider-owned protocol material; no public API
// or Manager domain model can construct them.
type DomainLiveMigrationSession interface {
	BeginDomainMigration(DomainRef, LiveMigrationOptions) (cookie []byte,
		migrationDefinition string, err error)
	PrepareDomainMigration(LiveMigrationOptions, []byte, string, string,
		string) (cookie []byte, memoryTarget string, err error)
	PerformDomainMigration(DomainRef, LiveMigrationOptions, []byte,
		string, string) (cookie []byte, err error)
	FinishDomainMigration(LiveMigrationOptions, []byte, string, string) (
		DomainRef, []byte, error)
	ConfirmDomainMigration(DomainRef, LiveMigrationOptions, []byte, bool) error
}

// LiveMigrationOptions contains only choices fixed by the platform plan.
// MemoryURI and diskURI are phase-local loopback proxy targets, not product
// configuration and therefore are explicit method arguments above.
type LiveMigrationOptions struct {
	NonShared   bool
	DiskTargets []string
}

// NWFilterSession is optional because most canonical domains have no libvirt
// nwfilter dependency. Adoption requires it only when persistent domain XML
// references an external filter graph.
type NWFilterSession interface {
	LookupNWFilter(string) (document string, found bool, err error)
}

// NWFilterMutationSession is used only by the internal adoption compatibility
// path when an exact protected filter graph must follow a migrated domain.
// Canonical Native VMs never create libvirt nwfilters.
type NWFilterMutationSession interface {
	NWFilterSession
	DefineNWFilter(string) error
	UndefineNWFilter(string) error
}

// BackupJobState is the bounded libvirt backup job observation.
type BackupJobState string

const (
	BackupJobAbsent    BackupJobState = "absent"
	BackupJobRunning   BackupJobState = "running"
	BackupJobSucceeded BackupJobState = "succeeded"
	BackupJobFailed    BackupJobState = "failed"
)

// DomainCheckpointState is the typed subset of libvirt checkpoint metadata
// needed to prove that an incremental base survived a Node restart.
type DomainCheckpointState struct {
	Name    string
	Bitmaps map[string]string
}

// DomainRuntimeStats are cumulative or instantaneous typed libvirt facts from
// one bulk snapshot. Device maps are keyed by the live libvirt target name.
type DomainRuntimeStats struct {
	Power           domain.PowerState
	MemoryUsedBytes domain.Bytes
	CPUTimeNanos    uint64
	MemoryAvailable bool
	CPUAvailable    bool
	Disks           map[string]DomainBlockStats
	Interfaces      map[string]DomainInterfaceStats
}

type DomainBlockStats struct {
	ReadBytes  uint64
	WriteBytes uint64
	ReadOps    uint64
	WriteOps   uint64
}

type DomainInterfaceStats struct {
	RXBytes uint64
	TXBytes uint64
}

type DomainRef struct {
	Name string
	UUID string
}
