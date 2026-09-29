package domain

import (
	"fmt"
	"path"
	"slices"
	"strings"
	"time"
)

// StoragePool is one stable reference to a storage namespace discovered from
// PVE inventory. Native storage never uses this type.
type StoragePool struct {
	ID              StoragePoolID     `json:"id"`
	ProviderID      ProviderID        `json:"provider_id"`
	HostID          *HostID           `json:"host_id,omitzero"`
	Name            string            `json:"name"`
	Shared          bool              `json:"shared"`
	BackendIdentity string            `json:"backend_identity"`
	CapacityBytes   Bytes             `json:"capacity_bytes"`
	Capabilities    []string          `json:"capabilities"`
	Lifecycle       ResourceLifecycle `json:"lifecycle"`
	CreatedAt       time.Time         `json:"created_at"`
	UpdatedAt       time.Time         `json:"updated_at"`
}

// StorageLocation is one administrator-selected Native storage root verified
// by the owning Node. RootPath is an administrative fact and is never exposed
// to Server owners or accepted by Server operations.
type StorageLocation struct {
	ID             StorageLocationID    `json:"id"`
	ProviderID     ProviderID           `json:"provider_id"`
	HostID         HostID               `json:"host_id"`
	Name           string               `json:"name"`
	RootPath       string               `json:"root_path"`
	MountIdentity  string               `json:"mount_identity"`
	Filesystem     string               `json:"filesystem"`
	Device         string               `json:"device"`
	Active         bool                 `json:"active"`
	CapacityBytes  Bytes                `json:"capacity_bytes"`
	UsedBytes      Bytes                `json:"used_bytes"`
	AvailableBytes Bytes                `json:"available_bytes"`
	Qualification  StorageQualification `json:"qualification"`
	Lifecycle      ResourceLifecycle    `json:"lifecycle"`
	ObservedAt     time.Time            `json:"observed_at"`
	CreatedAt      time.Time            `json:"created_at"`
	UpdatedAt      time.Time            `json:"updated_at"`
}

// StorageQualification is the exact bounded I/O behavior observed on one
// StorageLocation. It is produced only by an explicit Node qualification run;
// filesystem names and QEMU version strings never imply these capabilities.
type StorageQualification struct {
	DirectIO         bool      `json:"direct_io"`
	Flush            bool      `json:"flush"`
	FUA              bool      `json:"fua"`
	Discard          bool      `json:"discard"`
	Sparse           bool      `json:"sparse"`
	Reflink          bool      `json:"reflink"`
	PersistentBitmap bool      `json:"persistent_bitmap"`
	IOEngines        []string  `json:"io_engines"`
	QualifiedAt      time.Time `json:"qualified_at"`
}

// Validate checks a canonical qualification result. Optional capabilities may
// be false, but the safe baseline required for any active location is strict.
func (qualification StorageQualification) Validate() error {
	if !qualification.Flush || !qualification.FUA || !qualification.Sparse ||
		qualification.QualifiedAt.IsZero() || len(qualification.IOEngines) == 0 ||
		len(qualification.IOEngines) > 3 || !slices.IsSorted(qualification.IOEngines) {
		return fmt.Errorf("storage qualification lacks the safe baseline")
	}
	for index, engine := range qualification.IOEngines {
		if engine != "threads" && engine != "native" && engine != "io_uring" {
			return fmt.Errorf("storage qualification contains an unknown I/O engine")
		}
		if index > 0 && qualification.IOEngines[index-1] == engine {
			return fmt.Errorf("storage qualification contains a duplicate I/O engine")
		}
	}
	if !slices.Contains(qualification.IOEngines, "threads") {
		return fmt.Errorf("storage qualification lacks the threads I/O baseline")
	}
	return nil
}

// SupportsDiskPolicy reports whether one explicit profile policy is proven by
// this qualification. It never chooses a policy or ranks engines by name.
func (qualification StorageQualification) SupportsDiskPolicy(policy NativeDiskPolicy) bool {
	if qualification.Validate() != nil || policy.Validate() != nil ||
		policy.Discard && !qualification.Discard ||
		(policy.Cache == "none" || policy.Cache == "directsync") && !qualification.DirectIO {
		return false
	}
	return slices.Contains(qualification.IOEngines, policy.IO)
}

// StorageRef is a Provider-discriminated platform storage identity. Exactly
// one field is set; callers never pass a Native host path through this value.
type StorageRef struct {
	PoolID     StoragePoolID     `json:"storage_pool_id,omitempty"`
	LocationID StorageLocationID `json:"storage_location_id,omitempty"`
}

// Validate rejects mixed and empty storage identities.
func (ref StorageRef) Validate() error {
	if (ref.PoolID == "") == (ref.LocationID == "") {
		return fmt.Errorf("storage reference must contain exactly one Provider identity")
	}
	return nil
}

// ProviderKind returns the only Provider family that may own this reference.
func (ref StorageRef) ProviderKind() ProviderKind {
	if ref.PoolID != "" {
		return ProviderKindPVE
	}
	if ref.LocationID != "" {
		return ProviderKindNativeQEMU
	}
	return ""
}

// ID returns the opaque platform resource identity for locks and diagnostics.
func (ref StorageRef) ID() string {
	if ref.PoolID != "" {
		return string(ref.PoolID)
	}
	return string(ref.LocationID)
}

// VolumeLifecycle is the backend storage object lifecycle.
type VolumeLifecycle string

const (
	VolumeLifecycleReserved  VolumeLifecycle = "reserved"
	VolumeLifecycleActive    VolumeLifecycle = "active"
	VolumeLifecycleDetached  VolumeLifecycle = "detached"
	VolumeLifecycleReleased  VolumeLifecycle = "released"
	VolumeLifecycleDeleted   VolumeLifecycle = "deleted"
	VolumeLifecycleUncertain VolumeLifecycle = "uncertain"
)

// VolumeSourceKind identifies the storage namespace that owns one object. It
// does not describe the guest attachment or infer an image format.
type VolumeSourceKind string

const (
	VolumeSourcePVE  VolumeSourceKind = "pve_managed"
	VolumeSourceFile VolumeSourceKind = "file"
)

// VolumeBackingState states whether a Native file has no backing object, has
// a complete chain mapped to StorageLocations, or depends on a protected
// Provider artifact that ordinary storage operations must not reinterpret.
type VolumeBackingState string

const (
	VolumeBackingNone      VolumeBackingState = "none"
	VolumeBackingMapped    VolumeBackingState = "mapped"
	VolumeBackingProtected VolumeBackingState = "protected"
)

// VolumeBacking is one mapped Native backing object, ordered nearest-first.
// ObjectPath is always relative to LocationID and never contains a Host path.
type VolumeBacking struct {
	LocationID   StorageLocationID `json:"location_id"`
	ObjectPath   string            `json:"object_path"`
	Format       string            `json:"format"`
	VirtualBytes Bytes             `json:"virtual_bytes"`
}

// VolumeBitmap is one persistent qcow2 bitmap fact read from the image.
type VolumeBitmap struct {
	Name        string   `json:"name"`
	Granularity uint64   `json:"granularity"`
	Flags       []string `json:"flags,omitempty"`
}

// Volume is a platform-owned storage object with a controlled backend identity.
type Volume struct {
	ID                string             `json:"id"`
	ServerID          ServerID           `json:"server_id"`
	Storage           StorageRef         `json:"storage"`
	SourceKind        VolumeSourceKind   `json:"source_kind"`
	BindingGeneration uint64             `json:"binding_generation"`
	BackendObjectID   string             `json:"backend_object_id,omitempty"`
	ObjectPath        string             `json:"object_path,omitempty"`
	OwnershipMarker   string             `json:"ownership_marker"`
	Format            string             `json:"format"`
	Role              string             `json:"role"`
	DeviceIndex       uint8              `json:"device_index"`
	SizeBytes         Bytes              `json:"size_bytes"`
	AllocatedBytes    Bytes              `json:"allocated_bytes"`
	BackingState      VolumeBackingState `json:"backing_state"`
	BackingChain      []VolumeBacking    `json:"backing_chain,omitempty"`
	Bitmaps           []VolumeBitmap     `json:"bitmaps,omitempty"`
	PendingSizeBytes  *Bytes             `json:"pending_size_bytes,omitzero"`
	ResizeOperationID OperationID        `json:"resize_operation_id,omitempty"`
	Lifecycle         VolumeLifecycle    `json:"lifecycle"`
	OperationID       OperationID        `json:"operation_id"`
	CreatedAt         time.Time          `json:"created_at"`
	UpdatedAt         time.Time          `json:"updated_at"`
	DeletedAt         *time.Time         `json:"deleted_at,omitempty"`
}

// ValidateObjectFacts checks the storage facts independently of lifecycle and
// attachment state. PVE object internals remain opaque; Native file facts are
// exact and contain only StorageLocation-relative references.
func (volume Volume) ValidateObjectFacts() error {
	if volume.Storage.Validate() != nil || volume.SizeBytes == 0 {
		return fmt.Errorf("Volume storage facts are invalid")
	}
	if volume.Storage.PoolID != "" {
		if volume.SourceKind != VolumeSourcePVE || volume.Format != "pve_managed" ||
			volume.ObjectPath != "" || volume.BackingState != VolumeBackingNone ||
			len(volume.BackingChain) != 0 || len(volume.Bitmaps) != 0 {
			return fmt.Errorf("PVE Volume storage facts are invalid")
		}
		return nil
	}
	if volume.SourceKind != VolumeSourceFile || !validVolumeObjectPath(volume.ObjectPath) ||
		(volume.Format != "qcow2" && volume.Format != "raw") ||
		volume.BackingState != VolumeBackingNone && volume.BackingState != VolumeBackingMapped &&
			volume.BackingState != VolumeBackingProtected {
		return fmt.Errorf("Native Volume storage facts are invalid")
	}
	if volume.BackingState == VolumeBackingMapped && len(volume.BackingChain) == 0 ||
		volume.BackingState != VolumeBackingMapped && len(volume.BackingChain) != 0 ||
		len(volume.BackingChain) > 32 || len(volume.Bitmaps) > 64 ||
		volume.Format == "raw" && (volume.BackingState != VolumeBackingNone || len(volume.Bitmaps) != 0) {
		return fmt.Errorf("Native Volume dependency facts are invalid")
	}
	seenBacking := map[string]struct{}{string(volume.Storage.LocationID) + "\x00" + volume.ObjectPath: {}}
	for _, backing := range volume.BackingChain {
		key := string(backing.LocationID) + "\x00" + backing.ObjectPath
		if backing.LocationID == "" || !validVolumeObjectPath(backing.ObjectPath) ||
			(backing.Format != "qcow2" && backing.Format != "raw") || backing.VirtualBytes == 0 {
			return fmt.Errorf("Native Volume backing fact is invalid")
		}
		if _, duplicate := seenBacking[key]; duplicate {
			return fmt.Errorf("Native Volume backing chain is cyclic")
		}
		seenBacking[key] = struct{}{}
	}
	seenBitmap := make(map[string]struct{}, len(volume.Bitmaps))
	for _, bitmap := range volume.Bitmaps {
		if !validVolumeFactToken(bitmap.Name, 160) || bitmap.Granularity == 0 ||
			len(bitmap.Flags) > 8 || !slices.IsSorted(bitmap.Flags) {
			return fmt.Errorf("Native Volume bitmap fact is invalid")
		}
		if _, duplicate := seenBitmap[bitmap.Name]; duplicate {
			return fmt.Errorf("Native Volume bitmap is duplicated")
		}
		seenBitmap[bitmap.Name] = struct{}{}
		for index, flag := range bitmap.Flags {
			if !validVolumeFactToken(flag, 64) || index > 0 && bitmap.Flags[index-1] == flag {
				return fmt.Errorf("Native Volume bitmap flag is invalid")
			}
		}
	}
	return nil
}

func validVolumeObjectPath(value string) bool {
	if value == "" || len(value) > 1024 || path.IsAbs(value) || path.Clean(value) != value ||
		strings.ContainsAny(value, "\x00\r\n\\") {
		return false
	}
	for _, part := range strings.Split(value, "/") {
		if !validVolumeFactToken(part, 160) {
			return false
		}
	}
	return true
}

func validVolumeFactToken(value string, maximum int) bool {
	if value == "" || len(value) > maximum {
		return false
	}
	for _, character := range value {
		if character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' ||
			character >= '0' && character <= '9' || strings.ContainsRune("_.+-", character) {
			continue
		}
		return false
	}
	return true
}

// GrowVolumeIntent contains only the public monotonic capacity request.
type GrowVolumeIntent struct {
	VolumeID      string `json:"volume_id"`
	RequestedSize Bytes  `json:"requested_size"`
}

// VolumeChange identifies the only supported runtime data-disk transitions.
type VolumeChange string

const (
	VolumeCreateAttach VolumeChange = "create_attach"
	VolumeAttach       VolumeChange = "attach"
	VolumeDetach       VolumeChange = "detach"
	VolumeDelete       VolumeChange = "delete"
)

// VolumeDeleteMode states what is promised before the detached storage object
// is released. Discard is an explicit best-effort storage unmap contract, not
// a claim that the underlying media was cryptographically erased.
type VolumeDeleteMode string

const (
	VolumeDeleteLogical VolumeDeleteMode = "logical"
	VolumeDeleteDiscard VolumeDeleteMode = "discard"
)

// Validate rejects unspecified or invented deletion guarantees.
func (mode VolumeDeleteMode) Validate() error {
	if mode != VolumeDeleteLogical && mode != VolumeDeleteDiscard {
		return fmt.Errorf("Volume delete mode is invalid")
	}
	return nil
}

// ChangeVolumeIntent contains only platform resource identities and desired
// capacity. Provider storage names and object references are derived later.
type ChangeVolumeIntent struct {
	Change      VolumeChange     `json:"change"`
	VolumeID    string           `json:"volume_id,omitempty"`
	Storage     StorageRef       `json:"storage"`
	SizeBytes   Bytes            `json:"size_bytes,omitzero"`
	DeviceIndex uint8            `json:"device_index,omitzero"`
	DeleteMode  VolumeDeleteMode `json:"delete_mode,omitempty"`
}

// MountMediaIntent selects one immutable catalog revision and virtual slot.
type MountMediaIntent struct {
	ImageRevisionID ImageRevisionID `json:"image_revision_id"`
	Slot            uint8           `json:"slot"`
}

// EjectMediaIntent selects one current assignment, never a backend object.
type EjectMediaIntent struct {
	AssignmentID string `json:"assignment_id"`
}

// MediaAssignmentState is the durable state of one catalog ISO attachment.
type MediaAssignmentState string

const (
	MediaAssignmentMounting  MediaAssignmentState = "mounting"
	MediaAssignmentMounted   MediaAssignmentState = "mounted"
	MediaAssignmentEjecting  MediaAssignmentState = "ejecting"
	MediaAssignmentUncertain MediaAssignmentState = "uncertain"
	MediaAssignmentEjected   MediaAssignmentState = "ejected"
	MediaAssignmentFailed    MediaAssignmentState = "failed"
)

// MediaAssignment binds one immutable catalog copy to a fixed Server slot.
type MediaAssignment struct {
	ID                string               `json:"id"`
	ServerID          ServerID             `json:"server_id"`
	BindingGeneration uint64               `json:"binding_generation"`
	Slot              uint8                `json:"slot"`
	ImageCopyID       string               `json:"image_copy_id"`
	State             MediaAssignmentState `json:"state"`
	MountOperationID  OperationID          `json:"mount_operation_id"`
	EjectOperationID  OperationID          `json:"eject_operation_id,omitempty"`
	CreatedAt         time.Time            `json:"created_at"`
	UpdatedAt         time.Time            `json:"updated_at"`
	MountedAt         *time.Time           `json:"mounted_at,omitempty"`
	EjectedAt         *time.Time           `json:"ejected_at,omitempty"`
}
