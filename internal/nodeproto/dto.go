package nodeproto

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/version"
)

// EmptyRequest is the explicit payload for methods without parameters.
type EmptyRequest struct{}

// HostNetworkApplyRequest fixes one full-host configuration change.
type HostNetworkApplyRequest struct {
	Operation        OperationMeta                     `json:"operation"`
	ComponentID      domain.HostNetworkID              `json:"component_id"`
	HostID           domain.HostID                     `json:"host_id"`
	InstallationID   string                            `json:"installation_id"`
	ExpectedRevision uint64                            `json:"expected_revision"`
	Configuration    domain.NetworkConfigurationChange `json:"configuration"`
}

func (request HostNetworkApplyRequest) Validate() error {
	if request.Operation.Validate() != nil ||
		!nodeIdentifierPattern.MatchString(string(request.ComponentID)) || request.HostID <= 0 ||
		!nodeIdentifierPattern.MatchString(request.InstallationID) ||
		request.Operation.BindingGeneration != request.ExpectedRevision+1 {
		return fmt.Errorf("Host network Operation identity is invalid")
	}
	return request.Configuration.Validate()
}

// HostNetworkApplyResult is the post-apply configuration read back by the Node.
type HostNetworkApplyResult struct {
	ComponentID   domain.HostNetworkID        `json:"component_id"`
	HostID        domain.HostID               `json:"host_id"`
	Revision      uint64                      `json:"revision"`
	Configuration domain.NetworkConfiguration `json:"configuration"`
}

// Validate checks the identity and availability of the verified snapshot.
func (result HostNetworkApplyResult) Validate() error {
	if !nodeIdentifierPattern.MatchString(string(result.ComponentID)) || result.HostID <= 0 ||
		result.Revision == 0 || result.Configuration.Revision == "" {
		return fmt.Errorf("Host network result is invalid")
	}
	return result.Configuration.Validate()
}

// Matches verifies the readback against the immutable intent.
func (result HostNetworkApplyResult) Matches(request HostNetworkApplyRequest) bool {
	return request.Validate() == nil && result.Validate() == nil &&
		result.ComponentID == request.ComponentID && result.HostID == request.HostID &&
		result.Revision == request.Operation.BindingGeneration && request.Configuration.Matches(result.Configuration)
}

// HostNetworkApplyInputDigest binds the complete typed compare-and-swap.
func HostNetworkApplyInputDigest(request HostNetworkApplyRequest) (string, error) {
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	if err := request.Validate(); err != nil {
		return "", err
	}
	return typedOperationDigest(MethodHostNetworkApply, request)
}

// NativeStorageTarget fixes one administrator-selected Host root to the exact
// mount identity verified by the Node. It is never accepted from a Server
// owner request; Manager derives it from a StorageLocation record.
type NativeStorageTarget struct {
	LocationID    domain.StorageLocationID `json:"location_id"`
	RootPath      string                   `json:"root_path"`
	MountIdentity string                   `json:"mount_identity"`
}

// Validate proves that a Manager-selected Native root is canonical and pinned
// to one Node-observed mount. Provider implementations still re-read the
// mount identity before every filesystem mutation.
func (target NativeStorageTarget) Validate() error {
	if !nodeIdentifierPattern.MatchString(string(target.LocationID)) ||
		!validNativeRootPath(target.RootPath) || !digestPattern.MatchString(target.MountIdentity) {
		return fmt.Errorf("Native storage target is invalid")
	}
	return nil
}

func validNativeRootPath(value string) bool {
	return len(value) >= 2 && len(value) <= 4096 && value[0] == '/' && value != "/" &&
		!strings.ContainsAny(value, "\x00\r\n") && !strings.Contains(value, "//") &&
		!strings.HasSuffix(value, "/") && !strings.Contains(value, "/../") &&
		!strings.HasSuffix(value, "/..") && !strings.Contains(value, "/./") &&
		!strings.HasSuffix(value, "/.")
}

// NativeStorageProbeRequest asks the fixed Native Node to inspect one
// administrator-entered directory. It is a typed read-only RPC, not a generic
// filesystem or shell surface.
type NativeStorageProbeRequest struct {
	RootPath string `json:"root_path"`
}

func (request NativeStorageProbeRequest) Validate() error {
	if !validNativeRootPath(request.RootPath) {
		return fmt.Errorf("Native storage probe path is invalid")
	}
	return nil
}

// NativeStorageProbeResponse is the canonical root and current mount facts an
// administrator must confirm before a StorageLocation can be created.
type NativeStorageProbeResponse struct {
	RootPath       string       `json:"root_path"`
	MountIdentity  string       `json:"mount_identity"`
	Filesystem     string       `json:"filesystem"`
	Device         string       `json:"device"`
	CapacityBytes  domain.Bytes `json:"capacity_bytes"`
	UsedBytes      domain.Bytes `json:"used_bytes"`
	AvailableBytes domain.Bytes `json:"available_bytes"`
	ObservedAt     time.Time    `json:"observed_at"`
}

func (response NativeStorageProbeResponse) Validate() error {
	if !validNativeRootPath(response.RootPath) || !digestPattern.MatchString(response.MountIdentity) ||
		response.Filesystem == "" || len(response.Filesystem) > 64 || strings.ContainsAny(response.Filesystem, "\x00\r\n") ||
		response.Device == "" || len(response.Device) > 128 || strings.ContainsAny(response.Device, "\x00\r\n") ||
		response.CapacityBytes == 0 || response.UsedBytes > response.CapacityBytes ||
		response.AvailableBytes > response.CapacityBytes || response.ObservedAt.IsZero() {
		return fmt.Errorf("Native storage probe response is invalid")
	}
	return nil
}

// NativeStorageQualificationRequest starts the bounded, write-producing test
// only after an administrator has reviewed the read-only probe result.
type NativeStorageQualificationRequest struct {
	RootPath string `json:"root_path"`
}

func (request NativeStorageQualificationRequest) Validate() error {
	return NativeStorageProbeRequest{RootPath: request.RootPath}.Validate()
}

// NativeStorageQualificationResponse binds the current mount observation to
// the exact qualification run persisted by the platform.
type NativeStorageQualificationResponse struct {
	Probe         NativeStorageProbeResponse  `json:"probe"`
	Qualification domain.StorageQualification `json:"qualification"`
}

func (response NativeStorageQualificationResponse) Validate() error {
	if response.Probe.Validate() != nil || response.Qualification.Validate() != nil ||
		response.Qualification.QualifiedAt.Before(response.Probe.ObservedAt) {
		return fmt.Errorf("Native storage qualification response is invalid")
	}
	return nil
}

// NativeImageImportTarget identifies one generated object inside a verified
// StorageLocation. The path is relative and generated by the platform.
type NativeImageImportTarget struct {
	Location   NativeStorageTarget `json:"location"`
	ObjectPath string              `json:"object_path"`
}

// PVEImageImportTarget identifies one reserved QEMU template and controlled
// PVE storage. The source path is always generated locally by the Node.
type PVEImageImportTarget struct {
	Storage      string                       `json:"storage"`
	VMID         uint32                       `json:"vmid"`
	Name         string                       `json:"name"`
	Architecture string                       `json:"architecture"`
	Firmware     domain.GuestFirmwareContract `json:"firmware"`
}

// PVEMediaImportTarget identifies one generated ISO filename in controlled
// PVE storage. No user-provided PVE volume ID or host path crosses this API.
type PVEMediaImportTarget struct {
	Storage  string `json:"storage"`
	Filename string `json:"filename"`
}

// ImageImportRequest binds a transient HTTP(S) bearer URL, an optional content
// expectation, and one typed storage target. SourceURL is cleared before
// journaling.
type ImageImportRequest struct {
	Operation    OperationMeta            `json:"operation"`
	TransferID   domain.DataTransferID    `json:"transfer_id"`
	RevisionID   domain.ImageRevisionID   `json:"revision_id"`
	Storage      domain.StorageRef        `json:"storage"`
	Manifest     domain.ObjectManifest    `json:"manifest"`
	MaximumBytes domain.Bytes             `json:"maximum_bytes"`
	Format       string                   `json:"format"`
	PVE          *PVEImageImportTarget    `json:"pve,omitempty"`
	PVEMedia     *PVEMediaImportTarget    `json:"pve_media,omitempty"`
	Native       *NativeImageImportTarget `json:"native,omitempty"`
	SourceURL    []byte                   `json:"source_url,omitempty"`
}

// Validate checks the complete transient dispatch form.
func (request ImageImportRequest) Validate() error {
	return request.validate(true)
}

// ValidateIntent checks the secret-free form retained in the Node journal.
func (request ImageImportRequest) ValidateIntent() error {
	return request.validate(false)
}

func (request ImageImportRequest) validate(requireSource bool) error {
	if request.Operation.Validate() != nil ||
		!nodeIdentifierPattern.MatchString(string(request.TransferID)) ||
		!nodeIdentifierPattern.MatchString(string(request.RevisionID)) ||
		request.Storage.Validate() != nil ||
		!nodeIdentifierPattern.MatchString(request.Manifest.ObjectID) ||
		request.Manifest.Digest != "" && !digestPattern.MatchString(request.Manifest.Digest) ||
		request.Manifest.SizeBytes > 0 && request.Manifest.Digest == "" ||
		request.MaximumBytes == 0 || request.MaximumBytes > domain.MaximumCatalogImageBytes ||
		request.Manifest.SizeBytes > request.MaximumBytes ||
		request.Manifest.ChunkSize < 64<<10 || request.Manifest.ChunkSize > 16<<20 ||
		request.Manifest.ChunkSize&(request.Manifest.ChunkSize-1) != 0 ||
		(request.Format != "qcow2" && request.Format != "raw" && request.Format != "iso") ||
		boolCount(request.PVE != nil, request.PVEMedia != nil, request.Native != nil) != 1 {
		return fmt.Errorf("image import request is invalid")
	}
	if request.PVE != nil {
		if request.Storage.ProviderKind() != domain.ProviderKindPVE {
			return fmt.Errorf("PVE image import storage is invalid")
		}
		target := request.PVE
		if request.Format == "iso" || !nativeNamePattern.MatchString(target.Storage) ||
			target.VMID < 100 || target.VMID > 999999999 || !nativeNamePattern.MatchString(target.Name) ||
			(target.Architecture != "x86_64" && target.Architecture != "aarch64") ||
			target.Firmware.Validate() != nil || target.Firmware.TPMModel != "" ||
			target.Architecture == "aarch64" && target.Firmware.Type != "uefi" {
			return fmt.Errorf("PVE image import target is invalid")
		}
	} else if request.PVEMedia != nil {
		if request.Storage.ProviderKind() != domain.ProviderKindPVE {
			return fmt.Errorf("PVE media import storage is invalid")
		}
		target := request.PVEMedia
		if request.Format != "iso" || !pveStoragePattern.MatchString(target.Storage) ||
			!nativeObjectPattern.MatchString(target.Filename) || !strings.HasSuffix(target.Filename, ".iso") {
			return fmt.Errorf("PVE media import target is invalid")
		}
	} else {
		if request.Storage.ProviderKind() != domain.ProviderKindNativeQEMU {
			return fmt.Errorf("Native image import storage is invalid")
		}
		target := request.Native
		if target.Location.Validate() != nil || !nativeObjectPattern.MatchString(target.ObjectPath) {
			return fmt.Errorf("Native image import target is invalid")
		}
	}
	if requireSource {
		if len(request.SourceURL) < len("http://a.b/") || len(request.SourceURL) > 2048 ||
			!utf8.Valid(request.SourceURL) || bytes.IndexByte(request.SourceURL, 0) >= 0 ||
			bytes.IndexByte(request.SourceURL, '\r') >= 0 || bytes.IndexByte(request.SourceURL, '\n') >= 0 {
			return fmt.Errorf("image import source is invalid")
		}
	} else if len(request.SourceURL) != 0 {
		return fmt.Errorf("journaled image import contains a source secret")
	}
	return nil
}

// AcceptsContent verifies downloaded source facts against the optional digest,
// optional exact size, and mandatory upper bound.
func (request ImageImportRequest) AcceptsContent(digest string, size domain.Bytes) bool {
	return digestPattern.MatchString(digest) && size > 0 && size <= request.MaximumBytes &&
		(request.Manifest.Digest == "" || request.Manifest.Digest == digest) &&
		(request.Manifest.SizeBytes == 0 || request.Manifest.SizeBytes == size)
}

// ImageImportResult is the verified immutable storage fact returned by a Node.
type ImageImportResult struct {
	TransferID domain.DataTransferID  `json:"transfer_id"`
	RevisionID domain.ImageRevisionID `json:"revision_id"`
	Storage    domain.StorageRef      `json:"storage"`
	Ref        domain.ImageCopyRef    `json:"ref"`
	Digest     string                 `json:"digest"`
	SizeBytes  domain.Bytes           `json:"size_bytes"`
	Format     string                 `json:"format"`
	ReadOnly   bool                   `json:"read_only"`
}

// Validate rejects a result that cannot represent a complete verified copy.
func (result ImageImportResult) Validate() error {
	if !nodeIdentifierPattern.MatchString(string(result.TransferID)) ||
		!nodeIdentifierPattern.MatchString(string(result.RevisionID)) ||
		result.Storage.Validate() != nil || !digestPattern.MatchString(result.Digest) ||
		result.SizeBytes == 0 || (result.Format != "qcow2" && result.Format != "raw" && result.Format != "iso") ||
		!result.ReadOnly {
		return fmt.Errorf("image import result is invalid")
	}
	if boolCount(result.Ref.PVE != nil, result.Ref.PVEMedia != nil, result.Ref.Native != nil) != 1 {
		return fmt.Errorf("image import result Provider ref is invalid")
	}
	if result.Ref.PVE != nil {
		if result.Storage.ProviderKind() != domain.ProviderKindPVE {
			return fmt.Errorf("PVE image import storage is invalid")
		}
		pve := result.Ref.PVE
		if pve.GuestType != domain.PVEGuestTypeQEMU || pve.TemplateVMID < 100 || pve.TemplateVMID > 999999999 ||
			pve.SystemDisk != "scsi0" || result.Format == "iso" {
			return fmt.Errorf("PVE image import result is invalid")
		}
	} else if result.Ref.PVEMedia != nil {
		if result.Storage.ProviderKind() != domain.ProviderKindPVE {
			return fmt.Errorf("PVE media import storage is invalid")
		}
		if result.Format != "iso" || !pveVolumeIDPattern.MatchString(result.Ref.PVEMedia.VolumeID) ||
			!strings.Contains(result.Ref.PVEMedia.VolumeID, ":iso/") {
			return fmt.Errorf("PVE media import result is invalid")
		}
	} else if result.Storage.ProviderKind() != domain.ProviderKindNativeQEMU ||
		!nativeObjectPattern.MatchString(result.Ref.Native.ObjectPath) {
		return fmt.Errorf("Native image import result is invalid")
	}
	return nil
}

// Matches verifies that a result is the exact realization requested by one
// immutable image import intent.
func (result ImageImportResult) Matches(request ImageImportRequest) bool {
	if result.Validate() != nil || request.ValidateIntent() != nil ||
		result.TransferID != request.TransferID || result.RevisionID != request.RevisionID ||
		result.Storage != request.Storage || !request.AcceptsContent(result.Digest, result.SizeBytes) ||
		result.Format != request.Format {
		return false
	}
	if request.PVE != nil {
		return result.Ref.PVE != nil && result.Ref.PVE.TemplateVMID == request.PVE.VMID
	}
	if request.PVEMedia != nil {
		return result.Ref.PVEMedia != nil &&
			result.Ref.PVEMedia.VolumeID == request.PVEMedia.Storage+":iso/"+request.PVEMedia.Filename
	}
	return result.Ref.Native != nil &&
		result.Ref.Native.ObjectPath == request.Native.ObjectPath
}

// PVEImageDeleteTarget binds deletion to the original catalog marker and one
// controlled storage/template identity.
type PVEImageDeleteTarget struct {
	Storage              string                 `json:"storage"`
	CreatedByOperationID domain.OperationID     `json:"created_by_operation_id"`
	Ref                  domain.PVEImageCopyRef `json:"ref"`
}

// PVEMediaDeleteTarget binds deletion to the exact generated PVE ISO volume.
type PVEMediaDeleteTarget struct {
	Storage  string `json:"storage"`
	VolumeID string `json:"volume_id"`
}

// ImageDeleteRequest deletes one exact unreferenced immutable copy.
type ImageDeleteRequest struct {
	Operation  OperationMeta            `json:"operation"`
	CopyID     string                   `json:"copy_id"`
	RevisionID domain.ImageRevisionID   `json:"revision_id"`
	Storage    domain.StorageRef        `json:"storage"`
	Digest     string                   `json:"digest"`
	SizeBytes  domain.Bytes             `json:"size_bytes"`
	Format     string                   `json:"format"`
	PVE        *PVEImageDeleteTarget    `json:"pve,omitempty"`
	PVEMedia   *PVEMediaDeleteTarget    `json:"pve_media,omitempty"`
	Native     *NativeImageImportTarget `json:"native,omitempty"`
}

func (request ImageDeleteRequest) Validate() error {
	if request.Operation.Validate() != nil || !nodeIdentifierPattern.MatchString(request.CopyID) ||
		!nodeIdentifierPattern.MatchString(string(request.RevisionID)) ||
		request.Storage.Validate() != nil || !digestPattern.MatchString(request.Digest) ||
		request.SizeBytes == 0 || (request.Format != "qcow2" && request.Format != "raw" && request.Format != "iso") ||
		boolCount(request.PVE != nil, request.PVEMedia != nil, request.Native != nil) != 1 {
		return fmt.Errorf("image delete request is invalid")
	}
	if request.PVE != nil {
		if request.Storage.ProviderKind() != domain.ProviderKindPVE {
			return fmt.Errorf("PVE image delete storage is invalid")
		}
		target := request.PVE
		if request.Format == "iso" || !nativeNamePattern.MatchString(target.Storage) ||
			!nodeIdentifierPattern.MatchString(string(target.CreatedByOperationID)) ||
			target.Ref.GuestType != domain.PVEGuestTypeQEMU || target.Ref.TemplateVMID < 100 ||
			target.Ref.TemplateVMID > 999999999 || target.Ref.SystemDisk != "scsi0" {
			return fmt.Errorf("PVE image delete target is invalid")
		}
		return nil
	}
	if request.PVEMedia != nil {
		if request.Storage.ProviderKind() != domain.ProviderKindPVE {
			return fmt.Errorf("PVE media delete storage is invalid")
		}
		target := request.PVEMedia
		if request.Format != "iso" || !pveStoragePattern.MatchString(target.Storage) ||
			!pveVolumeIDPattern.MatchString(target.VolumeID) ||
			!strings.HasPrefix(target.VolumeID, target.Storage+":iso/") {
			return fmt.Errorf("PVE media delete target is invalid")
		}
		return nil
	}
	target := request.Native
	if request.Storage.ProviderKind() != domain.ProviderKindNativeQEMU {
		return fmt.Errorf("Native image delete storage is invalid")
	}
	if target.Location.Validate() != nil || !nativeObjectPattern.MatchString(target.ObjectPath) {
		return fmt.Errorf("Native image delete target is invalid")
	}
	return nil
}

// ImageDeleteResult proves that the exact copy no longer exists.
type ImageDeleteResult struct {
	CopyID  string `json:"copy_id"`
	Deleted bool   `json:"deleted"`
}

func (result ImageDeleteResult) Validate() error {
	if !nodeIdentifierPattern.MatchString(result.CopyID) || !result.Deleted {
		return fmt.Errorf("image delete result is invalid")
	}
	return nil
}

// HelloRequest proves the expected Host installation and business protocol.
type HelloRequest struct {
	ExpectedInstallationID string             `json:"expected_installation_id"`
	ExpectedProfile        domain.NodeProfile `json:"expected_profile"`
	BusinessProtocol       Protocol           `json:"business_protocol"`
}

// ReleaseUpdateState is the durable local phase reported during a Node update.
type ReleaseUpdateState string

const (
	ReleaseUpdateStaging           ReleaseUpdateState = "staging"
	ReleaseUpdateStaged            ReleaseUpdateState = "staged"
	ReleaseUpdateCandidateHealthy  ReleaseUpdateState = "candidate_healthy"
	ReleaseUpdateActivationPending ReleaseUpdateState = "activation_pending"
	ReleaseUpdateCandidateActive   ReleaseUpdateState = "candidate_active"
	ReleaseUpdateRollbackPending   ReleaseUpdateState = "rollback_pending"
	ReleaseUpdateCommitted         ReleaseUpdateState = "committed"
	ReleaseUpdateRolledBack        ReleaseUpdateState = "rolled_back"
	ReleaseUpdateAborted           ReleaseUpdateState = "aborted"
)

// ReleaseUpdateFact lets the Panel resume the exact local transition instead
// of restarting an already advanced release from staging.
type ReleaseUpdateFact struct {
	UpdateID        string             `json:"update_id"`
	CandidateDigest string             `json:"candidate_digest"`
	PreviousDigest  string             `json:"previous_digest"`
	State           ReleaseUpdateState `json:"state"`
}

// Validate rejects an update fact that cannot address one exact transition.
func (fact ReleaseUpdateFact) Validate() error {
	if !nodeIdentifierPattern.MatchString(fact.UpdateID) ||
		!digestPattern.MatchString(fact.CandidateDigest) || !digestPattern.MatchString(fact.PreviousDigest) {
		return fmt.Errorf("release update fact is invalid")
	}
	switch fact.State {
	case ReleaseUpdateStaging, ReleaseUpdateStaged, ReleaseUpdateCandidateHealthy,
		ReleaseUpdateActivationPending, ReleaseUpdateCandidateActive,
		ReleaseUpdateRollbackPending, ReleaseUpdateCommitted,
		ReleaseUpdateRolledBack, ReleaseUpdateAborted:
		return nil
	default:
		return fmt.Errorf("release update fact is invalid")
	}
}

// HelloResponse identifies one installed Node artifact and its observed capabilities.
type HelloResponse struct {
	InstallationID   string               `json:"installation_id"`
	OperatingSystem  string               `json:"operating_system"`
	Architecture     string               `json:"architecture"`
	Profile          domain.NodeProfile   `json:"profile"`
	Version          string               `json:"version"`
	ReleaseDigest    string               `json:"release_digest"`
	BusinessProtocol Protocol             `json:"business_protocol"`
	HostBootID       string               `json:"host_boot_id"`
	Capabilities     domain.CapabilitySet `json:"capabilities"`
	UTC              time.Time            `json:"utc"`
	ReleaseUpdate    *ReleaseUpdateFact   `json:"release_update,omitempty"`
}

// HostInitializeResponse confirms that the fixed-profile local prerequisites
// are ready. Package names and commands remain owned by the Node release.
type HostInitializeResponse struct {
	Ready bool `json:"ready"`
}

func (response HostInitializeResponse) Validate() error {
	if !response.Ready {
		return fmt.Errorf("Host initialization response is invalid")
	}
	return nil
}

// HostIdentityChange addresses only the current installed Node and two exact
// Ed25519 public keys. The Node owns the authorized_keys path and forced
// command; neither is accepted from the Panel.
type HostIdentityChange struct {
	InstallationID     string `json:"installation_id"`
	PreviousPublicKey  string `json:"previous_public_key"`
	CandidatePublicKey string `json:"candidate_public_key"`
}

// Validate rejects arbitrary key types, comments, and multiline content.
func (request HostIdentityChange) Validate() error {
	if !nodeIdentifierPattern.MatchString(request.InstallationID) ||
		!boundedEd25519PublicKey(request.PreviousPublicKey) ||
		!boundedEd25519PublicKey(request.CandidatePublicKey) ||
		request.PreviousPublicKey == request.CandidatePublicKey {
		return fmt.Errorf("Host identity change is invalid")
	}
	return nil
}

// HostIdentityRevoke removes the final exact Manager key during Host removal.
type HostIdentityRevoke struct {
	InstallationID string `json:"installation_id"`
	PublicKey      string `json:"public_key"`
}

// Validate rejects an ambiguous revoke target.
func (request HostIdentityRevoke) Validate() error {
	if !nodeIdentifierPattern.MatchString(request.InstallationID) || !boundedEd25519PublicKey(request.PublicKey) {
		return fmt.Errorf("Host identity revoke is invalid")
	}
	return nil
}

// HostIdentityKeys reports only the committed public-key set.
type HostIdentityKeys struct {
	InstallationID string   `json:"installation_id"`
	PublicKeys     []string `json:"public_keys"`
}

type ControlIdentityPrepareRequest struct {
	InstallationID string `json:"installation_id"`
}

func (request ControlIdentityPrepareRequest) Validate() error {
	if !nodeIdentifierPattern.MatchString(request.InstallationID) {
		return fmt.Errorf("control identity prepare request is invalid")
	}
	return nil
}

type ControlIdentityPrepareResponse struct {
	InstallationID          string    `json:"installation_id"`
	CurrentFingerprint      string    `json:"current_fingerprint"`
	CurrentExpiresAt        time.Time `json:"current_expires_at"`
	CandidateKeyFingerprint string    `json:"candidate_key_fingerprint"`
	CSR                     []byte    `json:"csr"`
}

func (response ControlIdentityPrepareResponse) Validate() error {
	block, rest := pem.Decode(response.CSR)
	if !nodeIdentifierPattern.MatchString(response.InstallationID) ||
		!digestPattern.MatchString(response.CurrentFingerprint) ||
		!digestPattern.MatchString(response.CandidateKeyFingerprint) ||
		response.CurrentExpiresAt.IsZero() || len(response.CSR) > 16<<10 ||
		block == nil || block.Type != "CERTIFICATE REQUEST" || len(bytes.TrimSpace(rest)) != 0 {
		return fmt.Errorf("control identity prepare response is invalid")
	}
	return nil
}

type ControlIdentityInstallRequest struct {
	InstallationID          string `json:"installation_id"`
	CandidateKeyFingerprint string `json:"candidate_key_fingerprint"`
	CertificateFingerprint  string `json:"certificate_fingerprint"`
	Certificate             []byte `json:"certificate"`
}

func (request ControlIdentityInstallRequest) Validate() error {
	block, rest := pem.Decode(request.Certificate)
	if !nodeIdentifierPattern.MatchString(request.InstallationID) ||
		!digestPattern.MatchString(request.CandidateKeyFingerprint) ||
		!digestPattern.MatchString(request.CertificateFingerprint) ||
		len(request.Certificate) > 16<<10 || block == nil || block.Type != "CERTIFICATE" ||
		len(bytes.TrimSpace(rest)) != 0 {
		return fmt.Errorf("control identity install request is invalid")
	}
	return nil
}

type ControlIdentityInstallResponse struct {
	InstallationID string    `json:"installation_id"`
	Fingerprint    string    `json:"fingerprint"`
	ExpiresAt      time.Time `json:"expires_at"`
	Restarting     bool      `json:"restarting"`
}

func (response ControlIdentityInstallResponse) Validate() error {
	if !nodeIdentifierPattern.MatchString(response.InstallationID) ||
		!digestPattern.MatchString(response.Fingerprint) || response.ExpiresAt.IsZero() || !response.Restarting {
		return fmt.Errorf("control identity install response is invalid")
	}
	return nil
}

// HostRemovalRequest binds the one-way local uninstall to the current Node
// installation and, when SSH management is installed, its exact final Manager
// key. Paths and commands are owned by the installed Node and never supplied
// by the Panel.
type HostRemovalRequest struct {
	InstallationID string `json:"installation_id"`
	PublicKey      string `json:"public_key"`
}

func (request HostRemovalRequest) Validate() error {
	if !nodeIdentifierPattern.MatchString(request.InstallationID) ||
		request.PublicKey != "" && !boundedEd25519PublicKey(request.PublicKey) {
		return fmt.Errorf("Host removal request is invalid")
	}
	return nil
}

// HostRemovalResponse reports the durable local removal boundary. "prepared"
// is reversible; "removed" means the fixed cleanup helper completed and the
// current daemon will exit after returning this response.
type HostRemovalResponse struct {
	InstallationID string `json:"installation_id"`
	OperationID    string `json:"operation_id"`
	Phase          string `json:"phase"`
}

func (response HostRemovalResponse) Validate() error {
	if !nodeIdentifierPattern.MatchString(response.InstallationID) ||
		!nodeIdentifierPattern.MatchString(response.OperationID) ||
		(response.Phase != "prepared" && response.Phase != "removed") {
		return fmt.Errorf("Host removal response is invalid")
	}
	return nil
}

// Validate constrains the rotation response to zero, one, or two unique keys.
func (response HostIdentityKeys) Validate() error {
	if !nodeIdentifierPattern.MatchString(response.InstallationID) || len(response.PublicKeys) > 2 {
		return fmt.Errorf("Host identity key response is invalid")
	}
	for index, key := range response.PublicKeys {
		if !boundedEd25519PublicKey(key) || index > 0 && key == response.PublicKeys[index-1] {
			return fmt.Errorf("Host identity key response is invalid")
		}
	}
	return nil
}

func boundedEd25519PublicKey(value string) bool {
	return len(value) >= 40 && len(value) <= 1024 && strings.HasPrefix(value, "ssh-ed25519 ") &&
		strings.TrimSpace(value) == value && !strings.ContainsAny(value, "\x00\r\n\t") &&
		len(strings.Fields(value)) == 2
}

// Validate rejects an incomplete or ambiguous installed Node identity.
func (response HelloResponse) Validate() error {
	if !nodeIdentifierPattern.MatchString(response.InstallationID) || response.OperatingSystem != "linux" ||
		(response.Architecture != "amd64" && response.Architecture != "arm64") ||
		(response.Profile != domain.NodeProfilePVE && response.Profile != domain.NodeProfileNativeQEMU) ||
		version.Validate(response.Version) != nil || len(response.Version) > 128 ||
		!digestPattern.MatchString(response.ReleaseDigest) || response.BusinessProtocol != ProtocolBusinessV1 ||
		!bootIDPattern.MatchString(response.HostBootID) || response.Capabilities.Validate() != nil || response.UTC.IsZero() ||
		response.ReleaseUpdate != nil && response.ReleaseUpdate.Validate() != nil {
		return fmt.Errorf("Node hello response is invalid")
	}
	return nil
}

// WorkspaceCleanupStatus records the latest completed local workspace sweep.
// An absent status means no sweep has completed since this daemon started.
type WorkspaceCleanupStatus struct {
	Error string `json:"error,omitempty"`
}

// Validate bounds an administrator-visible filesystem diagnostic.
func (status WorkspaceCleanupStatus) Validate() error {
	if len(status.Error) > 2048 || strings.ContainsAny(status.Error, "\x00\r\n") {
		return fmt.Errorf("workspace cleanup diagnostic is invalid")
	}
	return nil
}

// HealthResponse keeps Daemon, Driver, journal, and Meter facts separate. The
// authenticated gRPC connection itself is the transport health fact.
type HealthResponse struct {
	WorkspaceCleanup  *WorkspaceCleanupStatus         `json:"workspace_cleanup,omitempty"`
	DaemonReady       bool                            `json:"daemon_ready"`
	DriverReady       bool                            `json:"driver_ready"`
	JournalReady      bool                            `json:"journal_ready"`
	ReleaseReady      bool                            `json:"release_ready"`
	MeterReady        bool                            `json:"meter_ready"`
	ClockSynchronized bool                            `json:"clock_synchronized"`
	ClockOffsetMillis int64                           `json:"clock_offset_millis"`
	FreeStateBytes    uint64                          `json:"free_state_bytes"`
	FreeReleaseBytes  uint64                          `json:"free_release_bytes"`
	MeterBacklogBytes uint64                          `json:"meter_backlog_bytes"`
	LoadAverage       *domain.LoadAverage             `json:"load_average,omitempty"`
	KSM               domain.HostKSMStatus            `json:"ksm"`
	AppliedHostState  *domain.AppliedHostStateSummary `json:"applied_host_state,omitempty"`
	CheckedAt         time.Time                       `json:"checked_at"`
	ProblemCode       string                          `json:"problem_code,omitempty"`
}

// Validate rejects incomplete or unbounded Daemon health facts.
func (response HealthResponse) Validate() error {
	if response.WorkspaceCleanup != nil && response.WorkspaceCleanup.Validate() != nil {
		return fmt.Errorf("Node workspace cleanup response is invalid")
	}
	if response.CheckedAt.IsZero() || len(response.ProblemCode) > 128 ||
		strings.ContainsAny(response.ProblemCode, "\x00\r\n") || response.KSM.Validate() != nil ||
		response.LoadAverage != nil && response.LoadAverage.Validate() != nil {
		return fmt.Errorf("Node health response is invalid")
	}
	if summary := response.AppliedHostState; summary != nil &&
		(summary.Generation == 0 || summary.CommittedAt.IsZero() ||
			summary.NICPolicyGeneration == 0 || !digestPattern.MatchString(summary.NICPolicyDigest)) {
		return fmt.Errorf("Node applied Host state summary is invalid")
	}
	return nil
}

// HostKSMApplyRequest binds one idempotent service-policy change to the
// authenticated Node installation.
type HostKSMApplyRequest struct {
	InstallationID string `json:"installation_id"`
	Enabled        bool   `json:"enabled"`
}

// Validate rejects an unbound Host policy mutation.
func (request HostKSMApplyRequest) Validate() error {
	if !nodeIdentifierPattern.MatchString(request.InstallationID) {
		return fmt.Errorf("Host KSM apply request is invalid")
	}
	return nil
}

// HostKSMApplyResponse proves the persistent service policy after mutation.
type HostKSMApplyResponse struct {
	InstallationID string               `json:"installation_id"`
	Status         domain.HostKSMStatus `json:"status"`
}

// Validate rejects a response that cannot identify a manageable Host policy.
func (response HostKSMApplyResponse) Validate() error {
	if !nodeIdentifierPattern.MatchString(response.InstallationID) ||
		response.Status.Validate() != nil || !response.Status.Supported ||
		response.Status.ProblemCode != "" {
		return fmt.Errorf("Host KSM apply response is invalid")
	}
	return nil
}

// ProviderProbeResponse is the capability and topology fact read locally by
// the fixed-profile Driver. It contains no credential or arbitrary config.
type ProviderProbeResponse struct {
	Profile           domain.NodeProfile       `json:"profile"`
	CapturedAt        time.Time                `json:"captured_at"`
	Capabilities      domain.CapabilitySet     `json:"capabilities"`
	RepositorySupport domain.RepositorySupport `json:"repository_support"`
	PVE               *PVEProviderProbe        `json:"pve,omitempty"`
	Native            *NativeProviderProbe     `json:"native,omitempty"`
}

// PVEProviderProbe identifies one local PVE node and its control domain.
type PVEProviderProbe struct {
	Version         string           `json:"version"`
	ClusterIdentity string           `json:"cluster_identity"`
	ClusterName     string           `json:"cluster_name,omitempty"`
	NodeName        string           `json:"node_name"`
	Quorate         bool             `json:"quorate"`
	Nodes           []PVEClusterNode `json:"nodes"`
	CPUTypes        []string         `json:"cpu_types,omitempty"`
}

// PVEClusterNode is one bounded topology member returned by the local API.
type PVEClusterNode struct {
	Name   string `json:"name"`
	NodeID uint32 `json:"node_id,omitempty"`
	Online bool   `json:"online"`
}

// NativeProviderProbe reports the fixed local libvirt/KVM trust boundary.
type NativeProviderProbe struct {
	HostIdentity     string                           `json:"host_identity"`
	LibvirtVersion   string                           `json:"libvirt_version"`
	QEMUVersion      string                           `json:"qemu_version"`
	SecurityDriver   string                           `json:"security_driver"`
	OperatingSystem  domain.NativeHostOS              `json:"operating_system"`
	KVMAvailable     bool                             `json:"kvm_available"`
	CgroupV2         bool                             `json:"cgroup_v2"`
	QEMUUser         string                           `json:"qemu_user,omitempty"`
	QEMUUserVerified bool                             `json:"qemu_user_verified"`
	PrivilegedQEMU   bool                             `json:"privileged_qemu"`
	TimeSynchronized bool                             `json:"time_synchronized"`
	Migration        domain.NativeMigrationCapability `json:"migration"`
	CPUModel         string                           `json:"cpu_model"`
	HostCPU          domain.NativeHostCPU             `json:"host_cpu"`
	Machines         []domain.NativeMachineCapability `json:"machines"`
}

// Validate rejects ambiguous profile/topology responses.
func (response ProviderProbeResponse) Validate() error {
	if response.CapturedAt.IsZero() || response.Capabilities.Validate() != nil ||
		response.RepositorySupport.Validate() != nil {
		return fmt.Errorf("Provider probe is invalid")
	}
	switch response.Profile {
	case domain.NodeProfilePVE:
		if response.PVE == nil || response.Native != nil || response.PVE.Version == "" || len(response.PVE.Version) > 128 ||
			response.PVE.ClusterIdentity == "" || len(response.PVE.ClusterIdentity) > 256 ||
			!pveGuestNamePattern.MatchString(response.PVE.NodeName) || len(response.PVE.Nodes) == 0 ||
			len(response.PVE.Nodes) > 256 || len(response.PVE.CPUTypes) > 512 ||
			!slices.IsSorted(response.PVE.CPUTypes) {
			return fmt.Errorf("PVE Provider probe is invalid")
		}
		for index, cpuType := range response.PVE.CPUTypes {
			if !domain.ValidCPUType(cpuType) || index > 0 && response.PVE.CPUTypes[index-1] == cpuType {
				return fmt.Errorf("PVE Provider CPU types are invalid")
			}
		}
		seen := make(map[string]struct{}, len(response.PVE.Nodes))
		local := false
		for _, node := range response.PVE.Nodes {
			if !pveGuestNamePattern.MatchString(node.Name) {
				return fmt.Errorf("PVE Provider topology is invalid")
			}
			if _, exists := seen[node.Name]; exists {
				return fmt.Errorf("PVE Provider topology contains a duplicate node")
			}
			seen[node.Name] = struct{}{}
			if node.Name == response.PVE.NodeName {
				local = node.Online
			}
		}
		if !local {
			return fmt.Errorf("PVE Provider local node is not online")
		}
	case domain.NodeProfileNativeQEMU:
		if response.PVE != nil || response.Native == nil ||
			!nodeIdentifierPattern.MatchString(response.Native.HostIdentity) ||
			!boundedSingleLine(response.Native.LibvirtVersion, 64) ||
			!boundedSingleLine(response.Native.QEMUVersion, 64) ||
			(response.Native.QEMUUser != "" && !boundedSingleLine(response.Native.QEMUUser, 128)) ||
			response.Native.QEMUUserVerified && response.Native.QEMUUser == "" ||
			response.Native.OperatingSystem.Validate() != nil ||
			(response.Native.SecurityDriver != "apparmor" && response.Native.SecurityDriver != "selinux" &&
				response.Native.SecurityDriver != "none") || response.Native.HostCPU.Validate() != nil ||
			response.Native.Migration.Validate() != nil ||
			len(response.Native.Machines) > domain.MaxNativeMachineCapabilities {
			return fmt.Errorf("Native Provider probe is invalid")
		}
		for index, machine := range response.Native.Machines {
			if machine.Validate() != nil || index > 0 &&
				(response.Native.Machines[index-1].Architecture > machine.Architecture ||
					response.Native.Machines[index-1].Architecture == machine.Architecture &&
						response.Native.Machines[index-1].Machine >= machine.Machine) {
				return fmt.Errorf("Native Provider machine capabilities are invalid")
			}
		}
	default:
		return fmt.Errorf("Provider probe profile is invalid")
	}
	return nil
}

// ValidateFor binds a structurally valid live probe to one signed Node release.
// Runtime Provider capabilities may narrow the release surface, but never
// extend it or change the fixed profile.
func (response ProviderProbeResponse) ValidateFor(profile domain.NodeProfile,
	releaseCapabilities domain.CapabilitySet) error {
	if response.Validate() != nil || profile.ProviderKind() == "" ||
		len(releaseCapabilities) == 0 || releaseCapabilities.Validate() != nil || response.Profile != profile ||
		!releaseCapabilities.ContainsAll(response.Capabilities) {
		return fmt.Errorf("Provider probe does not fit the Node release contract")
	}
	return nil
}

// ReleaseStageRequest binds one typed artifact stream to a signed manifest and
// one durable update transaction. The stream bytes contain only that artifact.
type ReleaseStageRequest struct {
	UpdateID           string               `json:"update_id"`
	Manifest           json.RawMessage      `json:"manifest"`
	Signature          []byte               `json:"signature"`
	SigningKeySequence uint64               `json:"signing_key_sequence"`
	TrustChain         []ReleaseTrustRecord `json:"trust_chain"`
	ArtifactID         string               `json:"artifact_id"`
}

// ReleaseTrustRecord carries the public half of the append-only release-key
// chain. Sequence one is the out-of-band anchor; every later record is signed
// by the immediately preceding key.
type ReleaseTrustRecord struct {
	Sequence         uint64 `json:"sequence"`
	PublicKey        []byte `json:"public_key"`
	SignedBySequence uint64 `json:"signed_by_sequence,omitempty"`
	Signature        []byte `json:"signature,omitempty"`
}

// Validate checks the record shape. Cryptographic linkage is verified by the
// Node release manager against its durable local trust state.
func (record ReleaseTrustRecord) Validate() error {
	if record.Sequence == 0 || len(record.PublicKey) != 32 ||
		record.Sequence == 1 && (record.SignedBySequence != 0 || len(record.Signature) != 0) ||
		record.Sequence > 1 && (record.SignedBySequence+1 != record.Sequence || len(record.Signature) != 64) {
		return fmt.Errorf("release trust record is invalid")
	}
	return nil
}

// Validate checks bounded release metadata before any staging file is opened.
func (request ReleaseStageRequest) Validate() error {
	if !nodeIdentifierPattern.MatchString(request.UpdateID) || len(request.Manifest) == 0 ||
		len(request.Manifest) > 1<<20 || len(request.Signature) != 64 || request.SigningKeySequence == 0 ||
		!releaseArtifactPattern.MatchString(request.ArtifactID) || len(request.TrustChain) == 0 ||
		len(request.TrustChain) > 64 {
		return fmt.Errorf("release stage request is invalid")
	}
	for index, record := range request.TrustChain {
		if record.Validate() != nil || index > 0 && record.Sequence != request.TrustChain[index-1].Sequence+1 {
			return fmt.Errorf("release stage trust chain is invalid")
		}
	}
	return nil
}

// ReleaseStageResponse proves the exact artifact is durable in its immutable slot.
type ReleaseStageResponse struct {
	UpdateID       string `json:"update_id"`
	ReleaseDigest  string `json:"release_digest"`
	ArtifactDigest string `json:"artifact_digest"`
	State          string `json:"state"`
}

// ReleaseActivationAction separates candidate switch from irreversible commit.
type ReleaseActivationAction string

const (
	ReleaseActivateCandidate ReleaseActivationAction = "candidate"
	ReleaseCommitCandidate   ReleaseActivationAction = "commit"
)

// ReleaseActivateRequest addresses only the currently staged transaction.
type ReleaseActivateRequest struct {
	UpdateID      string                  `json:"update_id"`
	ReleaseDigest string                  `json:"release_digest"`
	Action        ReleaseActivationAction `json:"action"`
}

// Validate binds the action to one staged release.
func (request ReleaseActivateRequest) Validate() error {
	if !nodeIdentifierPattern.MatchString(request.UpdateID) ||
		!digestPattern.MatchString(request.ReleaseDigest) ||
		(request.Action != ReleaseActivateCandidate && request.Action != ReleaseCommitCandidate) {
		return fmt.Errorf("release activation request is invalid")
	}
	return nil
}

// ReleaseRollbackRequest can address only the active update transaction.
type ReleaseRollbackRequest struct {
	UpdateID      string `json:"update_id"`
	ReleaseDigest string `json:"release_digest"`
}

// Validate checks the candidate identity; Node state decides whether rollback is still legal.
func (request ReleaseRollbackRequest) Validate() error {
	if !nodeIdentifierPattern.MatchString(request.UpdateID) ||
		!digestPattern.MatchString(request.ReleaseDigest) {
		return fmt.Errorf("release rollback request is invalid")
	}
	return nil
}

// ReleaseActionResponse reports the durable local update fact before restart.
type ReleaseActionResponse struct {
	UpdateID      string `json:"update_id"`
	ReleaseDigest string `json:"release_digest"`
	State         string `json:"state"`
	Restarting    bool   `json:"restarting"`
}

// LeaseAcquireRequest identifies a stable Panel lineage and one monotonically
// increasing process epoch used for fencing ordinary restarts.
type LeaseAcquireRequest struct {
	PanelInstanceID string        `json:"panel_instance_id"`
	ControllerEpoch uint64        `json:"controller_epoch"`
	RequestedTTL    time.Duration `json:"requested_ttl"`
}

// LeaseRenewRequest proves possession of the currently issued opaque lease token.
type LeaseRenewRequest struct {
	LeaseID         string        `json:"lease_id"`
	LeaseToken      string        `json:"lease_token"`
	PanelInstanceID string        `json:"panel_instance_id"`
	ControllerEpoch uint64        `json:"controller_epoch"`
	RequestedTTL    time.Duration `json:"requested_ttl"`
}

// LeaseResponse contains an opaque token that is never persisted by the Panel database.
type LeaseResponse struct {
	LeaseID   string    `json:"lease_id"`
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

// OperationMeta is the durable at-least-once identity checked before Provider access.
type OperationMeta struct {
	OperationID       domain.OperationID `json:"operation_id"`
	InputDigest       string             `json:"input_digest"`
	BindingGeneration uint64             `json:"binding_generation"`
}

// ServerTarget is a discriminated backend locator paired with stable platform identity.
type ServerTarget struct {
	ServerID      domain.ServerID          `json:"server_id"`
	IncarnationID string                   `json:"incarnation_id"`
	PVE           *domain.PVEBindingRef    `json:"pve,omitempty"`
	Native        *domain.NativeBindingRef `json:"native,omitempty"`
}

// ConsoleOpenRequest opens only the current, ownership-verified backend
// incarnation. It carries no PVE ticket, port, password, URL, or raw command.
type ConsoleOpenRequest struct {
	Target            ServerTarget `json:"target"`
	BindingGeneration uint64       `json:"binding_generation"`
	Serial            bool         `json:"serial,omitzero"`
}

// Validate rejects stale or ambiguous Console targets.
func (request ConsoleOpenRequest) Validate() error {
	if request.Target.Validate() != nil || request.BindingGeneration == 0 ||
		request.Serial && request.Target.PVE != nil && request.Target.PVE.GuestType != domain.PVEGuestTypeQEMU {
		return fmt.Errorf("Console target or Binding generation is invalid")
	}
	return nil
}

const maximumConsoleCredentialBytes = 1024

// ConsoleOpenResponse contains the optional noVNC credential.
// Serial streams are authenticated on the Node and carry no browser credential.
type ConsoleOpenResponse struct {
	Target            ServerTarget `json:"target"`
	BindingGeneration uint64       `json:"binding_generation"`
	Password          string       `json:"password"`
	Serial            bool         `json:"serial,omitzero"`
}

// ServerAddressesRequest reads guest-observed addresses only for the exact
// current backend incarnation. It cannot select an arbitrary guest-agent
// command or Provider path.
type ServerAddressesRequest struct {
	Target            ServerTarget `json:"target"`
	BindingGeneration uint64       `json:"binding_generation"`
}

// Validate rejects stale or ambiguous address targets.
func (request ServerAddressesRequest) Validate() error {
	if request.Target.Validate() != nil || request.BindingGeneration == 0 {
		return fmt.Errorf("Server address target or Binding generation is invalid")
	}
	return nil
}

// GuestNetworkInterface is one bounded guest-reported interface. Addresses
// are canonical CIDR prefixes so IPv4 and IPv6 share one unambiguous shape.
type GuestNetworkInterface struct {
	Name      string   `json:"name"`
	MAC       string   `json:"mac,omitempty"`
	Addresses []string `json:"addresses"`
}

// ServerAddressesResponse is a fresh, non-durable Provider observation.
type ServerAddressesResponse struct {
	Target            ServerTarget            `json:"target"`
	BindingGeneration uint64                  `json:"binding_generation"`
	Source            string                  `json:"source"`
	Interfaces        []GuestNetworkInterface `json:"interfaces"`
	CapturedAt        time.Time               `json:"captured_at"`
}

// Validate keeps the read response small, canonical, and independent from
// Provider-specific raw guest-agent payloads.
func (response ServerAddressesResponse) Validate() error {
	if response.Target.Validate() != nil || response.BindingGeneration == 0 ||
		response.Source != "qemu_guest_agent" || response.CapturedAt.IsZero() ||
		len(response.Interfaces) > 64 {
		return fmt.Errorf("Server address response is invalid")
	}
	seenNames := make(map[string]struct{}, len(response.Interfaces))
	for _, network := range response.Interfaces {
		if !pveInterfacePattern.MatchString(network.Name) || len(network.Addresses) > 64 {
			return fmt.Errorf("guest network interface is invalid")
		}
		if _, exists := seenNames[network.Name]; exists {
			return fmt.Errorf("guest network interface is duplicated")
		}
		seenNames[network.Name] = struct{}{}
		if network.MAC != "" {
			mac, err := net.ParseMAC(network.MAC)
			if err != nil || len(mac) != 6 || net.HardwareAddr(mac).String() != network.MAC {
				return fmt.Errorf("guest network MAC is invalid")
			}
		}
		seenAddresses := make(map[string]struct{}, len(network.Addresses))
		for _, raw := range network.Addresses {
			prefix, err := netip.ParsePrefix(raw)
			if err != nil || prefix.String() != raw || prefix.Addr().IsUnspecified() ||
				prefix.Addr().IsLoopback() || prefix.Addr().IsMulticast() {
				return fmt.Errorf("guest network address is invalid")
			}
			if _, exists := seenAddresses[raw]; exists {
				return fmt.Errorf("guest network address is duplicated")
			}
			seenAddresses[raw] = struct{}{}
		}
	}
	return nil
}

// Validate accepts printable VNC credentials and passwordless serial streams.
func (response ConsoleOpenResponse) Validate() error {
	request := ConsoleOpenRequest{Target: response.Target, BindingGeneration: response.BindingGeneration, Serial: response.Serial}
	if request.Validate() != nil || response.Serial && response.Password != "" ||
		!response.Serial && response.Target.PVE != nil && response.Password == "" ||
		len(response.Password) > maximumConsoleCredentialBytes {
		return fmt.Errorf("Console response is invalid")
	}
	for _, character := range []byte(response.Password) {
		if character < '!' || character > '~' {
			return fmt.Errorf("Console password is invalid")
		}
	}
	return nil
}

// Validate rejects names and ambiguous backend targets as identity.
func (target ServerTarget) Validate() error {
	if !nodeIdentifierPattern.MatchString(string(target.ServerID)) ||
		!nodeIdentifierPattern.MatchString(target.IncarnationID) {
		return fmt.Errorf("Server and incarnation identity are required")
	}
	if (target.PVE == nil) == (target.Native == nil) {
		return fmt.Errorf("exactly one backend target is required")
	}
	if target.PVE != nil {
		if target.PVE.VMID < 100 || target.PVE.VMID > 999999999 ||
			(target.PVE.GuestType != domain.PVEGuestTypeQEMU && target.PVE.GuestType != domain.PVEGuestTypeLXC) {
			return fmt.Errorf("PVE target is invalid")
		}
	}
	if target.Native != nil {
		return target.Native.Validate()
	}
	return nil
}

// Equal reports value equality without relying on pointer identity in decoded
// discriminated backend references.
func (target ServerTarget) Equal(other ServerTarget) bool {
	if target.ServerID != other.ServerID || target.IncarnationID != other.IncarnationID ||
		(target.PVE == nil) != (other.PVE == nil) || (target.Native == nil) != (other.Native == nil) {
		return false
	}
	if target.PVE != nil && *target.PVE != *other.PVE {
		return false
	}
	return target.Native == nil || *target.Native == *other.Native
}

// Validate checks the immutable at-least-once identity before journal access.
func (meta OperationMeta) Validate() error {
	if !nodeIdentifierPattern.MatchString(string(meta.OperationID)) ||
		!digestPattern.MatchString(meta.InputDigest) || meta.BindingGeneration == 0 {
		return fmt.Errorf("Operation identity, digest, or Binding generation is invalid")
	}
	return nil
}

// LifecycleRequest drives start/stop/reboot/destroy through one fixed method registry.
type LifecycleRequest struct {
	ForceStop            bool                        `json:"force_stop,omitzero"`
	Operation            OperationMeta               `json:"operation"`
	Target               ServerTarget                `json:"target"`
	NativePolicy         *NICPolicySnapshot          `json:"native_policy,omitempty"`
	NativeDestroyVolumes []NativeManagedVolumeTarget `json:"native_destroy_volumes,omitempty"`
	MigrationRollbackID  domain.OperationID          `json:"migration_rollback_id,omitempty"`
}

// UsageEnforcementEffect distinguishes applying a cycle quota from restoring
// the platform NIC policy at the next cycle boundary.
type UsageEnforcementEffect string

const (
	UsageEnforcementApply   UsageEnforcementEffect = "apply"
	UsageEnforcementRelease UsageEnforcementEffect = "release"
)

// UsageEnforcementNIC is the exact platform-owned NIC state selected by the
// Node-local quota decision. Providers may not choose a different interface.
type UsageEnforcementNIC struct {
	NICID        domain.NICID `json:"nic_id"`
	DeviceIndex  uint8        `json:"device_index"`
	MAC          string       `json:"mac"`
	RateLimitBPS domain.Bytes `json:"rate_limit_bps"`
	Disconnected bool         `json:"disconnected"`
}

// UsageEnforcementRequest carries the typed Provider action derived from one
// Node-local quota fact. Fine counter state never crosses this boundary.
type UsageEnforcementRequest struct {
	Target            ServerTarget              `json:"target"`
	BindingGeneration uint64                    `json:"binding_generation"`
	CycleID           string                    `json:"cycle_id"`
	Effect            UsageEnforcementEffect    `json:"effect"`
	Enforcement       domain.TrafficEnforcement `json:"enforcement"`
	NICs              []UsageEnforcementNIC     `json:"nics"`
}

// Validate rejects an arbitrary Provider interface or contradictory NIC state.
func (request UsageEnforcementRequest) Validate() error {
	if request.Target.Validate() != nil || request.BindingGeneration == 0 ||
		!nodeIdentifierPattern.MatchString(request.CycleID) ||
		len(request.NICs) == 0 || len(request.NICs) > 8 ||
		(request.Effect != UsageEnforcementApply && request.Effect != UsageEnforcementRelease) ||
		(request.Enforcement != domain.TrafficEnforcementRateLimit && request.Enforcement != domain.TrafficEnforcementDisconnect) {
		return fmt.Errorf("Usage enforcement request is invalid")
	}
	seenIDs := make(map[domain.NICID]struct{}, len(request.NICs))
	seenIndexes := make(map[uint8]struct{}, len(request.NICs))
	for _, nic := range request.NICs {
		mac, err := net.ParseMAC(nic.MAC)
		if !nodeIdentifierPattern.MatchString(string(nic.NICID)) || nic.DeviceIndex >= 8 ||
			err != nil || len(mac) != 6 || net.HardwareAddr(mac).String() != nic.MAC ||
			uint64(nic.RateLimitBPS)%1_000 != 0 || nic.RateLimitBPS > 100_000_000_000 {
			return fmt.Errorf("Usage enforcement NIC is invalid")
		}
		if request.Effect == UsageEnforcementApply && request.Enforcement == domain.TrafficEnforcementRateLimit &&
			(nic.RateLimitBPS == 0 || nic.Disconnected) ||
			request.Effect == UsageEnforcementApply && request.Enforcement == domain.TrafficEnforcementDisconnect && !nic.Disconnected ||
			request.Effect == UsageEnforcementRelease && nic.Disconnected {
			return fmt.Errorf("Usage enforcement NIC state does not match the action")
		}
		if _, exists := seenIDs[nic.NICID]; exists {
			return fmt.Errorf("Usage enforcement NIC identity is duplicated")
		}
		if _, exists := seenIndexes[nic.DeviceIndex]; exists {
			return fmt.Errorf("Usage enforcement NIC index is duplicated")
		}
		seenIDs[nic.NICID] = struct{}{}
		seenIndexes[nic.DeviceIndex] = struct{}{}
	}
	return nil
}

// UsageEnforcementResult proves the exact desired NIC policy after Provider
// application; it contains no Provider-specific configuration text.
type UsageEnforcementResult struct {
	Target            ServerTarget           `json:"target"`
	BindingGeneration uint64                 `json:"binding_generation"`
	CycleID           string                 `json:"cycle_id"`
	Effect            UsageEnforcementEffect `json:"effect"`
	NICs              []UsageEnforcementNIC  `json:"nics"`
}

// Matches verifies that Provider completion did not widen or alter the
// Node-selected network policy.
func (result UsageEnforcementResult) Matches(request UsageEnforcementRequest) bool {
	if !result.Target.Equal(request.Target) || result.BindingGeneration != request.BindingGeneration ||
		result.CycleID != request.CycleID || result.Effect != request.Effect || len(result.NICs) != len(request.NICs) {
		return false
	}
	for index := range result.NICs {
		if result.NICs[index] != request.NICs[index] {
			return false
		}
	}
	return true
}

// PasswordResetRequest carries one transient secret to a typed Provider API.
// Password is cleared before the Node journal is written and is never part of
// the durable input digest.
type PasswordResetRequest struct {
	Operation  OperationMeta              `json:"operation"`
	Target     ServerTarget               `json:"target"`
	Username   string                     `json:"username"`
	Crypted    bool                       `json:"crypted,omitempty"`
	Password   []byte                     `json:"password"`
	NativeSeed *NativeManagedVolumeTarget `json:"native_seed,omitempty"`
}

// PasswordResetResult distinguishes an online change from a prepared boot-time change.
type PasswordResetResult struct {
	Application string `json:"application"`
}

// Validate accepts only an applied or prepared password change.
func (result PasswordResetResult) Validate() error {
	if result.Application != "online" && result.Application != "next_boot" {
		return fmt.Errorf("password reset application is invalid")
	}
	return nil
}

// Validate rejects raw guest-agent commands and ambiguous identities.
func (request PasswordResetRequest) Validate() error {
	if request.Operation.Validate() != nil || request.Target.Validate() != nil ||
		len(request.Username) == 0 || len(request.Username) > 128 ||
		len(request.Password) < 5 || len(request.Password) > 1024 || !utf8.Valid(request.Password) ||
		bytes.IndexByte(request.Password, 0) >= 0 {
		return fmt.Errorf("password reset request is invalid")
	}
	if request.NativeSeed != nil && (request.Target.Native == nil || request.Crypted ||
		request.NativeSeed.Validate() != nil || request.NativeSeed.Role != "cloud_init") {
		return fmt.Errorf("password reset initialization target is invalid")
	}
	for _, character := range request.Username {
		if character < 0x21 || character == 0x7f {
			return fmt.Errorf("password reset username is invalid")
		}
	}
	return nil
}

// PVEVMIDPurpose selects one platform-owned allocation range. Existing and
// adopted PVE objects are not classified from their VMID.
type PVEVMIDPurpose string

const (
	PVEVMIDPurposeTemplate PVEVMIDPurpose = "template"
	PVEVMIDPurposeServer   PVEVMIDPurpose = "server"
)

// Bounds returns the inclusive allocation range owned by this purpose.
func (purpose PVEVMIDPurpose) Bounds() (uint32, uint32, bool) {
	switch purpose {
	case PVEVMIDPurposeTemplate:
		return 100, 999, true
	case PVEVMIDPurposeServer:
		return 1000, 999999, true
	default:
		return 0, 0, false
	}
}

// PVEVMIDNextRequest asks the local Provider for one purpose-bound VMID.
type PVEVMIDNextRequest struct {
	Purpose       PVEVMIDPurpose `json:"purpose"`
	ExcludedVMIDs []uint32       `json:"excluded_vmids,omitempty"`
}

// Validate rejects an unspecified or invented allocation policy.
func (request PVEVMIDNextRequest) Validate() error {
	minimum, maximum, valid := request.Purpose.Bounds()
	if !valid || len(request.ExcludedVMIDs) > 4096 {
		return fmt.Errorf("PVE VMID purpose is invalid")
	}
	var previous uint32
	for index, vmid := range request.ExcludedVMIDs {
		if vmid < minimum || vmid > maximum || index > 0 && vmid <= previous {
			return fmt.Errorf("PVE VMID exclusions are invalid")
		}
		previous = vmid
	}
	return nil
}

// PVEVMIDNextResponse is a fresh read from the local Provider allocator.
type PVEVMIDNextResponse struct {
	VMID uint32 `json:"vmid"`
}

// Validate checks that the Node honored the requested allocation purpose.
func (response PVEVMIDNextResponse) Validate(purpose PVEVMIDPurpose) error {
	minimum, maximum, valid := purpose.Bounds()
	if !valid || response.VMID < minimum || response.VMID > maximum {
		return fmt.Errorf("PVE VMID allocation is outside its purpose range")
	}
	return nil
}

// PVEBackendLocateRequest selects only one typed cluster-wide backend ref.
type PVEBackendLocateRequest struct {
	GuestType domain.PVEGuestType `json:"guest_type"`
	VMID      uint32              `json:"vmid"`
}

// Validate rejects raw API paths and non-guest identities.
func (request PVEBackendLocateRequest) Validate() error {
	if request.VMID < 100 || request.VMID > 999999999 ||
		request.GuestType != domain.PVEGuestTypeQEMU && request.GuestType != domain.PVEGuestTypeLXC {
		return fmt.Errorf("PVE backend locator is invalid")
	}
	return nil
}

// PVEBackendLocateResponse is one fresh cluster-wide placement fact.
type PVEBackendLocateResponse struct {
	Request    PVEBackendLocateRequest       `json:"request"`
	Exists     bool                          `json:"exists"`
	NodeName   string                        `json:"node_name,omitempty"`
	Backend    *domain.PVEBackendObservation `json:"backend,omitempty"`
	CapturedAt time.Time                     `json:"captured_at"`
}

// Validate checks a complete found/absent discriminated response.
func (response PVEBackendLocateResponse) Validate() error {
	if response.Request.Validate() != nil || response.CapturedAt.IsZero() ||
		response.Exists != (response.Backend != nil) || response.Exists != (response.NodeName != "") {
		return fmt.Errorf("PVE backend location is invalid")
	}
	if !response.Exists {
		return nil
	}
	if !pveGuestNamePattern.MatchString(response.NodeName) || response.Backend.VMID != response.Request.VMID ||
		response.Backend.Type != response.Request.GuestType || response.Backend.Template {
		return fmt.Errorf("PVE backend location is invalid")
	}
	return nil
}

// PVEImportDisk is a bounded storage object parsed from one PVE guest config.
// BackendObjectID is diagnostic Provider identity, never a host filesystem path.
type PVEImportDisk struct {
	Device          string       `json:"device"`
	Storage         string       `json:"storage"`
	BackendObjectID string       `json:"backend_object_id"`
	Role            string       `json:"role"`
	SizeBytes       domain.Bytes `json:"size_bytes"`
}

// PVEImportNIC is a typed projection of one existing PVE network device.
type PVEImportNIC struct {
	DeviceIndex  uint8        `json:"device_index"`
	MAC          string       `json:"mac"`
	Bridge       string       `json:"bridge"`
	VLANID       *uint16      `json:"vlan_id,omitempty"`
	Firewall     bool         `json:"firewall"`
	RateLimitBPS domain.Bytes `json:"rate_limit_bps"`
	Queues       uint16       `json:"queues,omitzero"`
}

// RatePolicy preserves the symmetric PVE bandwidth limit and VirtIO queue count.
func (nic PVEImportNIC) RatePolicy() domain.NICRatePolicy {
	rate := domain.NICRate{AverageBPS: nic.RateLimitBPS}
	return domain.NICRatePolicy{Ingress: rate, Egress: rate, Queues: nic.Queues}
}

// PVEBackendInspection is the exact local configuration used by an explicit
// import decision. It contains typed fields only, never raw PVE config.
type PVEBackendInspection struct {
	Request             PVEBackendLocateRequest `json:"request"`
	NodeName            string                  `json:"node_name"`
	Name                string                  `json:"name"`
	Power               domain.PowerState       `json:"power"`
	ConfigurationDigest string                  `json:"configuration_digest"`
	Spec                domain.ServerSpec       `json:"spec"`
	Disks               []PVEImportDisk         `json:"disks"`
	NICs                []PVEImportNIC          `json:"nics"`
	CapturedAt          time.Time               `json:"captured_at"`
}

// Validate rejects unsupported devices and incomplete Provider observations.
func (inspection PVEBackendInspection) Validate() error {
	if inspection.Request.Validate() != nil || !pveGuestNamePattern.MatchString(inspection.NodeName) ||
		!pveGuestNamePattern.MatchString(inspection.Name) || !pveConfigDigestPattern.MatchString(inspection.ConfigurationDigest) ||
		inspection.Spec.Validate() != nil || inspection.Spec.Kind.ProviderKind() != domain.ProviderKindPVE ||
		inspection.CapturedAt.IsZero() || len(inspection.Disks) == 0 || len(inspection.Disks) > 32 ||
		len(inspection.NICs) == 0 || len(inspection.NICs) > 8 {
		return fmt.Errorf("PVE backend inspection is invalid")
	}
	wanted := domain.ServerKindPVEQEMU
	if inspection.Request.GuestType == domain.PVEGuestTypeLXC {
		wanted = domain.ServerKindPVELXC
	}
	if inspection.Spec.Kind != wanted || inspection.Power != domain.PowerStateRunning &&
		inspection.Power != domain.PowerStateStopped && inspection.Power != domain.PowerStatePaused &&
		inspection.Power != domain.PowerStateUnknown {
		return fmt.Errorf("PVE backend inspection does not match its target")
	}
	seenDisk := make(map[string]struct{}, len(inspection.Disks))
	systemDisks := 0
	for _, disk := range inspection.Disks {
		if !validPVEImportDisk(inspection.Request.GuestType, disk.Device) || !pveStoragePattern.MatchString(disk.Storage) ||
			!pveVolumeIDPattern.MatchString(disk.BackendObjectID) || strings.Contains(disk.BackendObjectID, "..") || disk.SizeBytes == 0 ||
			(disk.Role != "system" && disk.Role != "data") {
			return fmt.Errorf("PVE import disk is invalid")
		}
		if _, exists := seenDisk[disk.Device]; exists {
			return fmt.Errorf("PVE import disk is duplicated")
		}
		seenDisk[disk.Device] = struct{}{}
		if disk.Role == "system" {
			systemDisks++
		}
	}
	if systemDisks != 1 {
		return fmt.Errorf("PVE import requires exactly one system disk")
	}
	seenIndex := make(map[uint8]struct{}, len(inspection.NICs))
	seenMAC := make(map[string]struct{}, len(inspection.NICs))
	for _, nic := range inspection.NICs {
		mac, err := net.ParseMAC(nic.MAC)
		canonical := ""
		if err == nil && len(mac) == 6 {
			canonical = net.HardwareAddr(mac).String()
		}
		if nic.DeviceIndex >= 8 || canonical == "" || canonical != nic.MAC ||
			!pveBridgePattern.MatchString(nic.Bridge) || nic.VLANID != nil && (*nic.VLANID == 0 || *nic.VLANID > 4094) ||
			uint64(nic.RateLimitBPS)%1_000 != 0 || nic.RatePolicy().Validate() != nil ||
			inspection.Request.GuestType != domain.PVEGuestTypeQEMU && nic.Queues != 0 {
			return fmt.Errorf("PVE import NIC is invalid")
		}
		if _, exists := seenIndex[nic.DeviceIndex]; exists {
			return fmt.Errorf("PVE import NIC index is duplicated")
		}
		if _, exists := seenMAC[nic.MAC]; exists {
			return fmt.Errorf("PVE import NIC MAC is duplicated")
		}
		seenIndex[nic.DeviceIndex], seenMAC[nic.MAC] = struct{}{}, struct{}{}
	}
	return nil
}

// PVEImportRequest binds one exact inspected PVE guest to a platform Server.
// The Node independently re-reads and validates the guest before the Manager
// commits the database binding.
type PVEImportRequest struct {
	Operation      OperationMeta `json:"operation"`
	Target         ServerTarget  `json:"target"`
	ExpectedDigest string        `json:"expected_digest"`
}

// Validate rejects stale or non-PVE import identities.
func (request PVEImportRequest) Validate() error {
	if request.Operation.Validate() != nil || request.Target.Validate() != nil || request.Target.PVE == nil ||
		!pveConfigDigestPattern.MatchString(request.ExpectedDigest) {
		return fmt.Errorf("PVE import request is invalid")
	}
	return nil
}

// PVEImportInputDigest binds the import decision to one backend reference and
// one optimistic PVE configuration revision.
func PVEImportInputDigest(request PVEImportRequest) (string, error) {
	if !nodeIdentifierPattern.MatchString(string(request.Operation.OperationID)) || request.Operation.BindingGeneration == 0 {
		return "", fmt.Errorf("Operation identity or Binding generation is invalid")
	}
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	if request.Validate() != nil {
		return "", fmt.Errorf("PVE import request is invalid")
	}
	raw, err := json.Marshal(struct {
		Method            Method       `json:"method"`
		Target            ServerTarget `json:"target"`
		ExpectedDigest    string       `json:"expected_digest"`
		BindingGeneration uint64       `json:"binding_generation"`
	}{Method: MethodServerImport, Target: request.Target, ExpectedDigest: request.ExpectedDigest,
		BindingGeneration: request.Operation.BindingGeneration})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

// PVEImportResult is the exact configuration readback used to create platform
// Binding, Volume, NIC, entitlement, and usage facts.
type PVEImportResult struct {
	Inspection PVEBackendInspection `json:"inspection"`
}

// Validate checks the typed import snapshot.
func (result PVEImportResult) Validate() error {
	if result.Inspection.Validate() != nil {
		return fmt.Errorf("PVE import result is invalid")
	}
	return nil
}

// NativeImportVolumeMapping binds a generated platform Volume identity to one
// exact, already-observed libvirt disk. Host paths are absent by construction.
type NativeImportVolumeMapping struct {
	VolumeID   string                   `json:"volume_id"`
	Device     string                   `json:"device"`
	Location   domain.StorageLocationID `json:"location_id"`
	ObjectPath string                   `json:"object_path"`
}

// NativeImportNICMapping binds one generated platform NIC identity to the
// exact observed MAC/index pair.
type NativeImportNICMapping struct {
	NICID                  domain.NICID          `json:"nic_id"`
	DeviceIndex            uint8                 `json:"device_index"`
	MAC                    string                `json:"mac"`
	VirtFusionPolicyDigest string                `json:"virtfusion_policy_digest,omitempty"`
	VirtFusionIPs          []domain.VirtFusionIP `json:"virtfusion_ips,omitempty"`
}

// NativeImportRequest writes only namespaced ownership metadata after
// re-reading the exact persistent digest selected by the administrator.
type NativeImportRequest struct {
	VirtFusion                       bool                        `json:"virtfusion,omitzero"`
	Operation                        OperationMeta               `json:"operation"`
	Target                           ServerTarget                `json:"target"`
	ExpectedDigest                   string                      `json:"expected_digest"`
	ExpectedProviderDependencyDigest string                      `json:"expected_provider_dependency_digest"`
	OnBoot                           bool                        `json:"on_boot"`
	Locations                        []NativeStorageTarget       `json:"locations"`
	Volumes                          []NativeImportVolumeMapping `json:"volumes"`
	NICs                             []NativeImportNICMapping    `json:"nics"`
}

// Validate rejects incomplete ownership mappings and any path-like Provider
// input outside a configured StorageLocation-relative object identity.
func (request NativeImportRequest) Validate() error {
	if request.Operation.Validate() != nil || request.Target.Validate() != nil || request.Target.Native == nil ||
		!digestPattern.MatchString(request.ExpectedDigest) ||
		!digestPattern.MatchString(request.ExpectedProviderDependencyDigest) || len(request.Locations) == 0 ||
		len(request.Locations) > 33 || len(request.Volumes) == 0 ||
		len(request.Volumes) > 33 || len(request.NICs) == 0 || len(request.NICs) > 8 {
		return fmt.Errorf("Native import request is invalid")
	}
	seenLocations := make(map[domain.StorageLocationID]struct{}, len(request.Locations))
	for _, location := range request.Locations {
		if location.Validate() != nil {
			return fmt.Errorf("Native import StorageLocation is invalid")
		}
		if _, exists := seenLocations[location.LocationID]; exists {
			return fmt.Errorf("Native import StorageLocation is duplicated")
		}
		seenLocations[location.LocationID] = struct{}{}
	}
	seenVolumes := make(map[string]struct{}, len(request.Volumes))
	seenDevices := make(map[string]struct{}, len(request.Volumes))
	for _, volume := range request.Volumes {
		if !nodeIdentifierPattern.MatchString(volume.VolumeID) ||
			!validNativeObservedToken(volume.Device, 32) ||
			!nodeIdentifierPattern.MatchString(string(volume.Location)) ||
			!validNativeObservedObjectPath(volume.ObjectPath) {
			return fmt.Errorf("Native import Volume mapping is invalid")
		}
		if _, exists := seenLocations[volume.Location]; !exists {
			return fmt.Errorf("Native import Volume references an unavailable StorageLocation")
		}
		if _, exists := seenVolumes[volume.VolumeID]; exists {
			return fmt.Errorf("Native import Volume is duplicated")
		}
		if _, exists := seenDevices[volume.Device]; exists {
			return fmt.Errorf("Native import disk is duplicated")
		}
		seenVolumes[volume.VolumeID], seenDevices[volume.Device] = struct{}{}, struct{}{}
	}
	seenNICs := make(map[domain.NICID]struct{}, len(request.NICs))
	seenIndexes := make(map[uint8]struct{}, len(request.NICs))
	seenMACs := make(map[string]struct{}, len(request.NICs))
	for _, nic := range request.NICs {
		mac, err := net.ParseMAC(nic.MAC)
		if err != nil || len(mac) != 6 || net.HardwareAddr(mac).String() != nic.MAC || nic.DeviceIndex >= 8 ||
			!nodeIdentifierPattern.MatchString(string(nic.NICID)) ||
			len(nic.VirtFusionIPs) != 0 && !request.VirtFusion ||
			nic.VirtFusionPolicyDigest != "" && (!request.VirtFusion || !digestPattern.MatchString(nic.VirtFusionPolicyDigest)) {
			return fmt.Errorf("Native import NIC mapping is invalid")
		}
		if _, exists := seenNICs[nic.NICID]; exists {
			return fmt.Errorf("Native import NIC identity is duplicated")
		}
		if _, exists := seenIndexes[nic.DeviceIndex]; exists {
			return fmt.Errorf("Native import NIC index is duplicated")
		}
		if _, exists := seenMACs[nic.MAC]; exists {
			return fmt.Errorf("Native import NIC MAC is duplicated")
		}
		seenNICs[nic.NICID], seenIndexes[nic.DeviceIndex], seenMACs[nic.MAC] = struct{}{}, struct{}{}, struct{}{}
	}
	return nil
}

// NativeImportInputDigest binds the metadata write to one exact observation
// and one complete platform identity mapping.
func NativeImportInputDigest(request NativeImportRequest) (string, error) {
	if !nodeIdentifierPattern.MatchString(string(request.Operation.OperationID)) || request.Operation.BindingGeneration == 0 {
		return "", fmt.Errorf("Operation identity or Binding generation is invalid")
	}
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	if request.Validate() != nil {
		return "", fmt.Errorf("Native import request is invalid")
	}
	raw, err := json.Marshal(struct {
		VirtFusion                       bool                        `json:"virtfusion,omitzero"`
		Method                           Method                      `json:"method"`
		Target                           ServerTarget                `json:"target"`
		ExpectedDigest                   string                      `json:"expected_digest"`
		ExpectedProviderDependencyDigest string                      `json:"expected_provider_dependency_digest"`
		OnBoot                           bool                        `json:"on_boot"`
		Locations                        []NativeStorageTarget       `json:"locations"`
		Volumes                          []NativeImportVolumeMapping `json:"volumes"`
		NICs                             []NativeImportNICMapping    `json:"nics"`
		BindingGeneration                uint64                      `json:"binding_generation"`
	}{VirtFusion: request.VirtFusion, Method: MethodServerImport, Target: request.Target, ExpectedDigest: request.ExpectedDigest,
		ExpectedProviderDependencyDigest: request.ExpectedProviderDependencyDigest,
		OnBoot:                           request.OnBoot, Locations: request.Locations, Volumes: request.Volumes, NICs: request.NICs,
		BindingGeneration: request.Operation.BindingGeneration})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

// NativeImportResult is the exact post-metadata readback. The new Provider
// digest differs from ExpectedDigest because ownership metadata is part of
// persistent libvirt configuration.
type NativeImportResult struct {
	PreviousConfigurationDigest string                          `json:"previous_configuration_digest"`
	Observation                 domain.NativeBackendObservation `json:"observation"`
}

func (result NativeImportResult) Validate() error {
	if !digestPattern.MatchString(result.PreviousConfigurationDigest) ||
		validateNativeBackendObservation(result.Observation) != nil ||
		result.Observation.MarkerState != domain.MarkerStateValid || result.Observation.Marker == nil {
		return fmt.Errorf("Native import result is invalid")
	}
	return nil
}

// NativeProviderArtifactRequest reads one ownership-bound, exact persistent
// Provider document after import. It is a direct RPC and never enters the
// durable Node Operation journal.
type NativeProviderArtifactRequest struct {
	Target                      ServerTarget `json:"target"`
	BindingGeneration           uint64       `json:"binding_generation"`
	ExpectedConfigurationDigest string       `json:"expected_configuration_digest"`
	RecoveryArchive             bool         `json:"recovery_archive,omitempty"`
}

func (request NativeProviderArtifactRequest) Validate() error {
	return validateNativeProviderArtifactIdentity(request.Target, request.BindingGeneration,
		request.ExpectedConfigurationDigest)
}

// NativeProviderArtifactReleaseRequest removes one exact encrypted transient
// set after the destination artifact has been durably stored by the Manager.
type NativeProviderArtifactReleaseRequest struct {
	OperationID       domain.OperationID `json:"operation_id"`
	ArtifactSetDigest string             `json:"artifact_set_digest"`
}

func (request NativeProviderArtifactReleaseRequest) Validate() error {
	if !nodeIdentifierPattern.MatchString(string(request.OperationID)) ||
		!digestPattern.MatchString(request.ArtifactSetDigest) {
		return fmt.Errorf("Native Provider artifact release is invalid")
	}
	return nil
}

// NativeProviderArtifact is one upstream-native document carried only across
// the authenticated Node boundary. Dependencies name other nwfilter documents
// in the same set; the XML bytes stay in their native upstream format.
type NativeProviderArtifact struct {
	Kind                string         `json:"kind"`
	Name                string         `json:"name"`
	MediaType           string         `json:"media_type"`
	FormatVersion       uint32         `json:"format_version"`
	Digest              string         `json:"digest"`
	Dependencies        []string       `json:"dependencies,omitempty"`
	VirtFusionWhitelist []netip.Prefix `json:"virtfusion_whitelist,omitempty"`
	Data                []byte         `json:"data"`
}

// NativeArtifactVirtFusionPolicy is one VF 8 TAP's persisted and effective nftables policy.
const NativeArtifactVirtFusionPolicy = "virtfusion-policy"

func (artifact NativeProviderArtifact) Validate() error {
	maximum := 512 << 10
	expectedMediaType := "application/vnd.libvirt.nwfilter+xml"
	if artifact.Kind == "domain" {
		maximum = 4 << 20
		expectedMediaType = "application/vnd.libvirt.domain+xml"
	} else if artifact.Kind == NativeArtifactVirtFusionPolicy {
		expectedMediaType = "application/vnd.virtfusion.nic-policy+json"
		if !domain.ValidNativeNICTarget(artifact.Name) || len(artifact.Dependencies) != 0 {
			return fmt.Errorf("VirtFusion NIC artifact is invalid")
		}
	} else if artifact.Kind != "nwfilter" {
		return fmt.Errorf("Native Provider artifact kind is invalid")
	}
	if len(artifact.VirtFusionWhitelist) > 0 && artifact.Kind != NativeArtifactVirtFusionPolicy ||
		!validProviderArtifactName(artifact.Name) || artifact.MediaType != expectedMediaType ||
		artifact.FormatVersion != 1 || !digestPattern.MatchString(artifact.Digest) ||
		len(artifact.Data) == 0 || len(artifact.Data) > maximum {
		return fmt.Errorf("Native Provider artifact is invalid")
	}
	previous := ""
	for _, dependency := range artifact.Dependencies {
		if !validProviderArtifactName(dependency) || dependency <= previous {
			return fmt.Errorf("Native Provider artifact dependencies are invalid")
		}
		previous = dependency
	}
	digest := sha256.Sum256(artifact.Data)
	if artifact.Digest != "sha256:"+hex.EncodeToString(digest[:]) {
		return fmt.Errorf("Native Provider artifact digest is invalid")
	}
	return nil
}

// NativeProviderArtifactSet is one exact domain document and its complete
// external nwfilter dependency graph. Digest covers only the typed manifest;
// each XML document remains independently checksummed.
type NativeProviderArtifactSet struct {
	FormatVersion uint32                   `json:"format_version"`
	Digest        string                   `json:"digest"`
	Artifacts     []NativeProviderArtifact `json:"artifacts"`
}

func (set NativeProviderArtifactSet) Validate() error {
	if set.FormatVersion != 1 || !digestPattern.MatchString(set.Digest) ||
		len(set.Artifacts) == 0 || len(set.Artifacts) > 137 {
		return fmt.Errorf("Native Provider artifact set is invalid")
	}
	total := 0
	names := make(map[string]struct{}, len(set.Artifacts))
	domains := 0
	previousKey := ""
	for _, artifact := range set.Artifacts {
		if artifact.Validate() != nil {
			return fmt.Errorf("Native Provider artifact set contains an invalid document")
		}
		key := artifact.Kind + "\x00" + artifact.Name
		if key <= previousKey {
			return fmt.Errorf("Native Provider artifact set order is invalid")
		}
		previousKey = key
		if artifact.Kind == "domain" {
			domains++
		} else if artifact.Kind == "nwfilter" {
			names[artifact.Name] = struct{}{}
		}
		total += len(artifact.Data)
		if total > 8<<20 {
			return fmt.Errorf("Native Provider artifact set is oversized")
		}
	}
	if domains != 1 {
		return fmt.Errorf("Native Provider artifact set must contain one domain")
	}
	for _, artifact := range set.Artifacts {
		for _, dependency := range artifact.Dependencies {
			if _, exists := names[dependency]; !exists {
				return fmt.Errorf("Native Provider artifact dependency is absent")
			}
		}
	}
	digest, err := NativeProviderArtifactSetDigest(set.Artifacts)
	if err != nil || digest != set.Digest {
		return fmt.Errorf("Native Provider artifact set digest is invalid")
	}
	return nil
}

// NativeProviderArtifactSetDigest binds the immutable typed index without
// translating or embedding the upstream XML documents into another format.
func NativeProviderArtifactSetDigest(artifacts []NativeProviderArtifact) (string, error) {
	type entry struct {
		Kind                string         `json:"kind"`
		Name                string         `json:"name"`
		MediaType           string         `json:"media_type"`
		FormatVersion       uint32         `json:"format_version"`
		Digest              string         `json:"digest"`
		Dependencies        []string       `json:"dependencies,omitempty"`
		VirtFusionWhitelist []netip.Prefix `json:"virtfusion_whitelist,omitempty"`
	}
	manifest := struct {
		FormatVersion uint32  `json:"format_version"`
		Artifacts     []entry `json:"artifacts"`
	}{FormatVersion: 1, Artifacts: make([]entry, 0, len(artifacts))}
	for _, artifact := range artifacts {
		if artifact.Validate() != nil {
			return "", fmt.Errorf("Native Provider artifact is invalid")
		}
		manifest.Artifacts = append(manifest.Artifacts, entry{Kind: artifact.Kind, Name: artifact.Name,
			MediaType: artifact.MediaType, FormatVersion: artifact.FormatVersion,
			Digest: artifact.Digest, Dependencies: slices.Clone(artifact.Dependencies), VirtFusionWhitelist: artifact.VirtFusionWhitelist})
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

// NativeProviderDependencySetDigest binds only external nwfilter documents.
// It stays stable when the platform writes its namespaced domain metadata, so
// adoption can detect an external policy change before and after that write.
func NativeProviderDependencySetDigest(artifacts []NativeProviderArtifact) (string, error) {
	dependencies := make([]NativeProviderArtifact, 0, len(artifacts))
	for _, artifact := range artifacts {
		if artifact.Validate() != nil {
			return "", fmt.Errorf("Native Provider artifact is invalid")
		}
		if artifact.Kind == "nwfilter" {
			dependencies = append(dependencies, artifact)
		}
	}
	return NativeProviderArtifactSetDigest(dependencies)
}

func validProviderArtifactName(value string) bool {
	if value == "" || len(value) > 256 || strings.TrimSpace(value) != value {
		return false
	}
	for _, character := range value {
		if character < 0x20 || character == 0x7f {
			return false
		}
	}
	return true
}

func validateNativeProviderArtifactIdentity(target ServerTarget, generation uint64, digest string) error {
	if target.Validate() != nil || target.Native == nil || generation == 0 || !digestPattern.MatchString(digest) {
		return fmt.Errorf("Native Provider artifact request is invalid")
	}
	return nil
}

// PVEProvisionSource is an allowlisted local template identity.
type PVEProvisionSource struct {
	GuestType  domain.PVEGuestType `json:"guest_type"`
	VMID       uint32              `json:"vmid"`
	SystemDisk string              `json:"system_disk"`
	Storage    string              `json:"storage"`
}

// PVEIPConfig is one already-reserved address applied without raw netX input.
type PVEIPConfig struct {
	Address      string `json:"address"`
	PrefixLength uint8  `json:"prefix_length"`
	Gateway      string `json:"gateway,omitempty"`
}

// IPv4Block is one routed block allocation. Units are always /24 and their
// gateways are the first usable address.
type IPv4Block struct {
	AllocationID string          `json:"allocation_id"`
	Units        []IPv4BlockUnit `json:"units"`
}

type IPv4BlockUnit struct {
	Prefix  string `json:"prefix"`
	Gateway string `json:"gateway"`
}

// PVEProvisionNIC is a typed platform Network attachment.
type PVEProvisionNIC struct {
	NICID          domain.NICID         `json:"nic_id"`
	DeviceIndex    uint8                `json:"device_index"`
	MAC            string               `json:"mac"`
	Bridge         string               `json:"bridge"`
	VLANID         *uint16              `json:"vlan_id,omitempty"`
	Firewall       bool                 `json:"firewall"`
	Rate           domain.NICRatePolicy `json:"rate"`
	IPv4           *PVEIPConfig         `json:"ipv4,omitempty"`
	AdditionalIPv4 []PVEIPConfig        `json:"additional_ipv4,omitempty"`
	IPv4Blocks     []IPv4Block          `json:"ipv4_blocks,omitempty"`
	IPv6           *PVEIPConfig         `json:"ipv6,omitempty"`
	RoutedIPv6     []PVEIPConfig        `json:"routed_ipv6,omitempty"`
}

// InitialCredential is a transient guest bootstrap password. The Manager
// persists only Username; Password is injected into the authenticated Node
// call and must be removed before the Node journals the intent.
type InitialCredential struct {
	Username string `json:"username"`
	Password []byte `json:"password,omitempty"`
}

func (credential InitialCredential) validate(requirePassword bool) error {
	if len(credential.Username) == 0 || len(credential.Username) > 128 {
		return fmt.Errorf("initial credential username is invalid")
	}
	for _, character := range credential.Username {
		if character < 0x21 || character == 0x7f {
			return fmt.Errorf("initial credential username is invalid")
		}
	}
	if !requirePassword {
		if len(credential.Password) != 0 {
			return fmt.Errorf("initial credential intent contains a password")
		}
		return nil
	}
	if len(credential.Password) < 5 || len(credential.Password) > 1024 ||
		!utf8.Valid(credential.Password) || bytes.IndexByte(credential.Password, 0) >= 0 {
		return fmt.Errorf("initial credential password is invalid")
	}
	return nil
}

func validateInitialCredential(credential *InitialCredential, expectedUser string,
	requirePassword bool) error {
	if credential == nil {
		return nil
	}
	if credential.Username != expectedUser {
		return fmt.Errorf("initial credential user differs from the image contract")
	}
	return credential.validate(requirePassword)
}

func initialCredentialIntent(credential *InitialCredential) *InitialCredential {
	if credential == nil {
		return nil
	}
	return &InitialCredential{Username: credential.Username}
}

// PVEProvisionRequest contains only fixed clone/config semantics. It cannot
// carry raw PVE config strings, API paths, shell fragments, or secrets.
type PVEProvisionRequest struct {
	Operation         OperationMeta              `json:"operation"`
	Target            ServerTarget               `json:"target"`
	Source            PVEProvisionSource         `json:"source"`
	Name              string                     `json:"name"`
	Description       string                     `json:"description,omitempty"`
	Tags              []string                   `json:"tags,omitempty"`
	VCPUs             uint32                     `json:"vcpus"`
	MemoryBytes       domain.Bytes               `json:"memory_bytes"`
	CPUType           string                     `json:"cpu_type,omitempty"`
	SwapBytes         domain.Bytes               `json:"swap_bytes,omitempty"`
	SystemDiskBytes   domain.Bytes               `json:"system_disk_bytes"`
	SystemDiskQoS     domain.BlockIOPolicy       `json:"system_disk_qos"`
	OnBoot            bool                       `json:"on_boot"`
	GuestAgent        bool                       `json:"guest_agent"`
	OS                domain.GuestImageContract  `json:"os"`
	Timezone          string                     `json:"timezone,omitempty"`
	Access            *domain.GuestSSHAccess     `json:"access,omitempty"`
	InitialCredential *InitialCredential         `json:"initial_credential,omitempty"`
	Hardware          *domain.QEMUHardwarePolicy `json:"hardware,omitempty"`
	NICs              []PVEProvisionNIC          `json:"nics"`
}

// DurableIntent returns the request shape allowed in dispatch and Node
// journals. It preserves the credential user while removing the secret.
func (request PVEProvisionRequest) DurableIntent() PVEProvisionRequest {
	request.InitialCredential = initialCredentialIntent(request.InitialCredential)
	return request
}

// PVEProvisionResult contains only backend identities read back from the
// digest-checked target configuration after provisioning finalization.
type PVEProvisionResult struct {
	SystemVolumeBackendID string `json:"system_volume_backend_id"`
	// DataVolumeBackendIDs is populated for imported multi-disk guests. It is
	// ordered by device index and remains empty for the ordinary one-disk path.
	DataVolumeBackendIDs []string `json:"data_volume_backend_ids,omitempty"`
}

// PVEReinstallDisk binds one current PVE-managed disk to the platform Volume
// that replaces it. Data disks omit ReplacementVolumeID when they are kept.
type PVEReinstallDisk struct {
	CurrentVolumeID     string       `json:"current_volume_id"`
	ReplacementVolumeID string       `json:"replacement_volume_id,omitempty"`
	DeviceIndex         uint8        `json:"device_index"`
	Storage             string       `json:"storage"`
	ObjectID            string       `json:"object_id"`
	SizeBytes           domain.Bytes `json:"size_bytes"`
}

// PVEReinstallReplacement replaces storage inside one existing QEMU guest.
// VMID, NICs and non-disk guest configuration remain attached to that guest.
type PVEReinstallReplacement struct {
	Operation         OperationMeta             `json:"operation"`
	Target            ServerTarget              `json:"target"`
	Source            PVEProvisionSource        `json:"source"`
	SystemDisk        PVEReinstallDisk          `json:"system_disk"`
	DataDisks         []PVEReinstallDisk        `json:"data_disks,omitempty"`
	OS                domain.GuestImageContract `json:"os"`
	Timezone          string                    `json:"timezone,omitempty"`
	Start             bool                      `json:"start,omitzero"`
	Access            *domain.GuestSSHAccess    `json:"access,omitempty"`
	InitialCredential *InitialCredential        `json:"initial_credential,omitempty"`
	NICs              []PVEProvisionNIC         `json:"nics"`
}

func (replacement PVEReinstallReplacement) validateFields(formatAll, requirePassword bool) error {
	if replacement.Target.Validate() != nil || replacement.Target.PVE == nil ||
		replacement.Target.PVE.GuestType != domain.PVEGuestTypeQEMU ||
		replacement.Source.GuestType != domain.PVEGuestTypeQEMU ||
		replacement.Source.VMID < 100 || replacement.Source.VMID > 999999999 ||
		replacement.Source.VMID == replacement.Target.PVE.VMID ||
		!pveStoragePattern.MatchString(replacement.Source.Storage) ||
		!pveQEMUDiskPattern.MatchString(replacement.Source.SystemDisk) ||
		replacement.OS.Validate() != nil || !replacement.OS.GuestAgent ||
		!validOptionalGuestTimezone(replacement.Timezone) ||
		replacement.OS.Firmware.TPMModel != "" ||
		replacement.Access != nil && (replacement.OS.Family != domain.GuestOSLinux ||
			replacement.Access.Validate() != nil ||
			replacement.Access.Username != replacement.OS.CredentialUser) ||
		validateInitialCredential(replacement.InitialCredential,
			replacement.OS.CredentialUser, requirePassword) != nil ||
		validatePVEReinstallDisk(replacement.SystemDisk, true, true) != nil ||
		ValidatePVEProvisionNICs(replacement.NICs) != nil || len(replacement.DataDisks) > 31 {
		return fmt.Errorf("PVE reinstall replacement is invalid")
	}
	volumeIDs := map[string]struct{}{
		replacement.SystemDisk.CurrentVolumeID:     {},
		replacement.SystemDisk.ReplacementVolumeID: {},
	}
	objects := map[string]struct{}{replacement.SystemDisk.ObjectID: {}}
	indexes := map[uint8]struct{}{0: {}}
	for _, disk := range replacement.DataDisks {
		if validatePVEReinstallDisk(disk, false, formatAll) != nil ||
			(formatAll != (disk.ReplacementVolumeID != "")) {
			return fmt.Errorf("PVE reinstall data disk is invalid")
		}
		for _, id := range []string{disk.CurrentVolumeID, disk.ReplacementVolumeID} {
			if id == "" {
				continue
			}
			if _, exists := volumeIDs[id]; exists {
				return fmt.Errorf("PVE reinstall Volume identity is duplicated")
			}
			volumeIDs[id] = struct{}{}
		}
		if _, exists := objects[disk.ObjectID]; exists {
			return fmt.Errorf("PVE reinstall backend disk is duplicated")
		}
		objects[disk.ObjectID] = struct{}{}
		if _, exists := indexes[disk.DeviceIndex]; exists {
			return fmt.Errorf("PVE reinstall device index is duplicated")
		}
		indexes[disk.DeviceIndex] = struct{}{}
	}
	return nil
}

func validatePVEReinstallDisk(disk PVEReinstallDisk, system, replaced bool) error {
	if !nodeIdentifierPattern.MatchString(disk.CurrentVolumeID) ||
		(replaced && !nodeIdentifierPattern.MatchString(disk.ReplacementVolumeID)) ||
		(!replaced && disk.ReplacementVolumeID != "") ||
		!pveStoragePattern.MatchString(disk.Storage) ||
		!pveVolumeIDPattern.MatchString(disk.ObjectID) ||
		!strings.HasPrefix(disk.ObjectID, disk.Storage+":") ||
		strings.Contains(disk.ObjectID, "..") || disk.SizeBytes == 0 ||
		disk.SizeBytes > 1<<50 || uint64(disk.SizeBytes)%(1<<20) != 0 ||
		(system && disk.DeviceIndex != 0) || (!system && (disk.DeviceIndex == 0 || disk.DeviceIndex > 31)) {
		return fmt.Errorf("PVE reinstall disk is invalid")
	}
	return nil
}

// NativeProvisionSource is a read-only base object inside one verified
// StorageLocation.
type NativeProvisionSource struct {
	Location   NativeStorageTarget `json:"location"`
	ObjectPath string              `json:"object_path"`
	Format     string              `json:"format"`
}

// NativeProvisionVolume describes a new disk or an existing data disk retained on reinstall.
// ObjectPath is relative to Location.
type NativeProvisionVolume struct {
	// Reinstall keeps the original slot, including gaps left by detached disks.
	DeviceIndex    uint8                `json:"device_index,omitzero"`
	VolumeID       string               `json:"volume_id"`
	ObjectPath     string               `json:"object_path"`
	OwnershipToken string               `json:"ownership_token"`
	Location       NativeStorageTarget  `json:"location"`
	Format         string               `json:"format"`
	SizeBytes      domain.Bytes         `json:"size_bytes"`
	QoS            domain.BlockIOPolicy `json:"qos"`
}

// DataIndex resolves the implicit order of newly provisioned data disks.
func (volume NativeProvisionVolume) DataIndex(position int) uint8 {
	return cmp.Or(volume.DeviceIndex, uint8(position+1))
}

// NativeVolumeFact is the exact storage object readback returned by Node.
// Backing objects are StorageLocation-relative; external dependencies are
// represented only by BackingState=protected.
type NativeVolumeFact struct {
	VolumeID       string                    `json:"volume_id"`
	LocationID     domain.StorageLocationID  `json:"location_id"`
	ObjectPath     string                    `json:"object_path"`
	Format         string                    `json:"format"`
	VirtualBytes   domain.Bytes              `json:"virtual_bytes"`
	AllocatedBytes domain.Bytes              `json:"allocated_bytes"`
	BackingState   domain.VolumeBackingState `json:"backing_state"`
	BackingChain   []domain.VolumeBacking    `json:"backing_chain,omitempty"`
	Bitmaps        []domain.VolumeBitmap     `json:"bitmaps,omitempty"`
}

// Validate checks the complete Native storage fact without accepting a Host
// path or deriving format from ObjectPath.
func (fact NativeVolumeFact) Validate() error {
	if !nodeIdentifierPattern.MatchString(fact.VolumeID) || fact.LocationID == "" ||
		!validNativeObservedObjectPath(fact.ObjectPath) {
		return fmt.Errorf("Native Volume storage fact is invalid")
	}
	volume := domain.Volume{Storage: domain.StorageRef{LocationID: fact.LocationID},
		SourceKind: domain.VolumeSourceFile, ObjectPath: fact.ObjectPath, Format: fact.Format,
		SizeBytes: fact.VirtualBytes, AllocatedBytes: fact.AllocatedBytes,
		BackingState: fact.BackingState, BackingChain: fact.BackingChain, Bitmaps: fact.Bitmaps}
	if volume.ValidateObjectFacts() != nil {
		return fmt.Errorf("Native Volume storage fact is invalid")
	}
	return nil
}

// NativeManagedVolumeTarget is an exact platform-owned object beneath one
// verified StorageLocation. Node never derives a writable root from libvirt XML.
type NativeManagedVolumeTarget struct {
	VolumeID       string              `json:"volume_id"`
	OwnershipToken string              `json:"ownership_token"`
	Role           string              `json:"role"`
	DeviceIndex    uint8               `json:"device_index"`
	Location       NativeStorageTarget `json:"location"`
	ObjectPath     string              `json:"object_path"`
	Format         string              `json:"format"`
}

func (target NativeManagedVolumeTarget) Validate() error {
	extension := target.Format
	if target.Role == "cloud_init" {
		extension = "iso"
	}
	expectedObject := target.VolumeID + "." + target.OwnershipToken + "." + extension
	if target.ObjectPath != expectedObject || !nativeObjectPattern.MatchString(target.ObjectPath) {
		return fmt.Errorf("Native managed Volume name is invalid")
	}
	return target.ValidateExisting()
}

// ValidateExisting checks a current object. Imported names additionally require
// a matching domain ownership mapping before the Node can modify the object.
func (target NativeManagedVolumeTarget) ValidateExisting() error {
	if !nodeIdentifierPattern.MatchString(target.VolumeID) || !nodeIdentifierPattern.MatchString(target.OwnershipToken) ||
		target.Location.Validate() != nil || !validNativeObservedObjectPath(target.ObjectPath) ||
		(target.Format != "qcow2" && target.Format != "raw") ||
		(target.Role != "system" && target.Role != "data" && target.Role != "cloud_init") ||
		target.Role == "system" && target.DeviceIndex != 0 ||
		target.Role == "cloud_init" && (target.DeviceIndex != 32 || target.Format != "raw") ||
		target.Role == "data" && (target.DeviceIndex == 0 || target.DeviceIndex > 31) {
		return fmt.Errorf("Native managed Volume target is invalid")
	}
	return nil
}

// ValidateNativeManagedVolumes checks the existing objects of a single Native server.
func ValidateNativeManagedVolumes(volumes []NativeManagedVolumeTarget) error {
	if len(volumes) == 0 || len(volumes) > 33 {
		return fmt.Errorf("Native managed Volume set is invalid")
	}
	objects := make(map[string]bool, len(volumes))
	ids := make(map[string]struct{}, len(volumes))
	system, cloudInit := 0, 0
	for _, volume := range volumes {
		key := string(volume.Location.LocationID) + "\x00" + volume.ObjectPath
		if volume.ValidateExisting() != nil || objects[key] {
			return fmt.Errorf("Native managed Volume set is invalid")
		}
		if _, duplicate := ids[volume.VolumeID]; duplicate {
			return fmt.Errorf("Native managed Volume identity is duplicated")
		}
		objects[key] = true
		ids[volume.VolumeID] = struct{}{}
		switch volume.Role {
		case "system":
			system++
		case "cloud_init":
			cloudInit++
		}
	}
	if system != 1 || cloudInit > 1 {
		return fmt.Errorf("Native managed Volume set has an invalid system or cloud-init count")
	}
	return nil
}

// NativeProvisionNIC is one bridge attachment selected from platform Network
// inventory and IPAM. IP facts are passed to the cloud-init builder, not XML.
type NativeProvisionNIC PVEProvisionNIC

// NativeProvisionRequest is the complete typed libvirt create contract. Raw
// XML, QEMU arguments, device paths, and arbitrary firmware paths are absent.
type NativeProvisionRequest struct {
	Operation         OperationMeta             `json:"operation"`
	Target            ServerTarget              `json:"target"`
	Source            NativeProvisionSource     `json:"source"`
	SystemVolume      NativeProvisionVolume     `json:"system_volume"`
	DataVolumes       []NativeProvisionVolume   `json:"data_volumes,omitempty"`
	CloudInitVolume   NativeProvisionVolume     `json:"cloud_init_volume"`
	Name              string                    `json:"name"`
	Description       string                    `json:"description,omitempty"`
	Tags              []string                  `json:"tags,omitempty"`
	Architecture      string                    `json:"architecture"`
	Machine           string                    `json:"machine"`
	VCPUs             uint32                    `json:"vcpus"`
	MemoryBytes       domain.Bytes              `json:"memory_bytes"`
	CPUType           string                    `json:"cpu_type"`
	OS                domain.GuestImageContract `json:"os"`
	Timezone          string                    `json:"timezone,omitempty"`
	Access            *domain.GuestSSHAccess    `json:"access,omitempty"`
	InitialCredential *InitialCredential        `json:"initial_credential,omitempty"`
	Hardware          domain.QEMUHardwarePolicy `json:"hardware"`
	BootOrder         []domain.NativeBootDevice `json:"boot_order"`
	OnBoot            bool                      `json:"on_boot"`
	GuestAgent        bool                      `json:"guest_agent"`
	NICs              []NativeProvisionNIC      `json:"nics"`
	// Imported is used only by the authenticated cross-Provider migration
	// adapter after the system/data objects have passed their transfer manifests.
	Imported bool `json:"imported,omitempty"`
}

// DurableIntent returns the request shape allowed in dispatch and Node
// journals. It preserves the credential user while removing the secret.
func (request NativeProvisionRequest) DurableIntent() NativeProvisionRequest {
	request.InitialCredential = initialCredentialIntent(request.InitialCredential)
	return request
}

// NativeProvisionResult is read back after the domain and storage marker have
// both been verified.
type NativeProvisionResult struct {
	DomainUUID          string              `json:"domain_uuid"`
	SystemVolume        NativeVolumeFact    `json:"system_volume"`
	DataVolumes         []NativeVolumeFact  `json:"data_volumes,omitempty"`
	CloudInitVolume     NativeVolumeFact    `json:"cloud_init_volume"`
	ConfigurationDigest string              `json:"configuration_digest"`
	Configuration       domain.NativeConfig `json:"configuration"`
}

// RescueAction selects one side of the temporary Native rescue lifecycle.
type RescueAction string

const (
	RescueEnter RescueAction = "enter"
	RescueExit  RescueAction = "exit"
)

// NativeRescueObject is an operation-owned temporary object beneath one
// verified StorageLocation. Its identity is generated by Manager.
type NativeRescueObject struct {
	VolumeID       string              `json:"volume_id"`
	OwnershipToken string              `json:"ownership_token"`
	ObjectPath     string              `json:"object_path"`
	Location       NativeStorageTarget `json:"location"`
	Kind           string              `json:"kind"`
}

func (object NativeRescueObject) Validate() error {
	extension := "qcow2"
	if object.Kind == "seed" {
		extension = "iso"
	} else if object.Kind != "system" {
		return fmt.Errorf("Native rescue object kind is invalid")
	}
	expected := object.VolumeID + "." + object.OwnershipToken + "." + extension
	if !nodeIdentifierPattern.MatchString(object.VolumeID) ||
		!nodeIdentifierPattern.MatchString(object.OwnershipToken) ||
		object.Location.Validate() != nil || object.ObjectPath != expected ||
		!nativeObjectPattern.MatchString(object.ObjectPath) {
		return fmt.Errorf("Native rescue object is invalid")
	}
	return nil
}

// NativeRescueRequest contains the complete reversible rescue contract. The
// normal persistent configuration remains authoritative and unchanged.
type NativeRescueRequest struct {
	Operation              OperationMeta                 `json:"operation"`
	Action                 RescueAction                  `json:"action"`
	SessionID              string                        `json:"session_id"`
	ExpiresAt              time.Time                     `json:"expires_at"`
	Target                 ServerTarget                  `json:"target"`
	OriginalRevisionID     domain.NativeConfigRevisionID `json:"original_revision_id"`
	OriginalProviderDigest string                        `json:"original_provider_digest"`
	Configuration          domain.NativeConfig           `json:"configuration"`
	Source                 NativeProvisionSource         `json:"source"`
	RescueVolume           NativeRescueObject            `json:"rescue_volume"`
	SeedVolume             NativeRescueObject            `json:"seed_volume"`
	Image                  domain.GuestImageContract     `json:"image"`
	InitialCredential      *InitialCredential            `json:"initial_credential,omitempty"`
	NICs                   []NativeProvisionNIC          `json:"nics"`
}

// DurableIntent returns the request shape allowed in dispatch and Node
// journals. It preserves the credential user while removing the secret.
func (request NativeRescueRequest) DurableIntent() NativeRescueRequest {
	request.InitialCredential = initialCredentialIntent(request.InitialCredential)
	return request
}

func (request NativeRescueRequest) Validate() error {
	return request.validate(true)
}

// ValidateIntent accepts the secret-free form persisted by Manager and Node.
func (request NativeRescueRequest) ValidateIntent() error {
	return request.validate(false)
}

func (request NativeRescueRequest) validate(requirePassword bool) error {
	if request.Operation.Validate() != nil ||
		(request.Action != RescueEnter && request.Action != RescueExit) ||
		!nodeIdentifierPattern.MatchString(request.SessionID) || request.ExpiresAt.IsZero() ||
		request.Target.Validate() != nil || request.Target.Native == nil ||
		!nodeIdentifierPattern.MatchString(string(request.OriginalRevisionID)) ||
		!digestPattern.MatchString(request.OriginalProviderDigest) ||
		!request.Configuration.CanReplaceDefinition() || !request.Configuration.GuestAgent.Enabled ||
		request.Source.Location.Validate() != nil || !nativeObjectPattern.MatchString(request.Source.ObjectPath) ||
		(request.Source.Format != "qcow2" && request.Source.Format != "raw") ||
		request.RescueVolume.Validate() != nil || request.RescueVolume.Kind != "system" ||
		request.SeedVolume.Validate() != nil || request.SeedVolume.Kind != "seed" ||
		request.RescueVolume.VolumeID == request.SeedVolume.VolumeID ||
		request.RescueVolume.ObjectPath == request.SeedVolume.ObjectPath ||
		request.Image.Validate() != nil || !request.Image.GuestAgent ||
		request.Image.Architecture != request.Configuration.Machine.Architecture ||
		request.Image.Firmware.Type != request.Configuration.Firmware.Type ||
		request.Image.Firmware.SecureBoot != request.Configuration.Firmware.SecureBoot ||
		request.Image.Firmware.TPMModel != request.Configuration.Firmware.TPMModel ||
		request.Image.Firmware.TPMVersion != request.Configuration.Firmware.TPMVersion ||
		(request.Action == RescueEnter && validateInitialCredential(request.InitialCredential,
			request.Image.CredentialUser, requirePassword) != nil) ||
		(request.Action == RescueExit && request.InitialCredential != nil) ||
		validateNativeProvisionNICs(request.NICs) != nil ||
		len(request.NICs) != len(request.Configuration.NICs) {
		return fmt.Errorf("Native rescue request is invalid")
	}
	for index := range request.NICs {
		actual, expected := request.NICs[index], request.Configuration.NICs[index]
		if actual.NICID != expected.NICID || actual.DeviceIndex != expected.DeviceIndex ||
			actual.MAC != expected.MAC || actual.Bridge != expected.Bridge ||
			!equalUint16(actual.VLANID, expected.VLANID) || actual.Rate != expected.Rate {
			return fmt.Errorf("Native rescue NIC differs from committed configuration")
		}
	}
	return nil
}

// NativeRescueResult proves both the live rescue state and the unchanged
// normal persistent definition after one rescue transition.
type NativeRescueResult struct {
	SessionID                string       `json:"session_id"`
	Action                   RescueAction `json:"action"`
	LiveRescue               bool         `json:"live_rescue"`
	PersistentProviderDigest string       `json:"persistent_provider_digest"`
}

func (result NativeRescueResult) Matches(request NativeRescueRequest) bool {
	request = request.DurableIntent()
	return request.ValidateIntent() == nil && result.SessionID == request.SessionID &&
		result.Action == request.Action &&
		result.LiveRescue == (request.Action == RescueEnter) &&
		result.PersistentProviderDigest == request.OriginalProviderDigest
}

// ServerReinstallRequest is one destructive replacement state machine. The
// backend identity and both storage generations are fixed before the Node
// deletes anything; the replacement always advances the Binding generation by
// one. Exactly one typed replacement body must be present.
type ServerReinstallRequest struct {
	Operation                        OperationMeta               `json:"operation"`
	CurrentTarget                    ServerTarget                `json:"current_target"`
	CurrentGeneration                uint64                      `json:"current_generation"`
	PVE                              *PVEReinstallReplacement    `json:"pve,omitempty"`
	Native                           *NativeProvisionRequest     `json:"native,omitempty"`
	FormatAllDisks                   bool                        `json:"format_all_disks,omitempty"`
	CurrentNativeConfiguration       *domain.NativeConfig        `json:"current_native_configuration,omitempty"`
	CurrentNativeConfigurationDigest string                      `json:"current_native_configuration_digest,omitempty"`
	CurrentNativeVolumes             []NativeManagedVolumeTarget `json:"current_native_volumes,omitempty"`
}

// DurableIntent returns the request shape allowed in dispatch and Node
// journals. It preserves the credential user while removing the secret.
func (request ServerReinstallRequest) DurableIntent() ServerReinstallRequest {
	if request.PVE != nil {
		replacement := *request.PVE
		replacement.InitialCredential = initialCredentialIntent(replacement.InitialCredential)
		request.PVE = &replacement
	}
	if request.Native != nil {
		replacement := *request.Native
		replacement.InitialCredential = initialCredentialIntent(replacement.InitialCredential)
		request.Native = &replacement
	}
	return request
}

// Validate rejects cross-Provider replacement, backend retargeting, and
// generation reuse before the Node journal is touched.
func (request ServerReinstallRequest) Validate() error {
	return request.validate(true)
}

// ValidateIntent accepts the secret-free reinstall plan persisted by Manager
// and Node while preserving the same backend and replacement invariants.
func (request ServerReinstallRequest) ValidateIntent() error {
	return request.validate(false)
}

func (request ServerReinstallRequest) validate(requirePassword bool) error {
	if request.Operation.Validate() != nil || request.CurrentTarget.Validate() != nil ||
		request.CurrentGeneration == 0 || request.CurrentGeneration == ^uint64(0) ||
		request.Operation.BindingGeneration != request.CurrentGeneration+1 ||
		(request.PVE == nil) == (request.Native == nil) {
		return fmt.Errorf("Server reinstall identity is invalid")
	}
	var replacement OperationMeta
	var target ServerTarget
	switch {
	case request.PVE != nil:
		if request.CurrentTarget.PVE == nil || request.PVE.validateFields(request.FormatAllDisks, requirePassword) != nil ||
			*request.CurrentTarget.PVE != *request.PVE.Target.PVE || request.CurrentNativeConfiguration != nil ||
			request.CurrentNativeConfigurationDigest != "" || len(request.CurrentNativeVolumes) != 0 {
			return fmt.Errorf("PVE reinstall target is invalid")
		}
		replacement, target = request.PVE.Operation, request.PVE.Target
	case request.Native != nil:
		if request.CurrentTarget.Native == nil || request.Native.Imported || request.Native.validateFields(requirePassword) != nil ||
			request.CurrentTarget.Native.DomainUUID != request.Native.Target.Native.DomainUUID ||
			validateNativeReinstallContract(request) != nil {
			return fmt.Errorf("Native reinstall target is invalid")
		}
		replacement, target = request.Native.Operation, request.Native.Target
	}
	if replacement != request.Operation || target.ServerID != request.CurrentTarget.ServerID ||
		target.IncarnationID == request.CurrentTarget.IncarnationID {
		return fmt.Errorf("Server reinstall replacement identity is invalid")
	}
	return nil
}

func validateNativeReinstallContract(request ServerReinstallRequest) error {
	config, replacement := request.CurrentNativeConfiguration, request.Native
	if config == nil || !config.CanReplaceDefinition() ||
		!digestPattern.MatchString(request.CurrentNativeConfigurationDigest) || len(config.Media) != 0 ||
		ValidateNativeManagedVolumes(request.CurrentNativeVolumes) != nil ||
		len(request.CurrentNativeVolumes) != len(config.Disks) || !config.Firmware.CanRetainTPM(replacement.OS.Firmware) ||
		!nativeReinstallNICsMatch(config.NICs, replacement.NICs) {
		return fmt.Errorf("Native reinstall configuration is invalid")
	}
	current := make(map[string]NativeManagedVolumeTarget, len(config.Disks))
	for _, volume := range request.CurrentNativeVolumes {
		current[volume.VolumeID] = volume
	}
	data := 0
	for _, disk := range config.Disks {
		old, ok := current[disk.VolumeID]
		if !ok || old.Role != disk.Role || old.DeviceIndex != disk.DeviceIndex || old.Format != disk.Format {
			return fmt.Errorf("Native reinstall Volume mapping differs from configuration")
		}
		if disk.Role != "data" {
			continue
		}
		if data >= len(replacement.DataVolumes) {
			return fmt.Errorf("Native reinstall data disk is missing")
		}
		next := replacement.DataVolumes[data]
		if next.DeviceIndex != old.DeviceIndex || next.Format != old.Format || next.Location != old.Location ||
			next.QoS != disk.QoS || !request.FormatAllDisks && (next.VolumeID != old.VolumeID ||
			next.ObjectPath != old.ObjectPath || next.OwnershipToken != old.OwnershipToken) {
			return fmt.Errorf("Native reinstall data disk mapping changed")
		}
		data++
	}
	if data != len(replacement.DataVolumes) {
		return fmt.Errorf("Native reinstall data disk count differs")
	}
	fresh := []NativeProvisionVolume{replacement.SystemVolume, replacement.CloudInitVolume}
	if request.FormatAllDisks {
		fresh = append(fresh, replacement.DataVolumes...)
	}
	for _, volume := range fresh {
		if _, exists := current[volume.VolumeID]; exists {
			return fmt.Errorf("Native reinstall reuses a current Volume")
		}
		extension := volume.Format
		if volume.VolumeID == replacement.CloudInitVolume.VolumeID {
			extension = "iso"
		}
		if volume.ObjectPath != volume.VolumeID+"."+volume.OwnershipToken+"."+extension {
			return fmt.Errorf("Native reinstall replacement name is invalid")
		}
	}
	_, err := replacement.CanonicalConfig()
	return err
}

func nativeReinstallNICsMatch(current []domain.NativeNICAttachment,
	replacement []NativeProvisionNIC) bool {
	if len(current) != len(replacement) {
		return false
	}
	byID := make(map[domain.NICID]domain.NativeNICAttachment, len(current))
	for _, nic := range current {
		byID[nic.NICID] = nic
	}
	for _, nic := range replacement {
		actual, exists := byID[nic.NICID]
		if !exists || actual.DeviceIndex != nic.DeviceIndex || actual.MAC != nic.MAC ||
			actual.Bridge != nic.Bridge || !equalUint16(actual.VLANID, nic.VLANID) ||
			actual.Rate != nic.Rate {
			return false
		}
	}
	return true
}

// ServerReinstallResult contains the exact replacement storage identity. The
// Manager still requires fresh inventory before switching the Binding.
type ServerReinstallResult struct {
	PVE        *PVEProvisionResult    `json:"pve,omitempty"`
	Native     *NativeProvisionResult `json:"native,omitempty"`
	StartError string                 `json:"start_error,omitempty"`
}

// Reinstall start errors accompany a verified disk replacement.
const (
	ReinstallStartFailed      = "reinstall_start_failed"
	ReinstallStartUnconfirmed = "reinstall_start_unconfirmed"
)

// PVEMigrateRequest moves one database-bound PVE guest between nodes in the
// same PVE cluster while retaining service and incarnation identity. Source
// and destination node names are Manager-selected topology facts, never
// user-provided shell fragments.
type PVEMigrateRequest struct {
	Operation         OperationMeta        `json:"operation"`
	CurrentTarget     ServerTarget         `json:"current_target"`
	CurrentGeneration uint64               `json:"current_generation"`
	SourceNode        string               `json:"source_node"`
	TargetNode        string               `json:"target_node"`
	ExpectedDigest    string               `json:"expected_digest"`
	TargetStorage     string               `json:"target_storage"`
	Mode              domain.MigrationMode `json:"mode"`
	ChangesAddresses  bool                 `json:"changes_addresses,omitzero"`
}

// Validate rejects cross-backend retargeting and implicit power semantics.
func (request PVEMigrateRequest) Validate() error {
	if request.Operation.Validate() != nil || request.CurrentTarget.Validate() != nil ||
		request.CurrentTarget.PVE == nil || request.CurrentGeneration == 0 ||
		request.CurrentGeneration == ^uint64(0) ||
		request.Operation.BindingGeneration != request.CurrentGeneration+1 ||
		!pveGuestNamePattern.MatchString(request.SourceNode) ||
		!pveGuestNamePattern.MatchString(request.TargetNode) || request.SourceNode == request.TargetNode ||
		!pveStoragePattern.MatchString(request.TargetStorage) ||
		!pveConfigDigestPattern.MatchString(request.ExpectedDigest) ||
		request.ChangesAddresses && request.Mode != domain.PVEMigrationOffline {
		return fmt.Errorf("PVE migration identity is invalid")
	}
	switch request.Mode {
	case domain.PVEMigrationOffline:
	case domain.PVEMigrationOnline:
		if request.CurrentTarget.PVE.GuestType != domain.PVEGuestTypeQEMU {
			return fmt.Errorf("only PVE QEMU supports online migration")
		}
	case domain.PVEMigrationRestart:
		if request.CurrentTarget.PVE.GuestType != domain.PVEGuestTypeLXC {
			return fmt.Errorf("restart migration is specific to PVE LXC")
		}
	default:
		return fmt.Errorf("PVE migration mode is invalid")
	}
	return nil
}

// PVEMigrateResult is a typed target-node readback after migration.
type PVEMigrateResult struct {
	Inspection   PVEBackendInspection `json:"inspection"`
	QuotaHandoff *MeterQuotaState     `json:"quota_handoff,omitempty"`
}

// PVERebindRequest advances the database binding after an administrator has
// explicitly accepted an externally changed Host placement. It never moves,
// clones, recreates, or changes the backend.
type PVERebindRequest struct {
	Operation         OperationMeta `json:"operation"`
	Target            ServerTarget  `json:"target"`
	CurrentGeneration uint64        `json:"current_generation"`
	ExpectedNode      string        `json:"expected_node"`
	ExpectedDigest    string        `json:"expected_digest"`
}

// Validate fixes the old and new binding generations and the exact target-node
// configuration revision into one replay-safe request.
func (request PVERebindRequest) Validate() error {
	if request.Operation.Validate() != nil || request.Target.Validate() != nil || request.Target.PVE == nil ||
		request.CurrentGeneration == 0 || request.CurrentGeneration == ^uint64(0) ||
		request.Operation.BindingGeneration != request.CurrentGeneration+1 ||
		!pveGuestNamePattern.MatchString(request.ExpectedNode) ||
		!pveConfigDigestPattern.MatchString(request.ExpectedDigest) {
		return fmt.Errorf("PVE rebind identity is invalid")
	}
	return nil
}

// PVERebindResult is the exact target-node readback accepted by the new binding.
type PVERebindResult struct {
	Inspection PVEBackendInspection `json:"inspection"`
}

// Matches rejects a result from another backend, Host, or configuration revision.
func (result PVERebindResult) Matches(request PVERebindRequest) bool {
	if request.Validate() != nil || result.Inspection.Validate() != nil ||
		result.Inspection.NodeName != request.ExpectedNode ||
		result.Inspection.Request.GuestType != request.Target.PVE.GuestType ||
		result.Inspection.Request.VMID != request.Target.PVE.VMID ||
		result.Inspection.ConfigurationDigest != request.ExpectedDigest {
		return false
	}
	return true
}

// Validate checks the migrated target without accepting raw PVE config.
func (result PVEMigrateResult) Validate() error {
	if result.Inspection.Validate() != nil || result.QuotaHandoff != nil && result.QuotaHandoff.Validate() != nil {
		return fmt.Errorf("PVE migration result is invalid")
	}
	return nil
}

// Validate checks one and only one typed Provider result.
func (result ServerReinstallResult) Validate() error {
	if (result.PVE == nil) == (result.Native == nil) {
		return fmt.Errorf("Server reinstall result must contain one Provider body")
	}
	if result.PVE != nil {
		if result.PVE.SystemVolumeBackendID == "" || len(result.PVE.SystemVolumeBackendID) > 512 ||
			strings.ContainsAny(result.PVE.SystemVolumeBackendID, "\x00\r\n") ||
			result.StartError != "" && result.StartError != ReinstallStartFailed && result.StartError != ReinstallStartUnconfirmed {
			return fmt.Errorf("PVE reinstall result is invalid")
		}
		return nil
	}
	if result.StartError != "" {
		return fmt.Errorf("Native reinstall does not include a start result")
	}
	return result.Native.Validate()
}

// NativeConfigurationGetRequest reads the exact desired/observed incarnation.
type NativeConfigurationGetRequest struct {
	Target                 ServerTarget        `json:"target"`
	BindingGeneration      uint64              `json:"binding_generation"`
	Expected               domain.NativeConfig `json:"expected"`
	ExpectedProviderDigest string              `json:"expected_provider_digest"`
}

// NativeConfigurationSnapshot is a typed libvirt configuration projection.
type NativeConfigurationSnapshot struct {
	Current             domain.NativeConfig `json:"current"`
	ConfigurationDigest string              `json:"configuration_digest"`
	CapturedAt          time.Time           `json:"captured_at"`
}

// NativeConfigureRequest applies a complete NativeConfig with optimistic
// revision and confirmed plan digests.
type NativeConfigureRequest struct {
	Operation              OperationMeta       `json:"operation"`
	Target                 ServerTarget        `json:"target"`
	ExpectedConfigDigest   string              `json:"expected_config_digest"`
	ExpectedProviderDigest string              `json:"expected_provider_digest"`
	PlanDigest             string              `json:"plan_digest"`
	Current                domain.NativeConfig `json:"current"`
	Desired                domain.NativeConfig `json:"desired"`
}

// NativeConfigureResult is the post-write libvirt configuration revision.
type NativeConfigureResult struct {
	ConfigurationDigest string `json:"configuration_digest"`
}

// NativeNormalizationRequest executes one Manager-persisted conversion or
// configuration-authority transfer. Provider-native XML enters this message
// only when restoring one encrypted recovery bundle.
type NativeNormalizationRequest struct {
	Operation              OperationMeta                        `json:"operation"`
	Target                 ServerTarget                         `json:"target"`
	HostID                 domain.HostID                        `json:"host_id"`
	PlanID                 domain.NativeNormalizationPlanID     `json:"plan_id"`
	PlanDigest             string                               `json:"plan_digest"`
	BaseRevisionID         domain.NativeConfigRevisionID        `json:"base_revision_id"`
	ExpectedConfigDigest   string                               `json:"expected_config_digest"`
	ExpectedProviderDigest string                               `json:"expected_provider_digest"`
	HostCapabilityDigest   string                               `json:"host_capability_digest"`
	Mode                   domain.NativeNormalizationMode       `json:"mode"`
	Before                 domain.NativeConfig                  `json:"before"`
	After                  domain.NativeConfig                  `json:"after"`
	Changes                []domain.NativeNormalizationChange   `json:"changes"`
	NICPolicy              *NICPolicySnapshot                   `json:"nic_policy,omitempty"`
	Volumes                []NativeNormalizationVolumeTarget    `json:"volumes,omitempty"`
	RequiredDowntime       domain.NativeNormalizationDowntime   `json:"required_downtime"`
	Validation             domain.NativeNormalizationValidation `json:"validation"`
	MeterBoundary          bool                                 `json:"meter_boundary"`
	Rollback               domain.NativeNormalizationRollback   `json:"rollback"`
}

// NativeNormalizationVolumeTarget resolves one immutable plan manifest to the
// exact Host-local StorageLocation. Host paths remain outside the plan digest.
type NativeNormalizationVolumeTarget struct {
	Manifest domain.NativeNormalizationVolume `json:"manifest"`
	Location NativeStorageTarget              `json:"location"`
}

func (target NativeNormalizationVolumeTarget) Validate() error {
	if target.Manifest.Validate() != nil || target.Location.Validate() != nil ||
		target.Location.LocationID != target.Manifest.LocationID {
		return fmt.Errorf("Native normalization Volume target is invalid")
	}
	return nil
}

// NativeNormalizationResult proves the Provider revision checked at the
// conversion boundary. Metadata-only converters legitimately keep it equal.
type NativeNormalizationResult struct {
	PlanID                    domain.NativeNormalizationPlanID `json:"plan_id"`
	PlanDigest                string                           `json:"plan_digest"`
	ConfigurationDigest       string                           `json:"configuration_digest"`
	ProviderArtifactSetDigest string                           `json:"provider_artifact_set_digest,omitempty"`
	Volumes                   []NativeVolumeFact               `json:"volumes,omitempty"`
}

// ServerVolumeGrowRequest expands one exact platform-owned Volume. Provider
// storage facts are derived by the Manager; no host path or raw device name
// crosses the Node boundary.
type ServerVolumeGrowRequest struct {
	Operation      OperationMeta        `json:"operation"`
	Target         ServerTarget         `json:"target"`
	VolumeID       string               `json:"volume_id"`
	Storage        domain.StorageRef    `json:"storage"`
	PVEStorage     string               `json:"pve_storage,omitempty"`
	NativeLocation *NativeStorageTarget `json:"native_location,omitempty"`
	ObjectID       string               `json:"object_id"`
	Role           string               `json:"role"`
	DeviceIndex    uint8                `json:"device_index"`
	CurrentSize    domain.Bytes         `json:"current_size"`
	RequestedSize  domain.Bytes         `json:"requested_size"`
}

// ServerVolumeGrowResult is the verified backend capacity after resize.
type ServerVolumeGrowResult struct {
	VolumeID            string            `json:"volume_id"`
	ObjectID            string            `json:"object_id"`
	SizeBytes           domain.Bytes      `json:"size_bytes"`
	NativeObject        *NativeVolumeFact `json:"native_object,omitempty"`
	ConfigurationDigest string            `json:"configuration_digest"`
}

// ServerVolumeChangeRequest carries one discriminated data-disk transition.
// Native storage is an administrator-verified root plus a generated relative
// object ID; no user-provided host path crosses this boundary.
type ServerVolumeChangeRequest struct {
	Operation              OperationMeta                `json:"operation"`
	Target                 ServerTarget                 `json:"target"`
	Change                 domain.VolumeChange          `json:"change"`
	DeleteMode             domain.VolumeDeleteMode      `json:"delete_mode,omitempty"`
	VolumeID               string                       `json:"volume_id"`
	Storage                domain.StorageRef            `json:"storage"`
	PVEStorage             string                       `json:"pve_storage,omitempty"`
	NativeLocation         *NativeStorageTarget         `json:"native_location,omitempty"`
	NativeAttachment       *domain.NativeDiskAttachment `json:"native_attachment,omitempty"`
	ExpectedProviderDigest string                       `json:"expected_provider_digest,omitempty"`
	DeviceIndex            uint8                        `json:"device_index"`
	SizeBytes              domain.Bytes                 `json:"size_bytes"`
	Format                 string                       `json:"format"`
	ObjectID               string                       `json:"object_id,omitempty"`
}

// ServerVolumeChangeResult is the exact persistent attachment state read back
// after a change. Deleted objects have an empty ObjectID.
type ServerVolumeChangeResult struct {
	VolumeID            string                       `json:"volume_id"`
	Change              domain.VolumeChange          `json:"change"`
	ObjectID            string                       `json:"object_id,omitempty"`
	NativeObject        *NativeVolumeFact            `json:"native_object,omitempty"`
	NativeAttachment    *domain.NativeDiskAttachment `json:"native_attachment,omitempty"`
	DeviceIndex         uint8                        `json:"device_index"`
	SizeBytes           domain.Bytes                 `json:"size_bytes"`
	Attached            bool                         `json:"attached"`
	Deleted             bool                         `json:"deleted"`
	ConfigurationDigest string                       `json:"configuration_digest"`
}

// ServerNICChangeRequest carries the complete before/after attachment values.
// The Manager derives both from IPAM and verified Host placement.
type ServerNICChangeRequest struct {
	Operation              OperationMeta               `json:"operation"`
	Target                 ServerTarget                `json:"target"`
	Change                 domain.NICChange            `json:"change"`
	Before                 *PVEProvisionNIC            `json:"before,omitempty"`
	After                  *PVEProvisionNIC            `json:"after,omitempty"`
	NativeBefore           *domain.NativeNICAttachment `json:"native_before,omitempty"`
	NativeAfter            *domain.NativeNICAttachment `json:"native_after,omitempty"`
	ExpectedProviderDigest string                      `json:"expected_provider_digest,omitempty"`
	NativePolicyBefore     *NICPolicySnapshot          `json:"native_policy_before,omitempty"`
	NativePolicy           *NICPolicySnapshot          `json:"native_policy,omitempty"`
	NativeSeed             *NativeNICSeedChange        `json:"native_seed,omitempty"`
}

// NativeNICSeedChange binds a stopped-guest NIC attachment transition to the
// complete boot-time network configuration on the existing managed seed.
type NativeNICSeedChange struct {
	Volume         NativeManagedVolumeTarget  `json:"volume"`
	Name           string                     `json:"name"`
	Initialization domain.GuestInitialization `json:"initialization"`
	Before         []PVEProvisionNIC          `json:"before"`
	After          []PVEProvisionNIC          `json:"after"`
}

// ServerNICChangeResult proves whether the exact platform NIC is present.
type ServerNICChangeResult struct {
	NICID               domain.NICID                `json:"nic_id"`
	Change              domain.NICChange            `json:"change"`
	Present             bool                        `json:"present"`
	NativeAttachment    *domain.NativeNICAttachment `json:"native_attachment,omitempty"`
	ConfigurationDigest string                      `json:"configuration_digest"`
}

// NativeMediaSource is one ready immutable ISO copy in a controlled location.
type NativeMediaSource struct {
	AssignmentID string                 `json:"assignment_id"`
	ImageCopyID  string                 `json:"image_copy_id"`
	RevisionID   domain.ImageRevisionID `json:"revision_id"`
	Digest       string                 `json:"digest"`
	SizeBytes    domain.Bytes           `json:"size_bytes"`
	Storage      domain.StorageRef      `json:"storage"`
	Location     NativeStorageTarget    `json:"location"`
	ObjectID     string                 `json:"object_id"`
}

// NativeMediaMountRequest attaches one ISO to a fixed virtual SATA slot.
type NativeMediaMountRequest struct {
	Operation              OperationMeta                `json:"operation"`
	Target                 ServerTarget                 `json:"target"`
	Slot                   uint8                        `json:"slot"`
	Source                 NativeMediaSource            `json:"source"`
	Attachment             domain.NativeMediaAttachment `json:"attachment"`
	ExpectedProviderDigest string                       `json:"expected_provider_digest"`
}

// NativeMediaEjectRequest removes the exact current catalog object.
type NativeMediaEjectRequest struct {
	Operation              OperationMeta                `json:"operation"`
	Target                 ServerTarget                 `json:"target"`
	AssignmentID           string                       `json:"assignment_id"`
	Slot                   uint8                        `json:"slot"`
	ObjectID               string                       `json:"object_id"`
	Attachment             domain.NativeMediaAttachment `json:"attachment"`
	ExpectedProviderDigest string                       `json:"expected_provider_digest"`
}

// NativeMediaResult is the verified persistent domain media state.
type NativeMediaResult struct {
	AssignmentID        string                        `json:"assignment_id"`
	Slot                uint8                         `json:"slot"`
	ObjectID            string                        `json:"object_id,omitempty"`
	Mounted             bool                          `json:"mounted"`
	NativeAttachment    *domain.NativeMediaAttachment `json:"native_attachment,omitempty"`
	ConfigurationDigest string                        `json:"configuration_digest"`
}

// PVEMediaSource is one ready immutable ISO volume in controlled PVE storage.
type PVEMediaSource struct {
	AssignmentID string                 `json:"assignment_id"`
	ImageCopyID  string                 `json:"image_copy_id"`
	RevisionID   domain.ImageRevisionID `json:"revision_id"`
	Digest       string                 `json:"digest"`
	SizeBytes    domain.Bytes           `json:"size_bytes"`
	Storage      string                 `json:"storage"`
	VolumeID     string                 `json:"volume_id"`
}

// PVEMediaMountRequest attaches one controlled ISO to a fixed QEMU SATA slot.
type PVEMediaMountRequest struct {
	Operation OperationMeta  `json:"operation"`
	Target    ServerTarget   `json:"target"`
	Slot      uint8          `json:"slot"`
	Source    PVEMediaSource `json:"source"`
}

// PVEMediaEjectRequest removes the exact current catalog ISO from one slot.
type PVEMediaEjectRequest struct {
	Operation    OperationMeta `json:"operation"`
	Target       ServerTarget  `json:"target"`
	AssignmentID string        `json:"assignment_id"`
	Slot         uint8         `json:"slot"`
	Storage      string        `json:"storage"`
	VolumeID     string        `json:"volume_id"`
}

// PVEMediaResult is the exact persistent QEMU media-slot readback.
type PVEMediaResult struct {
	AssignmentID        string `json:"assignment_id"`
	Slot                uint8  `json:"slot"`
	VolumeID            string `json:"volume_id,omitempty"`
	Mounted             bool   `json:"mounted"`
	ConfigurationDigest string `json:"configuration_digest"`
}

// PVEConfigureRequest applies one complete typed configuration against the
// exact PVE config digest shown in the confirmed change plan.
type PVEConfigureRequest struct {
	Operation      OperationMeta     `json:"operation"`
	Target         ServerTarget      `json:"target"`
	ExpectedDigest string            `json:"expected_digest"`
	PlanDigest     string            `json:"plan_digest"`
	Desired        domain.ServerSpec `json:"desired"`
}

// PVEConfigureResult is the freshly read config revision after the write.
type PVEConfigureResult struct {
	ConfigurationDigest string `json:"configuration_digest"`
}

// Validate checks the exact Provider revision returned after configuration.
func (result PVEConfigureResult) Validate() error {
	if !pveConfigDigestPattern.MatchString(result.ConfigurationDigest) {
		return fmt.Errorf("PVE configuration result is invalid")
	}
	return nil
}

// PVEConfigurationGetRequest reads one exact managed backend incarnation.
type PVEConfigurationGetRequest struct {
	Target            ServerTarget `json:"target"`
	BindingGeneration uint64       `json:"binding_generation"`
}

// PVEConfigurationSnapshot is the typed PVE source-of-truth used to build a
// change plan. Provider-only coordination fields remain explicit.
type PVEConfigurationSnapshot struct {
	Current             domain.ServerSpec `json:"current"`
	ConfigurationDigest string            `json:"configuration_digest"`
	PendingFields       []string          `json:"pending_fields,omitempty"`
	ConfigLock          string            `json:"config_lock,omitempty"`
	HAState             string            `json:"ha_state,omitempty"`
	CapturedAt          time.Time         `json:"captured_at"`
}

// Validate checks that the read request identifies the same current Binding.
func (request PVEConfigurationGetRequest) Validate() error {
	if request.Target.Validate() != nil || request.Target.PVE == nil || request.BindingGeneration == 0 {
		return fmt.Errorf("PVE configuration read target is invalid")
	}
	return nil
}

// Validate checks a bounded, internally consistent PVE configuration snapshot.
func (snapshot PVEConfigurationSnapshot) Validate() error {
	if snapshot.Current.Validate() != nil || !pveConfigDigestPattern.MatchString(snapshot.ConfigurationDigest) ||
		snapshot.CapturedAt.IsZero() || len(snapshot.PendingFields) > 256 || len(snapshot.ConfigLock) > 128 ||
		len(snapshot.HAState) > 128 {
		return fmt.Errorf("PVE configuration snapshot is invalid")
	}
	for _, field := range snapshot.PendingFields {
		if !pveConfigFieldPattern.MatchString(field) {
			return fmt.Errorf("PVE pending configuration field is invalid")
		}
	}
	return nil
}

// Validate rejects raw config maps and mismatched PVE guest kinds.
func (request PVEConfigureRequest) Validate() error {
	if err := request.Operation.Validate(); err != nil {
		return err
	}
	if err := request.Target.Validate(); err != nil || request.Target.PVE == nil ||
		!pveConfigDigestPattern.MatchString(request.ExpectedDigest) ||
		!digestPattern.MatchString(request.PlanDigest) || request.Desired.Validate() != nil {
		return fmt.Errorf("PVE configuration request is invalid")
	}
	wanted := domain.ServerKindPVEQEMU
	if request.Target.PVE.GuestType == domain.PVEGuestTypeLXC {
		wanted = domain.ServerKindPVELXC
	}
	if request.Desired.Kind != wanted {
		return fmt.Errorf("PVE configuration kind does not match target")
	}
	return nil
}

// PVEConfigureInputDigest is recomputed by the Node before journaling.
func PVEConfigureInputDigest(request PVEConfigureRequest) (string, error) {
	if !nodeIdentifierPattern.MatchString(string(request.Operation.OperationID)) ||
		request.Operation.BindingGeneration == 0 {
		return "", fmt.Errorf("Operation identity or Binding generation is invalid")
	}
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	if err := request.Validate(); err != nil {
		return "", err
	}
	raw, err := json.Marshal(struct {
		Method            Method            `json:"method"`
		Target            ServerTarget      `json:"target"`
		ExpectedDigest    string            `json:"expected_digest"`
		PlanDigest        string            `json:"plan_digest"`
		Desired           domain.ServerSpec `json:"desired"`
		BindingGeneration uint64            `json:"binding_generation"`
	}{
		Method: MethodServerConfigure, Target: request.Target,
		ExpectedDigest: request.ExpectedDigest, PlanDigest: request.PlanDigest,
		Desired: request.Desired, BindingGeneration: request.Operation.BindingGeneration,
	})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

// PVEConfigurationPlanDigest binds confirmation to one backend incarnation,
// exact PVE config revision, and complete typed desired configuration.
func PVEConfigurationPlanDigest(target ServerTarget, expectedDigest string, desired domain.ServerSpec) (string, error) {
	if err := target.Validate(); err != nil || target.PVE == nil ||
		!pveConfigDigestPattern.MatchString(expectedDigest) || desired.Validate() != nil {
		return "", fmt.Errorf("PVE configuration plan input is invalid")
	}
	wanted := domain.ServerKindPVEQEMU
	if target.PVE.GuestType == domain.PVEGuestTypeLXC {
		wanted = domain.ServerKindPVELXC
	}
	if desired.Kind != wanted {
		return "", fmt.Errorf("PVE configuration kind does not match target")
	}
	raw, err := json.Marshal(struct {
		Target        ServerTarget      `json:"target"`
		CurrentDigest string            `json:"current_digest"`
		Desired       domain.ServerSpec `json:"desired"`
	}{Target: target, CurrentDigest: expectedDigest, Desired: desired})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

// Validate rejects missing, oversized, or multiline backend identities.
func (result PVEProvisionResult) Validate() error {
	if result.SystemVolumeBackendID == "" || len(result.SystemVolumeBackendID) > 512 ||
		strings.TrimSpace(result.SystemVolumeBackendID) != result.SystemVolumeBackendID ||
		strings.ContainsAny(result.SystemVolumeBackendID, "\x00\r\n") || len(result.DataVolumeBackendIDs) > 31 {
		return fmt.Errorf("PVE provision result is invalid")
	}
	seen := map[string]struct{}{result.SystemVolumeBackendID: {}}
	for _, id := range result.DataVolumeBackendIDs {
		if id == "" || len(id) > 512 || strings.TrimSpace(id) != id ||
			strings.ContainsAny(id, "\x00\r\n") {
			return fmt.Errorf("PVE provision result is invalid")
		}
		if _, exists := seen[id]; exists {
			return fmt.Errorf("PVE provision result is invalid")
		}
		seen[id] = struct{}{}
	}
	return nil
}

// Validate rejects ambiguous or unsupported PVE provisioning fields before
// the Node journal or Driver is touched.
func (request PVEProvisionRequest) Validate() error {
	if err := request.Operation.Validate(); err != nil {
		return err
	}
	return request.validateFields(true)
}

// ValidateIntent accepts the secret-free form stored in durable dispatch and
// Node journal records.
func (request PVEProvisionRequest) ValidateIntent() error {
	if err := request.Operation.Validate(); err != nil {
		return err
	}
	return request.validateFields(false)
}

func (request PVEProvisionRequest) validateFields(requirePassword bool) error {
	if err := request.Target.Validate(); err != nil || request.Target.PVE == nil {
		return fmt.Errorf("PVE target is invalid")
	}
	qemu := request.Target.PVE.GuestType == domain.PVEGuestTypeQEMU
	if !validOptionalGuestTimezone(request.Timezone) {
		return fmt.Errorf("PVE guest timezone is invalid")
	}
	accessUser := request.OS.CredentialUser
	if !qemu {
		accessUser = "root"
	}
	if request.Source.GuestType != request.Target.PVE.GuestType ||
		request.Source.VMID < 100 || request.Source.VMID > 999999999 ||
		request.Source.VMID == request.Target.PVE.VMID ||
		!pveStoragePattern.MatchString(request.Source.Storage) ||
		!allowedPVEDisk(request.Target.PVE.GuestType, request.Source.SystemDisk) ||
		!pveGuestNamePattern.MatchString(request.Name) || request.VCPUs == 0 || request.VCPUs > 1024 ||
		request.MemoryBytes < 16<<20 || request.MemoryBytes > 1<<50 || uint64(request.MemoryBytes)%(1<<20) != 0 ||
		request.SwapBytes > 1<<50 || uint64(request.SwapBytes)%(1<<20) != 0 ||
		request.SystemDiskBytes == 0 || request.SystemDiskBytes > 1<<50 || uint64(request.SystemDiskBytes)%(1<<20) != 0 || len(request.NICs) == 0 || len(request.NICs) > 8 ||
		request.SystemDiskQoS.Validate() != nil ||
		request.OS.Validate() != nil ||
		request.Access != nil && (!qemu || request.OS.Family != domain.GuestOSLinux ||
			request.Access.Validate() != nil || request.Access.Username != accessUser) ||
		validateInitialCredential(request.InitialCredential, accessUser, requirePassword) != nil ||
		request.Target.PVE.GuestType == domain.PVEGuestTypeLXC && request.OS.Family != domain.GuestOSLinux ||
		request.Target.PVE.GuestType == domain.PVEGuestTypeLXC && request.GuestAgent ||
		request.Target.PVE.GuestType == domain.PVEGuestTypeLXC && request.Hardware != nil ||
		request.Target.PVE.GuestType == domain.PVEGuestTypeLXC && request.CPUType != "" ||
		qemu && !domain.ValidCPUType(request.CPUType) ||
		qemu && (!request.GuestAgent || !request.OS.GuestAgent) ||
		qemu && request.OS.Firmware.TPMModel != "" ||
		qemu && (request.Hardware == nil || request.Hardware.Validate() != nil) ||
		qemu && request.OS.Architecture == "x86_64" && request.Hardware.MachineFamily == "virt" ||
		qemu && request.OS.Architecture == "aarch64" &&
			(request.Hardware.MachineFamily != "virt" || request.CPUType == domain.CPUTypePortableV2AES) ||
		qemu && (uint64(request.SystemDiskQoS.ReadBPS)%(128<<10) != 0 ||
			uint64(request.SystemDiskQoS.WriteBPS)%(128<<10) != 0) ||
		qemu && request.SwapBytes != 0 ||
		!qemu && request.SystemDiskQoS != (domain.BlockIOPolicy{}) ||
		len(request.Description) > 1024 || strings.ContainsAny(request.Description, "\x00\r") || len(request.Tags) > 32 {
		return fmt.Errorf("PVE provisioning fields are invalid")
	}
	seenTags := make(map[string]struct{}, len(request.Tags))
	for _, tag := range request.Tags {
		if !pveTagPattern.MatchString(tag) {
			return fmt.Errorf("PVE tag is invalid")
		}
		if _, exists := seenTags[tag]; exists {
			return fmt.Errorf("PVE tag is duplicated")
		}
		seenTags[tag] = struct{}{}
	}
	return ValidatePVEProvisionNICs(request.NICs)
}

// ValidatePVEProvisionNICs checks the complete NIC set before provisioning or migrating to PVE.
func ValidatePVEProvisionNICs(nics []PVEProvisionNIC) error {
	if len(nics) == 0 || len(nics) > 8 {
		return fmt.Errorf("PVE NIC set is invalid")
	}
	seenMAC := make(map[string]struct{}, len(nics))
	seenNIC := make(map[domain.NICID]struct{}, len(nics))
	seenIndex := make(map[uint8]struct{}, len(nics))
	for _, nic := range nics {
		mac, err := net.ParseMAC(nic.MAC)
		canonicalMAC := ""
		if err == nil && len(mac) == 6 {
			canonicalMAC = net.HardwareAddr(mac).String()
		}
		rate, rateOK := nic.Rate.SymmetricAverage()
		if !rateOK || uint64(rate)%1_000 != 0 {
			return fmt.Errorf("PVE NIC %d requires a symmetric rate in whole decimal kbps", nic.DeviceIndex)
		}
		if !nodeIdentifierPattern.MatchString(string(nic.NICID)) || nic.DeviceIndex >= 8 ||
			canonicalMAC == "" || canonicalMAC != nic.MAC || !pveBridgePattern.MatchString(nic.Bridge) || !nic.Firewall ||
			nic.VLANID != nil && (*nic.VLANID == 0 || *nic.VLANID > 4094) {
			return fmt.Errorf("PVE NIC is invalid")
		}
		if _, exists := seenMAC[canonicalMAC]; exists {
			return fmt.Errorf("PVE NIC MAC is duplicated")
		}
		if _, exists := seenNIC[nic.NICID]; exists {
			return fmt.Errorf("PVE NIC identity is duplicated")
		}
		if _, exists := seenIndex[nic.DeviceIndex]; exists {
			return fmt.Errorf("PVE NIC device index is duplicated")
		}
		seenMAC[canonicalMAC] = struct{}{}
		seenNIC[nic.NICID] = struct{}{}
		seenIndex[nic.DeviceIndex] = struct{}{}
		if validateAdditionalIPv4(nic.IPv4, nic.AdditionalIPv4) != nil ||
			validateIPv4Blocks(nic.IPv4, nic.AdditionalIPv4, nic.IPv4Blocks) != nil ||
			len(nic.RoutedIPv6) != 0 || nic.IPv6 != nil && validatePVEIP(*nic.IPv6, false) != nil {
			return fmt.Errorf("PVE NIC address is invalid")
		}
	}
	return nil
}

// PVEProvisionInputDigest is recomputed independently by the Node.
func PVEProvisionInputDigest(request PVEProvisionRequest) (string, error) {
	if !nodeIdentifierPattern.MatchString(string(request.Operation.OperationID)) || request.Operation.BindingGeneration == 0 {
		return "", fmt.Errorf("Operation identity or Binding generation is invalid")
	}
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	request.InitialCredential = initialCredentialIntent(request.InitialCredential)
	if err := request.ValidateIntent(); err != nil {
		return "", err
	}
	payload, err := json.Marshal(struct {
		Method            Method                     `json:"method"`
		Target            ServerTarget               `json:"target"`
		Source            PVEProvisionSource         `json:"source"`
		Name              string                     `json:"name"`
		Description       string                     `json:"description,omitempty"`
		Tags              []string                   `json:"tags,omitempty"`
		VCPUs             uint32                     `json:"vcpus"`
		MemoryBytes       domain.Bytes               `json:"memory_bytes"`
		CPUType           string                     `json:"cpu_type,omitempty"`
		SwapBytes         domain.Bytes               `json:"swap_bytes,omitempty"`
		SystemDiskBytes   domain.Bytes               `json:"system_disk_bytes"`
		SystemDiskQoS     domain.BlockIOPolicy       `json:"system_disk_qos"`
		OnBoot            bool                       `json:"on_boot"`
		GuestAgent        bool                       `json:"guest_agent"`
		OS                domain.GuestImageContract  `json:"os"`
		Timezone          string                     `json:"timezone,omitempty"`
		Access            *domain.GuestSSHAccess     `json:"access,omitempty"`
		InitialCredential *InitialCredential         `json:"initial_credential,omitempty"`
		Hardware          *domain.QEMUHardwarePolicy `json:"hardware,omitempty"`
		NICs              []PVEProvisionNIC          `json:"nics"`
		BindingGeneration uint64                     `json:"binding_generation"`
	}{
		Method: MethodServerProvision, Target: request.Target, Source: request.Source,
		Name: request.Name, Description: request.Description, Tags: request.Tags,
		VCPUs: request.VCPUs, MemoryBytes: request.MemoryBytes, CPUType: request.CPUType, SwapBytes: request.SwapBytes,
		SystemDiskBytes: request.SystemDiskBytes, SystemDiskQoS: request.SystemDiskQoS, OnBoot: request.OnBoot,
		GuestAgent: request.GuestAgent, OS: request.OS, Timezone: request.Timezone, Access: request.Access,
		InitialCredential: request.InitialCredential,
		Hardware:          request.Hardware, NICs: request.NICs,
		BindingGeneration: request.Operation.BindingGeneration,
	})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(payload)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

// ServerReinstallInputDigest binds the destructive old target and complete
// replacement plan to one new Binding generation. InputDigest itself is
// normalized so Manager and Node compute the same value independently.
func ServerReinstallInputDigest(request ServerReinstallRequest) (string, error) {
	if !nodeIdentifierPattern.MatchString(string(request.Operation.OperationID)) ||
		request.Operation.BindingGeneration == 0 {
		return "", fmt.Errorf("Operation identity or Binding generation is invalid")
	}
	zero := "sha256:" + strings.Repeat("0", 64)
	request.Operation.InputDigest = zero
	request = request.DurableIntent()
	if request.PVE != nil {
		request.PVE.Operation.InputDigest = zero
	}
	if request.Native != nil {
		request.Native.Operation.InputDigest = zero
	}
	if request.ValidateIntent() != nil {
		return "", fmt.Errorf("Server reinstall request is invalid")
	}
	payload, err := json.Marshal(struct {
		Method  Method                 `json:"method"`
		Request ServerReinstallRequest `json:"request"`
	}{Method: MethodServerReinstall, Request: request})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(payload)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

// NativeRescueInputDigest binds the temporary objects, expiry, image contract,
// normal configuration, and exact Server incarnation to one Node operation.
func NativeRescueInputDigest(request NativeRescueRequest) (string, error) {
	if !nodeIdentifierPattern.MatchString(string(request.Operation.OperationID)) ||
		request.Operation.BindingGeneration == 0 {
		return "", fmt.Errorf("Operation identity or Binding generation is invalid")
	}
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	request = request.DurableIntent()
	if request.ValidateIntent() != nil {
		return "", fmt.Errorf("Native rescue request is invalid")
	}
	payload, err := json.Marshal(struct {
		Method  Method              `json:"method"`
		Request NativeRescueRequest `json:"request"`
	}{Method: MethodServerRescue, Request: request})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(payload)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

// PVEMigrateInputDigest binds both Binding generations, topology identities,
// configuration revision, storage mapping, and explicit downtime mode.
func PVEMigrateInputDigest(request PVEMigrateRequest) (string, error) {
	if !nodeIdentifierPattern.MatchString(string(request.Operation.OperationID)) ||
		request.Operation.BindingGeneration == 0 {
		return "", fmt.Errorf("Operation identity or Binding generation is invalid")
	}
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	if request.Validate() != nil {
		return "", fmt.Errorf("PVE migration request is invalid")
	}
	payload, err := json.Marshal(struct {
		Method  Method            `json:"method"`
		Request PVEMigrateRequest `json:"request"`
	}{Method: MethodServerMigrate, Request: request})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(payload)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

// PVERebindInputDigest binds the accepted placement observation and both
// Binding generations to one durable Node operation.
func PVERebindInputDigest(request PVERebindRequest) (string, error) {
	if !nodeIdentifierPattern.MatchString(string(request.Operation.OperationID)) ||
		request.Operation.BindingGeneration == 0 {
		return "", fmt.Errorf("Operation identity or Binding generation is invalid")
	}
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	if request.Validate() != nil {
		return "", fmt.Errorf("PVE rebind request is invalid")
	}
	payload, err := json.Marshal(struct {
		Method  Method           `json:"method"`
		Request PVERebindRequest `json:"request"`
	}{Method: MethodServerRebind, Request: request})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(payload)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

// Validate rejects host paths, raw XML-shaped data, unknown devices, and
// mismatched Native backend identities before the Node journal is touched.
func (request NativeProvisionRequest) Validate() error {
	if err := request.Operation.Validate(); err != nil {
		return err
	}
	return request.validateFields(true)
}

// ValidateIntent accepts the secret-free form stored in durable dispatch and
// Node journal records.
func (request NativeProvisionRequest) ValidateIntent() error {
	if err := request.Operation.Validate(); err != nil {
		return err
	}
	return request.validateFields(false)
}

func (request NativeProvisionRequest) validateFields(requirePassword bool) error {
	if request.Target.Validate() != nil || request.Target.Native == nil ||
		request.Source.Location.Validate() != nil || !nativeObjectPattern.MatchString(request.Source.ObjectPath) ||
		(request.Source.Format != "qcow2" && request.Source.Format != "raw") ||
		(!request.Imported && validateNativeProvisionVolume(request.SystemVolume, request.Source, "qcow2", 1<<20, 1<<50) != nil ||
			request.Imported && (validateCrossNativeVolume(request.SystemVolume) != nil ||
				request.Source.Location != request.SystemVolume.Location ||
				request.Source.ObjectPath != request.SystemVolume.ObjectPath ||
				request.Source.Format != request.SystemVolume.Format)) ||
		validateNativeProvisionVolume(request.CloudInitVolume, request.Source, "raw", 1<<20, 16<<20) != nil ||
		request.CloudInitVolume.QoS != (domain.BlockIOPolicy{}) ||
		request.SystemVolume.VolumeID == request.CloudInitVolume.VolumeID ||
		request.SystemVolume.ObjectPath == request.CloudInitVolume.ObjectPath ||
		!pveGuestNamePattern.MatchString(request.Name) || request.VCPUs == 0 || request.VCPUs > 1024 ||
		!domain.ValidNativeMachine(request.Architecture, request.Machine) ||
		request.MemoryBytes < 16<<20 || request.MemoryBytes > 1<<50 || uint64(request.MemoryBytes)%(1<<20) != 0 ||
		!domain.ValidCPUType(request.CPUType) || request.OS.Validate() != nil ||
		!validOptionalGuestTimezone(request.Timezone) ||
		request.Access != nil && (request.OS.Family != domain.GuestOSLinux ||
			request.Access.Validate() != nil || request.Access.Username != request.OS.CredentialUser) ||
		validateInitialCredential(request.InitialCredential,
			request.OS.CredentialUser, requirePassword) != nil ||
		request.OS.Architecture != request.Architecture || !request.GuestAgent || !request.OS.GuestAgent ||
		request.Hardware.Validate() != nil ||
		len(request.BootOrder) == 0 || len(request.BootOrder) > 2 ||
		len(request.DataVolumes) > 15 || len(request.NICs) == 0 || len(request.NICs) > 8 ||
		len(request.Description) > 1024 || strings.ContainsAny(request.Description, "\x00\r") || len(request.Tags) > 32 {
		return fmt.Errorf("Native provisioning fields are invalid")
	}
	seenVolumeID := map[string]struct{}{
		request.SystemVolume.VolumeID: {}, request.CloudInitVolume.VolumeID: {},
	}
	seenObjectID := map[string]struct{}{
		request.SystemVolume.ObjectPath: {}, request.CloudInitVolume.ObjectPath: {},
	}
	for _, volume := range request.DataVolumes {
		if volume.DeviceIndex != 0 {
			if request.Imported || volume.DeviceIndex > 31 || volume.Location.Validate() != nil ||
				!nodeIdentifierPattern.MatchString(volume.VolumeID) || !nodeIdentifierPattern.MatchString(volume.OwnershipToken) ||
				!validNativeObservedObjectPath(volume.ObjectPath) || volume.Format != "qcow2" && volume.Format != "raw" ||
				volume.SizeBytes == 0 || volume.SizeBytes > 1<<50 || volume.QoS.Validate() != nil {
				return fmt.Errorf("Native reinstall data Volume is invalid")
			}
		} else if !request.Imported && validateNativeProvisionVolume(volume, request.Source, "qcow2", 1<<20, 1<<50) != nil ||
			request.Imported && (validateCrossNativeVolume(volume) != nil ||
				volume.Location != request.SystemVolume.Location) {
			return fmt.Errorf("Native data Volume is invalid")
		}
		if _, exists := seenVolumeID[volume.VolumeID]; exists {
			return fmt.Errorf("Native Volume identity is duplicated")
		}
		if _, exists := seenObjectID[volume.ObjectPath]; exists {
			return fmt.Errorf("Native Volume object is duplicated")
		}
		seenVolumeID[volume.VolumeID] = struct{}{}
		seenObjectID[volume.ObjectPath] = struct{}{}
	}
	for index, device := range request.BootOrder {
		if device != domain.NativeBootSystemDisk && device != domain.NativeBootMedia {
			return fmt.Errorf("Native boot device is invalid")
		}
		if index > 0 && request.BootOrder[index-1] == device {
			return fmt.Errorf("Native boot device is duplicated")
		}
	}
	if !slices.Contains(request.BootOrder, domain.NativeBootSystemDisk) {
		return fmt.Errorf("Native boot order omits the system disk")
	}
	seenTags := make(map[string]struct{}, len(request.Tags))
	for _, tag := range request.Tags {
		if !pveTagPattern.MatchString(tag) {
			return fmt.Errorf("Native tag is invalid")
		}
		if _, exists := seenTags[tag]; exists {
			return fmt.Errorf("Native tag is duplicated")
		}
		seenTags[tag] = struct{}{}
	}
	return validateNativeProvisionNICs(request.NICs)
}

func validateNativeProvisionNICs(nics []NativeProvisionNIC) error {
	if len(nics) == 0 || len(nics) > 8 {
		return fmt.Errorf("Native NIC set is invalid")
	}
	seenMAC := make(map[string]struct{}, len(nics))
	seenNIC := make(map[domain.NICID]struct{}, len(nics))
	seenIndex := make(map[uint8]struct{}, len(nics))
	for _, nic := range nics {
		mac, err := net.ParseMAC(nic.MAC)
		canonicalMAC := ""
		if err == nil && len(mac) == 6 {
			canonicalMAC = net.HardwareAddr(mac).String()
		}
		if !nodeIdentifierPattern.MatchString(string(nic.NICID)) || nic.DeviceIndex >= 8 ||
			canonicalMAC == "" || canonicalMAC != nic.MAC || !pveBridgePattern.MatchString(nic.Bridge) ||
			nic.VLANID != nil && (*nic.VLANID == 0 || *nic.VLANID > 4094) ||
			nic.Rate.Validate() != nil {
			return fmt.Errorf("Native NIC is invalid")
		}
		if _, exists := seenMAC[canonicalMAC]; exists {
			return fmt.Errorf("Native NIC MAC is duplicated")
		}
		if _, exists := seenNIC[nic.NICID]; exists {
			return fmt.Errorf("Native NIC identity is duplicated")
		}
		if _, exists := seenIndex[nic.DeviceIndex]; exists {
			return fmt.Errorf("Native NIC device index is duplicated")
		}
		seenMAC[canonicalMAC] = struct{}{}
		seenNIC[nic.NICID] = struct{}{}
		seenIndex[nic.DeviceIndex] = struct{}{}
		if validateAdditionalIPv4(nic.IPv4, nic.AdditionalIPv4) != nil ||
			validateIPv4Blocks(nic.IPv4, nic.AdditionalIPv4, nic.IPv4Blocks) != nil ||
			!validNICIPv6(nic.IPv6, nic.RoutedIPv6) {
			return fmt.Errorf("Native NIC address is invalid")
		}
	}
	return nil
}

// CanonicalConfig produces the complete Native desired state represented by
// this provision contract. The exact machine ABI was selected from a pinned
// Host capability fact and is revalidated by the Node before definition.
func (request NativeProvisionRequest) CanonicalConfig() (domain.NativeConfig, error) {
	request = request.DurableIntent()
	if request.validateFields(false) != nil {
		return domain.NativeConfig{}, fmt.Errorf("Native provisioning fields are invalid")
	}
	canonical := domain.NativeManagement{Level: domain.NativeManagementCanonical}
	disk := request.Hardware.SystemDisk
	cloudInitBus, cloudInitTarget, ok := domain.NativeCloudInitDiskTarget(
		request.Architecture, disk.Bus, len(request.DataVolumes))
	if !ok {
		return domain.NativeConfig{}, fmt.Errorf("Native cloud-init disk target is invalid")
	}
	disks := make([]domain.NativeDiskAttachment, 0, len(request.DataVolumes)+2)
	systemTarget, ok := domain.NativeDiskTarget(disk.Bus, 0)
	if !ok {
		return domain.NativeConfig{}, fmt.Errorf("Native system disk target is invalid")
	}
	disks = append(disks, domain.NativeDiskAttachment{
		VolumeID: request.SystemVolume.VolumeID, Role: "system", DeviceIndex: 0,
		Serial: request.SystemVolume.VolumeID,
		Format: request.SystemVolume.Format, Bus: disk.Bus, Target: systemTarget,
		Cache: disk.Cache, IO: disk.IO, Discard: disk.Discard, SSD: disk.SSD, IOThread: disk.IOThread,
		QoS: request.SystemVolume.QoS, Management: canonical,
	})
	for index, volume := range request.DataVolumes {
		target, ok := domain.NativeDiskTarget(disk.Bus, volume.DataIndex(index))
		if !ok {
			return domain.NativeConfig{}, fmt.Errorf("Native data disk target is invalid")
		}
		disks = append(disks, domain.NativeDiskAttachment{
			VolumeID: volume.VolumeID, Role: "data", DeviceIndex: volume.DataIndex(index),
			Serial: volume.VolumeID,
			Format: volume.Format, Bus: disk.Bus, Target: target,
			Cache: disk.Cache, IO: disk.IO, Discard: disk.Discard, SSD: disk.SSD, IOThread: disk.IOThread,
			QoS: volume.QoS, Management: canonical,
		})
	}
	disks = append(disks, domain.NativeDiskAttachment{
		VolumeID: request.CloudInitVolume.VolumeID, Role: "cloud_init", DeviceIndex: 32,
		Serial: request.CloudInitVolume.VolumeID,
		Format: request.CloudInitVolume.Format, Bus: cloudInitBus, Target: cloudInitTarget,
		Cache: disk.Cache, IO: disk.IO,
		ReadOnly: true, Management: canonical,
	})
	nics := make([]domain.NativeNICAttachment, len(request.NICs))
	for index, nic := range request.NICs {
		nics[index] = domain.NativeNICAttachment{
			NICID: nic.NICID, DeviceIndex: nic.DeviceIndex, MAC: nic.MAC, Bridge: nic.Bridge,
			VLANID: nic.VLANID, Model: "virtio", Target: domain.NativeNICTarget(nic.NICID),
			Rate:       nic.Rate,
			Management: canonical,
		}
	}
	slices.SortFunc(nics, func(left, right domain.NativeNICAttachment) int {
		return int(left.DeviceIndex) - int(right.DeviceIndex)
	})
	tags := slices.Clone(request.Tags)
	slices.Sort(tags)
	config := domain.NativeConfig{
		SchemaVersion: 1, Name: request.Name, Description: request.Description, Tags: tags, OnBoot: request.OnBoot,
		Machine: domain.NativeMachineABI{Architecture: request.Architecture, Machine: request.Machine, Management: canonical},
		CPU:     nativeProvisionCPU(request, canonical),
		Resources: domain.NativeResourceEnvelope{VCPUs: request.VCPUs, VCPUsMaximum: request.VCPUs,
			MemoryBytes: request.MemoryBytes, MemoryMaximumBytes: request.MemoryBytes, Management: canonical},
		Firmware: domain.NativeFirmwarePolicy{Type: request.OS.Firmware.Type,
			SecureBoot: request.OS.Firmware.SecureBoot, NVRAM: request.OS.Firmware.Type == "uefi",
			TPMModel: request.OS.Firmware.TPMModel, TPMVersion: request.OS.Firmware.TPMVersion,
			Management: canonical},
		Boot:       domain.NativeBootPolicy{Order: slices.Clone(request.BootOrder), Management: canonical},
		Balloon:    nativeProvisionBalloon(request, canonical),
		GuestAgent: domain.NativeGuestAgentPolicy{Enabled: request.GuestAgent, Management: canonical},
		OSInit: domain.NativeOSInitPolicy{Kind: request.OS.Initialization.Kind,
			DataSource: request.OS.Initialization.DataSource, Management: canonical},
		HyperV: domain.NativeHyperVPolicy{Enabled: len(request.OS.HyperVFeatures) != 0,
			Features: slices.Clone(request.OS.HyperVFeatures), Management: canonical},
		Controllers: nativeProvisionControllers(disk),
		Console:     domain.NativeConsolePolicy{Protocol: "vnc", Access: "panel_proxy", Video: "virtio", Management: canonical},
		Security:    domain.NativeSecurityPolicy{Isolation: "svirt_required", NICPolicy: "effective_nic_policy", Management: canonical},
		Disks:       disks, NICs: nics,
	}
	if err := config.Validate(); err != nil {
		return domain.NativeConfig{}, err
	}
	return config, nil
}

func nativeProvisionControllers(disk domain.QEMUDiskPolicy) []domain.NativeController {
	if disk.Bus != "scsi" {
		return nil
	}
	controller := domain.NativeController{Type: "scsi", Index: 0, Model: "virtio-scsi",
		Management: domain.NativeManagement{Level: domain.NativeManagementCanonical}}
	if disk.IOThread {
		controller.IOThread = 1
	}
	return []domain.NativeController{controller}
}

func nativeProvisionBalloon(request NativeProvisionRequest, management domain.NativeManagement) domain.NativeBalloonPolicy {
	if !request.Hardware.Balloon {
		return domain.NativeBalloonPolicy{TargetingPolicy: "disabled", Management: management}
	}
	return domain.NativeBalloonPolicy{Enabled: true, MinimumBytes: request.MemoryBytes,
		TargetingPolicy: "fixed_minimum", Management: management}
}

func nativeProvisionCPU(request NativeProvisionRequest, management domain.NativeManagement) domain.NativeCPUProfile {
	profile := domain.NativeCPUProfile{Mode: "custom", Model: request.CPUType, Management: management}
	switch request.CPUType {
	case "host":
		profile.Mode, profile.Model = "host-passthrough", ""
	case "max":
		profile.Mode, profile.Model = "maximum", ""
	case domain.CPUTypePortableV2AES:
		profile.Features = domain.PortableV2AESCPUFeatures()
	}
	return profile
}

func validateNativeProvisionVolume(volume NativeProvisionVolume, source NativeProvisionSource,
	format string, minimum, maximum domain.Bytes) error {
	if !nodeIdentifierPattern.MatchString(volume.VolumeID) ||
		!nativeObjectPattern.MatchString(volume.ObjectPath) ||
		!nodeIdentifierPattern.MatchString(volume.OwnershipToken) ||
		volume.Location != source.Location || volume.Format != format ||
		volume.SizeBytes < minimum || volume.SizeBytes > maximum ||
		uint64(volume.SizeBytes)%(1<<20) != 0 || volume.QoS.Validate() != nil {
		return fmt.Errorf("Native provision Volume is invalid")
	}
	return nil
}

// NativeProvisionInputDigest is recomputed independently by the Node.
func NativeProvisionInputDigest(request NativeProvisionRequest) (string, error) {
	if !nodeIdentifierPattern.MatchString(string(request.Operation.OperationID)) || request.Operation.BindingGeneration == 0 {
		return "", fmt.Errorf("Operation identity or Binding generation is invalid")
	}
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	request = request.DurableIntent()
	if err := request.ValidateIntent(); err != nil {
		return "", err
	}
	payload, err := json.Marshal(struct {
		Method            Method                    `json:"method"`
		Target            ServerTarget              `json:"target"`
		Source            NativeProvisionSource     `json:"source"`
		SystemVolume      NativeProvisionVolume     `json:"system_volume"`
		DataVolumes       []NativeProvisionVolume   `json:"data_volumes,omitempty"`
		CloudInitVolume   NativeProvisionVolume     `json:"cloud_init_volume"`
		Name              string                    `json:"name"`
		Description       string                    `json:"description,omitempty"`
		Tags              []string                  `json:"tags,omitempty"`
		Architecture      string                    `json:"architecture"`
		Machine           string                    `json:"machine"`
		VCPUs             uint32                    `json:"vcpus"`
		MemoryBytes       domain.Bytes              `json:"memory_bytes"`
		CPUType           string                    `json:"cpu_type"`
		OS                domain.GuestImageContract `json:"os"`
		Timezone          string                    `json:"timezone,omitempty"`
		Access            *domain.GuestSSHAccess    `json:"access,omitempty"`
		InitialCredential *InitialCredential        `json:"initial_credential,omitempty"`
		BootOrder         []domain.NativeBootDevice `json:"boot_order"`
		OnBoot            bool                      `json:"on_boot"`
		GuestAgent        bool                      `json:"guest_agent"`
		Hardware          domain.QEMUHardwarePolicy `json:"hardware"`
		NICs              []NativeProvisionNIC      `json:"nics"`
		BindingGeneration uint64                    `json:"binding_generation"`
		Imported          bool                      `json:"imported,omitempty"`
	}{
		Method: MethodServerProvision, Target: request.Target, Source: request.Source,
		SystemVolume: request.SystemVolume, DataVolumes: request.DataVolumes,
		Name: request.Name, Description: request.Description,
		CloudInitVolume: request.CloudInitVolume,
		Tags:            request.Tags, Architecture: request.Architecture, Machine: request.Machine,
		VCPUs: request.VCPUs, MemoryBytes: request.MemoryBytes,
		CPUType: request.CPUType,
		OS:      request.OS, Timezone: request.Timezone, Access: request.Access,
		InitialCredential: request.InitialCredential,
		BootOrder:         request.BootOrder, OnBoot: request.OnBoot,
		GuestAgent: request.GuestAgent, Hardware: request.Hardware, NICs: request.NICs,
		BindingGeneration: request.Operation.BindingGeneration, Imported: request.Imported,
	})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(payload)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

// Validate checks the exact backend identities and configuration revision.
func (result NativeProvisionResult) Validate() error {
	if validateNativeUUIDAndDigest(result.DomainUUID, result.ConfigurationDigest, result.SystemVolume.ObjectPath) != nil ||
		result.SystemVolume.Validate() != nil || result.CloudInitVolume.Validate() != nil ||
		result.CloudInitVolume.ObjectPath == result.SystemVolume.ObjectPath || len(result.DataVolumes) > 15 ||
		result.Configuration.Validate() != nil {
		return fmt.Errorf("Native provision result is invalid")
	}
	seen := map[string]struct{}{result.SystemVolume.ObjectPath: {}, result.CloudInitVolume.ObjectPath: {}}
	for _, volume := range result.DataVolumes {
		if volume.Validate() != nil {
			return fmt.Errorf("Native provision result is invalid")
		}
		if _, exists := seen[volume.ObjectPath]; exists {
			return fmt.Errorf("Native provision result is invalid")
		}
		seen[volume.ObjectPath] = struct{}{}
	}
	return nil
}

func (request NativeConfigurationGetRequest) Validate() error {
	if request.Target.Validate() != nil || request.Target.Native == nil || request.BindingGeneration == 0 ||
		request.Expected.Validate() != nil || !digestPattern.MatchString(request.ExpectedProviderDigest) {
		return fmt.Errorf("Native configuration read target is invalid")
	}
	return nil
}

func (snapshot NativeConfigurationSnapshot) Validate() error {
	if snapshot.Current.Validate() != nil ||
		!digestPattern.MatchString(snapshot.ConfigurationDigest) || snapshot.CapturedAt.IsZero() {
		return fmt.Errorf("Native configuration snapshot is invalid")
	}
	return nil
}

func (request NativeConfigureRequest) Validate() error {
	if request.Operation.Validate() != nil || request.Target.Validate() != nil || request.Target.Native == nil ||
		!digestPattern.MatchString(request.ExpectedConfigDigest) ||
		!digestPattern.MatchString(request.ExpectedProviderDigest) || !digestPattern.MatchString(request.PlanDigest) ||
		request.Current.Validate() != nil || request.Desired.Validate() != nil {
		return fmt.Errorf("Native configuration request is invalid")
	}
	digest, err := request.Current.Digest()
	if err != nil || digest != request.ExpectedConfigDigest || request.Desired.ValidateChangeFrom(request.Current) != nil {
		return fmt.Errorf("Native current configuration digest differs")
	}
	return nil
}

func (result NativeConfigureResult) Validate() error {
	if !digestPattern.MatchString(result.ConfigurationDigest) {
		return fmt.Errorf("Native configuration result is invalid")
	}
	return nil
}

func (request NativeNormalizationRequest) Validate() error {
	if request.Operation.Validate() != nil || request.Target.Validate() != nil || request.Target.Native == nil ||
		request.HostID <= 0 || request.PlanID == "" || request.BaseRevisionID == "" ||
		!digestPattern.MatchString(request.PlanDigest) ||
		!digestPattern.MatchString(request.ExpectedConfigDigest) ||
		!digestPattern.MatchString(request.ExpectedProviderDigest) ||
		!digestPattern.MatchString(request.HostCapabilityDigest) || request.Before.Validate() != nil ||
		request.After.Validate() != nil || len(request.Changes) == 0 || len(request.Changes) > 96 ||
		len(request.Volumes) > 32 {
		return fmt.Errorf("Native normalization request is invalid")
	}
	for index, volume := range request.Volumes {
		if volume.Validate() != nil || index > 0 &&
			request.Volumes[index-1].Manifest.VolumeID >= volume.Manifest.VolumeID {
			return fmt.Errorf("Native normalization Volume targets are invalid")
		}
	}
	hasNICSecurity := request.Mode == domain.NativeNormalizationTakeover && request.Before.HasVirtFusionPolicies() || slices.ContainsFunc(request.Changes, func(change domain.NativeNormalizationChange) bool {
		return change.Converter == domain.NativeNormalizeNICSecurity
	})
	if hasNICSecurity != (request.NICPolicy != nil) || request.NICPolicy != nil &&
		(request.NICPolicy.Validate() != nil || request.NICPolicy.HostID != request.HostID ||
			!normalizationNICPoliciesMatch(request)) {
		return fmt.Errorf("Native normalization NIC policy is invalid")
	}
	beforeDigest, err := request.Before.Digest()
	if err != nil || beforeDigest != request.ExpectedConfigDigest {
		return fmt.Errorf("Native normalization base configuration differs")
	}
	plan := request.normalizationPlan()
	digest, err := plan.PlanDigest()
	if err != nil || digest != request.PlanDigest {
		return fmt.Errorf("Native normalization converter contract is invalid")
	}
	return nil
}

func normalizationNICPoliciesMatch(request NativeNormalizationRequest) bool {
	if request.NICPolicy == nil {
		return false
	}
	if request.Mode == domain.NativeNormalizationTakeover {
		for _, nic := range request.Before.NICs {
			if nic.VirtFusionPolicyDigest != "" && !slices.ContainsFunc(request.NICPolicy.Policies, func(input domain.NICPolicyInput) bool {
				return input.NICID == nic.NICID && input.MAC == nic.MAC && input.Target == domain.NativeNICTarget(nic.NICID) && input.Security.EvidenceDigest == nic.VirtFusionPolicyDigest
			}) {
				return false
			}
		}
	}
	for _, change := range request.Changes {
		if change.Converter != domain.NativeNormalizeNICSecurity {
			continue
		}
		evidenceIndex := slices.IndexFunc(change.Evidence, func(evidence domain.NativeNormalizationEvidence) bool {
			return evidence.Kind == domain.NativeEvidenceNICSecurity && evidence.Subject == change.Subject
		})
		beforeIndex := slices.IndexFunc(request.Before.NICs, func(nic domain.NativeNICAttachment) bool {
			return string(nic.NICID) == change.Subject
		})
		policyIndex := slices.IndexFunc(request.NICPolicy.Policies, func(policy domain.NICPolicyInput) bool {
			return string(policy.NICID) == change.Subject
		})
		if evidenceIndex < 0 || beforeIndex < 0 || policyIndex < 0 ||
			request.Before.NICs[beforeIndex].Target != request.NICPolicy.Policies[policyIndex].Target ||
			request.Before.NICs[beforeIndex].MAC != request.NICPolicy.Policies[policyIndex].MAC ||
			change.Evidence[evidenceIndex].Digest !=
				request.NICPolicy.Policies[policyIndex].Security.EvidenceDigest {
			return false
		}
	}
	return true
}

func (request NativeNormalizationRequest) normalizationPlan() domain.NativeNormalizationPlan {
	return domain.NativeNormalizationPlan{
		ServerID: request.Target.ServerID, HostID: request.HostID,
		BindingGeneration: request.Operation.BindingGeneration,
		BaseRevisionID:    request.BaseRevisionID, BaseConfigDigest: request.ExpectedConfigDigest,
		BaseProviderDigest:   request.ExpectedProviderDigest,
		HostCapabilityDigest: request.HostCapabilityDigest,
		Mode:                 request.Mode,
		Before:               request.Before, After: request.After, Changes: request.Changes,
		Volumes:          normalizationVolumeManifests(request.Volumes),
		RequiredDowntime: request.RequiredDowntime, Validation: request.Validation,
		MeterBoundary: request.MeterBoundary,
		Rollback:      request.Rollback,
	}
}

func normalizationVolumeManifests(targets []NativeNormalizationVolumeTarget) []domain.NativeNormalizationVolume {
	if targets == nil {
		return nil
	}
	volumes := make([]domain.NativeNormalizationVolume, len(targets))
	for index := range targets {
		volumes[index] = targets[index].Manifest
	}
	return volumes
}

// ProviderExpected returns the typed post-write Provider fact while excluding
// metadata-only normalization changes.
func (request NativeNormalizationRequest) ProviderExpected() (domain.NativeConfig, error) {
	if request.Validate() != nil {
		return domain.NativeConfig{}, fmt.Errorf("Native normalization request is invalid")
	}
	return request.normalizationPlan().ProviderExpected()
}

func (result NativeNormalizationResult) Validate() error {
	if result.PlanID == "" || !digestPattern.MatchString(result.PlanDigest) ||
		!digestPattern.MatchString(result.ConfigurationDigest) ||
		result.ProviderArtifactSetDigest != "" &&
			!digestPattern.MatchString(result.ProviderArtifactSetDigest) || len(result.Volumes) > 32 {
		return fmt.Errorf("Native normalization result is invalid")
	}
	for index, volume := range result.Volumes {
		if volume.Validate() != nil || index > 0 && result.Volumes[index-1].VolumeID >= volume.VolumeID {
			return fmt.Errorf("Native normalization result Volumes are invalid")
		}
	}
	return nil
}

// Matches binds one terminal Node result to the exact conversion request.
// Provider-backed converters must produce a new definition digest; the
// console proxy converter is Manager metadata and leaves it unchanged.
func (result NativeNormalizationResult) Matches(request NativeNormalizationRequest) bool {
	if request.Validate() != nil || result.Validate() != nil ||
		result.PlanID != request.PlanID || result.PlanDigest != request.PlanDigest ||
		len(result.Volumes) != len(request.Volumes) ||
		(request.After.Unknown != nil) != (result.ProviderArtifactSetDigest != "") {
		return false
	}
	providerChanged := false
	for _, change := range request.Changes {
		if change.Converter != domain.NativeNormalizeConsoleProxy &&
			change.Converter != domain.NativeTakeoverConfiguration {
			providerChanged = true
			break
		}
	}
	if providerChanged == (result.ConfigurationDigest == request.ExpectedProviderDigest) {
		return false
	}
	for index, target := range request.Volumes {
		fact := result.Volumes[index]
		manifest := target.Manifest
		if fact.VolumeID != manifest.VolumeID || fact.LocationID != manifest.LocationID ||
			fact.ObjectPath != manifest.TargetObjectPath || fact.Format != manifest.TargetFormat ||
			fact.VirtualBytes != manifest.VirtualBytes || fact.BackingState != domain.VolumeBackingNone ||
			len(fact.BackingChain) != 0 || len(fact.Bitmaps) != 0 {
			return false
		}
	}
	return true
}

// CommittedConfig combines the immutable typed plan with the exact protected
// Provider artifact identity produced by the write. XML remains outside this
// protocol message and is fetched through the dedicated encrypted boundary.
func (result NativeNormalizationResult) CommittedConfig(
	request NativeNormalizationRequest) (domain.NativeConfig, error) {
	if !result.Matches(request) {
		return domain.NativeConfig{}, fmt.Errorf("Native normalization result differs")
	}
	config := request.After
	return result.withProviderArtifact(config)
}

// ProviderExpected returns the post-write Provider projection. Manager-only
// metadata conversions remain absent while the protected artifact identity is
// still refreshed to the exact post-write document.
func (result NativeNormalizationResult) ProviderExpected(
	request NativeNormalizationRequest) (domain.NativeConfig, error) {
	if !result.Matches(request) {
		return domain.NativeConfig{}, fmt.Errorf("Native normalization result differs")
	}
	config, err := request.ProviderExpected()
	if err != nil {
		return domain.NativeConfig{}, err
	}
	return result.withProviderArtifact(config)
}

func (result NativeNormalizationResult) withProviderArtifact(
	config domain.NativeConfig) (domain.NativeConfig, error) {
	if config.Unknown != nil {
		unknown := *config.Unknown
		unknown.ArtifactSetDigest = result.ProviderArtifactSetDigest
		config.Unknown = &unknown
	}
	if config.Validate() != nil {
		return domain.NativeConfig{}, fmt.Errorf("Native normalization committed configuration is invalid")
	}
	return config, nil
}

// Validate fixes one current system/data Volume and a strictly larger capacity.
func (request ServerVolumeGrowRequest) Validate() error {
	if request.Operation.Validate() != nil || request.Target.Validate() != nil ||
		!nodeIdentifierPattern.MatchString(request.VolumeID) ||
		(request.Role != "system" && request.Role != "data") ||
		(request.Role == "system") != (request.DeviceIndex == 0) || request.DeviceIndex > 31 ||
		request.CurrentSize < 1<<20 ||
		request.RequestedSize <= request.CurrentSize || request.RequestedSize > 1<<50 ||
		uint64(request.CurrentSize)%(1<<20) != 0 || uint64(request.RequestedSize)%(1<<20) != 0 {
		return fmt.Errorf("Server Volume growth request is invalid")
	}
	if request.Target.PVE != nil {
		if request.Storage.Validate() != nil || request.Storage.PoolID == "" ||
			!pveStoragePattern.MatchString(request.PVEStorage) ||
			!validPVEVolumeID(request.ObjectID, request.PVEStorage) || request.NativeLocation != nil {
			return fmt.Errorf("PVE Volume growth target is invalid")
		}
		return nil
	}
	if request.Storage.Validate() != nil || request.Storage.LocationID == "" || request.PVEStorage != "" ||
		request.NativeLocation == nil || request.NativeLocation.Validate() != nil ||
		request.NativeLocation.LocationID != request.Storage.LocationID ||
		!validNativeObservedObjectPath(request.ObjectID) {
		return fmt.Errorf("Native Volume growth target is invalid")
	}
	return nil
}

// Validate checks the exact verified resize readback.
func (result ServerVolumeGrowResult) Validate() error {
	if !nodeIdentifierPattern.MatchString(result.VolumeID) || result.ObjectID == "" || len(result.ObjectID) > 512 ||
		strings.TrimSpace(result.ObjectID) != result.ObjectID || strings.ContainsAny(result.ObjectID, "\x00\r\n") ||
		result.SizeBytes < 1<<20 || result.SizeBytes > 1<<50 || uint64(result.SizeBytes)%(1<<20) != 0 ||
		!digestPattern.MatchString(result.ConfigurationDigest) && !pveConfigDigestPattern.MatchString(result.ConfigurationDigest) {
		return fmt.Errorf("Server Volume growth result is invalid")
	}
	if result.NativeObject != nil && (result.NativeObject.Validate() != nil ||
		result.NativeObject.VolumeID != result.VolumeID || result.NativeObject.ObjectPath != result.ObjectID ||
		result.NativeObject.VirtualBytes != result.SizeBytes) {
		return fmt.Errorf("Native Server Volume growth result is invalid")
	}
	return nil
}

// Validate rejects raw paths, invalid state transitions and cross-Provider
// storage facts before a runtime Volume change reaches a Driver.
func (request ServerVolumeChangeRequest) Validate() error {
	if request.Operation.Validate() != nil || request.Target.Validate() != nil ||
		!nodeIdentifierPattern.MatchString(request.VolumeID) || request.DeviceIndex == 0 || request.DeviceIndex > 31 ||
		request.SizeBytes < 1<<20 || request.SizeBytes > 1<<50 || uint64(request.SizeBytes)%(1<<20) != 0 {
		return fmt.Errorf("Server Volume change request is invalid")
	}
	switch request.Change {
	case domain.VolumeCreateAttach:
		if request.DeleteMode != "" {
			return fmt.Errorf("Volume delete mode is only valid for deletion")
		}
	case domain.VolumeAttach, domain.VolumeDetach, domain.VolumeDelete:
		if request.ObjectID == "" {
			return fmt.Errorf("existing Server Volume object is absent")
		}
		if request.Change == domain.VolumeDelete {
			if request.DeleteMode.Validate() != nil {
				return fmt.Errorf("Server Volume delete mode is invalid")
			}
		} else if request.DeleteMode != "" {
			return fmt.Errorf("Volume delete mode is only valid for deletion")
		}
	default:
		return fmt.Errorf("Server Volume change is invalid")
	}
	if request.Target.PVE != nil {
		if request.Storage.Validate() != nil || request.Storage.PoolID == "" ||
			!pveStoragePattern.MatchString(request.PVEStorage) || request.NativeLocation != nil ||
			request.NativeAttachment != nil || request.ExpectedProviderDigest != "" ||
			request.Format != "pve_managed" ||
			request.Change == domain.VolumeCreateAttach && request.ObjectID != "" ||
			request.Change != domain.VolumeCreateAttach && !validPVEVolumeID(request.ObjectID, request.PVEStorage) ||
			request.Change == domain.VolumeDelete && request.DeleteMode != domain.VolumeDeleteLogical {
			return fmt.Errorf("PVE Volume target is invalid")
		}
		return nil
	}
	if request.Storage.Validate() != nil || request.Storage.LocationID == "" || request.PVEStorage != "" ||
		request.NativeLocation == nil || request.NativeLocation.Validate() != nil ||
		request.NativeLocation.LocationID != request.Storage.LocationID ||
		request.Format != "qcow2" && request.Format != "raw" ||
		!digestPattern.MatchString(request.ExpectedProviderDigest) ||
		!validNativeObservedObjectPath(request.ObjectID) ||
		request.Change == domain.VolumeCreateAttach && !nativeObjectPattern.MatchString(request.ObjectID) {
		return fmt.Errorf("Native Volume target is invalid")
	}
	if request.Change == domain.VolumeDelete {
		if request.NativeAttachment != nil {
			return fmt.Errorf("deleted Native Volume cannot carry an attachment")
		}
		return nil
	}
	if request.NativeAttachment == nil || request.NativeAttachment.Validate() != nil ||
		request.NativeAttachment.VolumeID != request.VolumeID || request.NativeAttachment.Role != "data" ||
		request.NativeAttachment.DeviceIndex != request.DeviceIndex ||
		request.Change == domain.VolumeCreateAttach && request.NativeAttachment.Serial != request.VolumeID ||
		request.NativeAttachment.Format != request.Format || request.NativeAttachment.ReadOnly {
		return fmt.Errorf("Native Volume attachment is invalid")
	}
	return nil
}

// Validate checks a complete runtime Volume postcondition.
func (result ServerVolumeChangeResult) Validate() error {
	if !nodeIdentifierPattern.MatchString(result.VolumeID) || result.DeviceIndex == 0 || result.DeviceIndex > 31 ||
		result.SizeBytes < 1<<20 || result.SizeBytes > 1<<50 || uint64(result.SizeBytes)%(1<<20) != 0 ||
		!digestPattern.MatchString(result.ConfigurationDigest) && !pveConfigDigestPattern.MatchString(result.ConfigurationDigest) {
		return fmt.Errorf("Server Volume change result is invalid")
	}
	switch result.Change {
	case domain.VolumeCreateAttach, domain.VolumeAttach:
		if result.ObjectID == "" || !result.Attached || result.Deleted {
			return fmt.Errorf("Server Volume attach result is invalid")
		}
	case domain.VolumeDetach:
		if result.ObjectID == "" || result.Attached || result.Deleted {
			return fmt.Errorf("Server Volume detach result is invalid")
		}
	case domain.VolumeDelete:
		if result.ObjectID != "" || result.NativeObject != nil || result.Attached || !result.Deleted {
			return fmt.Errorf("Server Volume delete result is invalid")
		}
	default:
		return fmt.Errorf("Server Volume change result is invalid")
	}
	if result.NativeObject != nil && (result.NativeObject.Validate() != nil ||
		result.NativeObject.VolumeID != result.VolumeID || result.NativeObject.ObjectPath != result.ObjectID ||
		result.NativeObject.VirtualBytes != result.SizeBytes) {
		return fmt.Errorf("Native Server Volume result is invalid")
	}
	if result.NativeAttachment != nil && (result.NativeAttachment.Validate() != nil ||
		result.NativeAttachment.VolumeID != result.VolumeID || result.NativeAttachment.Role != "data" ||
		result.NativeAttachment.DeviceIndex != result.DeviceIndex ||
		result.NativeAttachment.Format == "" || !result.Attached) {
		return fmt.Errorf("Native Server Volume attachment result is invalid")
	}
	return nil
}

func validPVEVolumeID(value, storage string) bool {
	return len(value) > len(storage)+1 && len(value) <= 512 && strings.HasPrefix(value, storage+":") &&
		strings.TrimSpace(value) == value && !strings.ContainsAny(value, "\x00\r\n") && !strings.Contains(value, "..")
}

// Restore keeps the current object identity even when selecting another destination.
func validPVECurrentVolumeID(value string) bool {
	storage, _, found := strings.Cut(value, ":")
	return found && pveStoragePattern.MatchString(storage) && validPVEVolumeID(value, storage)
}

func validateRuntimeNIC(nic PVEProvisionNIC) error {
	mac, err := net.ParseMAC(nic.MAC)
	canonical := ""
	if err == nil && len(mac) == 6 {
		canonical = net.HardwareAddr(mac).String()
	}
	if !nodeIdentifierPattern.MatchString(string(nic.NICID)) || nic.DeviceIndex >= 8 || canonical != nic.MAC ||
		!pveBridgePattern.MatchString(nic.Bridge) || nic.VLANID != nil && (*nic.VLANID == 0 || *nic.VLANID > 4094) ||
		nic.Rate.Validate() != nil ||
		validateAdditionalIPv4(nic.IPv4, nic.AdditionalIPv4) != nil ||
		validateIPv4Blocks(nic.IPv4, nic.AdditionalIPv4, nic.IPv4Blocks) != nil ||
		!validNICIPv6(nic.IPv6, nic.RoutedIPv6) {
		return fmt.Errorf("runtime NIC is invalid")
	}
	return nil
}

// Validate enforces one canonical before/after NIC state transition.
func (request ServerNICChangeRequest) Validate() error {
	if request.Operation.Validate() != nil || request.Target.Validate() != nil {
		return fmt.Errorf("Server NIC change target is invalid")
	}
	switch request.Change {
	case domain.NICCreate:
		if request.Before != nil || request.After == nil || validateRuntimeNIC(*request.After) != nil {
			return fmt.Errorf("Server NIC create request is invalid")
		}
	case domain.NICUpdate, domain.NICReaddress, domain.NICAddressRelease,
		domain.NICIPv4BlockRelease:
		if request.Before == nil || request.After == nil || validateRuntimeNIC(*request.Before) != nil ||
			validateRuntimeNIC(*request.After) != nil || request.Before.NICID != request.After.NICID ||
			request.Before.DeviceIndex != request.After.DeviceIndex || request.Before.MAC != request.After.MAC ||
			runtimeNICEqual(*request.Before, *request.After) ||
			request.Change == domain.NICReaddress && request.After.IPv4 == nil && request.After.IPv6 == nil {
			return fmt.Errorf("Server NIC update request is invalid")
		}
	case domain.NICDelete:
		if request.Before == nil || request.After != nil || validateRuntimeNIC(*request.Before) != nil {
			return fmt.Errorf("Server NIC delete request is invalid")
		}
	default:
		return fmt.Errorf("Server NIC change is invalid")
	}
	if request.Target.PVE != nil {
		if request.NativeBefore != nil || request.NativeAfter != nil || request.ExpectedProviderDigest != "" ||
			request.NativePolicyBefore != nil || request.NativePolicy != nil ||
			request.NativeSeed != nil {
			return fmt.Errorf("PVE NIC change cannot carry a Native policy")
		}
		for _, nic := range []*PVEProvisionNIC{request.Before, request.After} {
			if nic == nil {
				continue
			}
			if len(nic.RoutedIPv6) != 0 {
				return fmt.Errorf("PVE NIC cannot carry routed IPv6 addresses")
			}
			rate, ok := nic.Rate.SymmetricAverage()
			if !ok || uint64(rate)%1_000 != 0 {
				return fmt.Errorf("PVE NIC change rate is unsupported")
			}
		}
		if request.After != nil && !request.After.Firewall {
			return fmt.Errorf("PVE NIC anti-spoofing firewall cannot be disabled")
		}
		if request.Change == domain.NICUpdate && request.After.IPv4 == nil && request.After.IPv6 == nil {
			return fmt.Errorf("enabling PVE NIC isolation requires managed addresses")
		}
		return nil
	}
	identity := request.After
	if identity == nil {
		identity = request.Before
	}
	if !digestPattern.MatchString(request.ExpectedProviderDigest) ||
		(request.Before == nil) != (request.NativeBefore == nil) ||
		(request.After == nil) != (request.NativeAfter == nil) ||
		request.NativeBefore != nil && !nativeNICMatchesRuntime(*request.NativeBefore, *request.Before) ||
		request.NativeAfter != nil && !nativeNICMatchesRuntime(*request.NativeAfter, *request.After) {
		return fmt.Errorf("Native NIC attachment is invalid")
	}
	if request.NativeBefore != nil && request.NativeBefore.Target != domain.NativeNICTarget(request.NativeBefore.NICID) ||
		request.NativeAfter != nil && request.NativeAfter.Target != domain.NativeNICTarget(request.NativeAfter.NICID) {
		return fmt.Errorf("Native NIC target is not managed")
	}
	if (request.Change == domain.NICUpdate || request.Change == domain.NICReaddress ||
		request.Change == domain.NICAddressRelease || request.Change == domain.NICIPv4BlockRelease) &&
		(request.NativeBefore.Model != request.NativeAfter.Model ||
			request.NativeBefore.Target != request.NativeAfter.Target ||
			request.NativeBefore.Address != request.NativeAfter.Address ||
			request.NativeBefore.Management != request.NativeAfter.Management ||
			request.NativeBefore.FilterDigest != request.NativeAfter.FilterDigest) {
		return fmt.Errorf("Native NIC update changes the guest-visible device")
	}

	if request.NativePolicyBefore == nil || request.NativePolicy == nil ||
		!validNICPolicyTransition(*request.NativePolicyBefore, *request.NativePolicy, request.Change, identity.NICID) {
		return fmt.Errorf("Native NIC change policy is invalid")
	}
	if !request.Change.UpdatesGuestNetwork() {
		if request.NativeSeed != nil {
			return fmt.Errorf("Native NIC policy update cannot replace the boot seed")
		}
	} else if request.NativeSeed == nil || validateNativeNICSeedChange(*request.NativeSeed, request) != nil {
		return fmt.Errorf("Native NIC boot seed change is invalid")
	}
	beforeFound := false
	for _, policy := range request.NativePolicyBefore.Policies {
		if policy.NICID != identity.NICID {
			continue
		}
		if request.Change == domain.NICCreate ||
			policy.Generation != request.Operation.BindingGeneration ||
			policy.Target != domain.NativeNICTarget(identity.NICID) || policy.MAC != request.Before.MAC ||
			!equalUint16(policy.VLANID, request.Before.VLANID) {
			return fmt.Errorf("Native NIC rollback policy differs from the attachment")
		}
		beforeFound = true
	}
	if beforeFound != (request.Change != domain.NICCreate) {
		return fmt.Errorf("Native NIC rollback policy has the wrong attachment set")
	}
	found := false
	for _, policy := range request.NativePolicy.Policies {
		if policy.NICID != identity.NICID {
			continue
		}
		if policy.Generation != request.Operation.BindingGeneration ||
			policy.Target != domain.NativeNICTarget(identity.NICID) || policy.MAC != identity.MAC ||
			!equalUint16(policy.VLANID, identity.VLANID) {
			return fmt.Errorf("Native NIC change policy differs from the attachment")
		}
		found = true
	}
	if found != (request.Change != domain.NICDelete) {
		return fmt.Errorf("Native NIC change policy has the wrong attachment set")
	}
	return nil
}

func validateNativeNICSeedChange(seed NativeNICSeedChange, request ServerNICChangeRequest) error {
	linux := domain.GuestInitialization{Kind: "linux_cloud_init", DataSource: "nocloud"}
	windows := domain.GuestInitialization{Kind: "windows_config_drive", DataSource: "config_drive_v2"}
	if seed.Volume.Validate() != nil || seed.Volume.Role != "cloud_init" ||
		!pveGuestNamePattern.MatchString(seed.Name) || seed.Initialization != linux && seed.Initialization != windows ||
		validateRuntimeNICSet(seed.Before) != nil || validateRuntimeNICSet(seed.After) != nil {
		return fmt.Errorf("Native NIC seed fields are invalid")
	}
	before := make(map[domain.NICID]PVEProvisionNIC, len(seed.Before))
	after := make(map[domain.NICID]PVEProvisionNIC, len(seed.After))
	for _, nic := range seed.Before {
		before[nic.NICID] = nic
	}
	for _, nic := range seed.After {
		after[nic.NICID] = nic
	}
	identity := request.After
	switch request.Change {
	case domain.NICCreate:
		if len(after) != len(before)+1 {
			return fmt.Errorf("Native NIC seed create set is invalid")
		}
		created, exists := after[identity.NICID]
		if !exists || !runtimeNICEqual(created, *request.After) {
			return fmt.Errorf("Native NIC seed omits the created attachment")
		}
		delete(after, identity.NICID)
	case domain.NICReaddress:
		if len(before) != len(after) {
			return fmt.Errorf("Native NIC seed readdress set is invalid")
		}
		current, beforeExists := before[identity.NICID]
		desired, afterExists := after[identity.NICID]
		if !beforeExists || !afterExists || !runtimeNICEqual(current, *request.Before) ||
			!runtimeNICEqual(desired, *request.After) || runtimeNICEqual(current, desired) {
			return fmt.Errorf("Native NIC seed omits the replacement address")
		}
		delete(before, identity.NICID)
		delete(after, identity.NICID)
	default:
		return fmt.Errorf("Native NIC seed transition is invalid")
	}
	for id, current := range before {
		desired, exists := after[id]
		if !exists || !runtimeNICEqual(current, desired) {
			return fmt.Errorf("Native NIC seed changes an unrelated attachment")
		}
	}
	return nil
}

func validateRuntimeNICSet(nics []PVEProvisionNIC) error {
	if len(nics) == 0 || len(nics) > 8 {
		return fmt.Errorf("runtime NIC set is invalid")
	}
	seenID := make(map[domain.NICID]struct{}, len(nics))
	seenMAC := make(map[string]struct{}, len(nics))
	last := -1
	for _, nic := range nics {
		if validateRuntimeNIC(nic) != nil || int(nic.DeviceIndex) <= last {
			return fmt.Errorf("runtime NIC set is invalid")
		}
		if _, exists := seenID[nic.NICID]; exists {
			return fmt.Errorf("runtime NIC identity is duplicated")
		}
		if _, exists := seenMAC[nic.MAC]; exists {
			return fmt.Errorf("runtime NIC MAC is duplicated")
		}
		seenID[nic.NICID], seenMAC[nic.MAC] = struct{}{}, struct{}{}
		last = int(nic.DeviceIndex)
	}
	return nil
}

func nativeNICMatchesRuntime(attachment domain.NativeNICAttachment, runtime PVEProvisionNIC) bool {
	return attachment.Validate() == nil && attachment.NICID == runtime.NICID &&
		attachment.DeviceIndex == runtime.DeviceIndex && attachment.MAC == runtime.MAC &&
		attachment.Bridge == runtime.Bridge && equalUint16(attachment.VLANID, runtime.VLANID) &&
		attachment.Rate == runtime.Rate
}

func runtimeNICEqual(left, right PVEProvisionNIC) bool {
	return left.NICID == right.NICID && left.DeviceIndex == right.DeviceIndex && left.MAC == right.MAC &&
		left.Bridge == right.Bridge && equalUint16(left.VLANID, right.VLANID) && left.Firewall == right.Firewall &&
		left.Rate == right.Rate && equalIPConfig(left.IPv4, right.IPv4) &&
		slices.Equal(left.AdditionalIPv4, right.AdditionalIPv4) &&
		equalIPv4Blocks(left.IPv4Blocks, right.IPv4Blocks) && equalIPConfig(left.IPv6, right.IPv6) &&
		slices.Equal(left.RoutedIPv6, right.RoutedIPv6)
}

func equalIPv4Blocks(left, right []IPv4Block) bool {
	return slices.EqualFunc(left, right, func(left, right IPv4Block) bool {
		return left.AllocationID == right.AllocationID && slices.Equal(left.Units, right.Units)
	})
}

func equalUint16(left, right *uint16) bool {
	return left == nil && right == nil || left != nil && right != nil && *left == *right
}

func equalIPConfig(left, right *PVEIPConfig) bool {
	return left == nil && right == nil || left != nil && right != nil && *left == *right
}

// Validate checks the exact NIC presence result.
func (result ServerNICChangeResult) Validate() error {
	if !nodeIdentifierPattern.MatchString(string(result.NICID)) ||
		!digestPattern.MatchString(result.ConfigurationDigest) && !pveConfigDigestPattern.MatchString(result.ConfigurationDigest) {
		return fmt.Errorf("Server NIC result is invalid")
	}
	if result.Change == domain.NICDelete && result.Present ||
		(result.Change == domain.NICCreate || result.Change == domain.NICUpdate ||
			result.Change == domain.NICReaddress || result.Change == domain.NICAddressRelease ||
			result.Change == domain.NICIPv4BlockRelease) && !result.Present {
		return fmt.Errorf("Server NIC result does not match the transition")
	}
	if result.Change != domain.NICCreate && result.Change != domain.NICUpdate &&
		result.Change != domain.NICReaddress && result.Change != domain.NICAddressRelease &&
		result.Change != domain.NICIPv4BlockRelease && result.Change != domain.NICDelete {
		return fmt.Errorf("Server NIC result change is invalid")
	}
	if result.NativeAttachment != nil && (result.NativeAttachment.Validate() != nil ||
		result.NativeAttachment.NICID != result.NICID || !result.Present) {
		return fmt.Errorf("Native Server NIC attachment result is invalid")
	}
	return nil
}

func (source NativeMediaSource) validate() error {
	if !nodeIdentifierPattern.MatchString(source.AssignmentID) || !nodeIdentifierPattern.MatchString(source.ImageCopyID) ||
		!nodeIdentifierPattern.MatchString(string(source.RevisionID)) || !digestPattern.MatchString(source.Digest) ||
		source.SizeBytes == 0 || source.SizeBytes > 64<<30 || source.Storage.Validate() != nil ||
		source.Storage.LocationID == "" || source.Location.Validate() != nil ||
		source.Location.LocationID != source.Storage.LocationID ||
		!nativeObjectPattern.MatchString(source.ObjectID) {
		return fmt.Errorf("Native media source is invalid")
	}
	return nil
}

// Validate rejects arbitrary media paths and unsupported slots.
func (request NativeMediaMountRequest) Validate() error {
	device, _ := domain.NativeDiskTarget("sata", request.Slot+1)
	if request.Operation.Validate() != nil || request.Target.Validate() != nil || request.Target.Native == nil ||
		request.Slot > 3 || request.Source.validate() != nil ||
		!digestPattern.MatchString(request.ExpectedProviderDigest) || request.Attachment.Validate() != nil ||
		request.Attachment.Device != device ||
		request.Attachment.Bus != "sata" || request.Attachment.SourceKind != "file" ||
		request.Attachment.LocationID != request.Source.Location.LocationID ||
		request.Attachment.ObjectPath != request.Source.ObjectID || request.Attachment.Format != "raw" {
		return fmt.Errorf("Native media mount request is invalid")
	}
	return nil
}

// Validate fixes the exact assignment and object that may be removed.
func (request NativeMediaEjectRequest) Validate() error {
	device, _ := domain.NativeDiskTarget("sata", request.Slot+1)
	if request.Operation.Validate() != nil || request.Target.Validate() != nil || request.Target.Native == nil ||
		!nodeIdentifierPattern.MatchString(request.AssignmentID) || request.Slot > 3 ||
		!nativeObjectPattern.MatchString(request.ObjectID) ||
		!digestPattern.MatchString(request.ExpectedProviderDigest) || request.Attachment.Validate() != nil ||
		request.Attachment.Device != device ||
		request.Attachment.ObjectPath != request.ObjectID {
		return fmt.Errorf("Native media eject request is invalid")
	}
	return nil
}

// Validate checks one mounted or empty virtual media slot readback.
func (result NativeMediaResult) Validate() error {
	if !nodeIdentifierPattern.MatchString(result.AssignmentID) || result.Slot > 3 ||
		!digestPattern.MatchString(result.ConfigurationDigest) ||
		(result.Mounted && !nativeObjectPattern.MatchString(result.ObjectID)) ||
		(!result.Mounted && result.ObjectID != "") ||
		result.NativeAttachment != nil && (result.NativeAttachment.Validate() != nil ||
			!result.Mounted || result.NativeAttachment.ObjectPath != result.ObjectID) {
		return fmt.Errorf("Native media result is invalid")
	}
	return nil
}

func (source PVEMediaSource) validate() error {
	if !nodeIdentifierPattern.MatchString(source.AssignmentID) || !nodeIdentifierPattern.MatchString(source.ImageCopyID) ||
		!nodeIdentifierPattern.MatchString(string(source.RevisionID)) || !digestPattern.MatchString(source.Digest) ||
		source.SizeBytes == 0 || source.SizeBytes > 64<<30 || !pveStoragePattern.MatchString(source.Storage) ||
		!pveVolumeIDPattern.MatchString(source.VolumeID) || !strings.HasPrefix(source.VolumeID, source.Storage+":iso/") {
		return fmt.Errorf("PVE media source is invalid")
	}
	return nil
}

// Validate rejects LXC, arbitrary storage identities and unsupported slots.
func (request PVEMediaMountRequest) Validate() error {
	if request.Operation.Validate() != nil || request.Target.Validate() != nil || request.Target.PVE == nil ||
		request.Target.PVE.GuestType != domain.PVEGuestTypeQEMU || request.Slot > 3 || request.Source.validate() != nil {
		return fmt.Errorf("PVE media mount request is invalid")
	}
	return nil
}

// Validate fixes the exact PVE ISO assignment that may be removed.
func (request PVEMediaEjectRequest) Validate() error {
	if request.Operation.Validate() != nil || request.Target.Validate() != nil || request.Target.PVE == nil ||
		request.Target.PVE.GuestType != domain.PVEGuestTypeQEMU ||
		!nodeIdentifierPattern.MatchString(request.AssignmentID) || request.Slot > 3 ||
		!pveStoragePattern.MatchString(request.Storage) || !pveVolumeIDPattern.MatchString(request.VolumeID) ||
		!strings.HasPrefix(request.VolumeID, request.Storage+":iso/") {
		return fmt.Errorf("PVE media eject request is invalid")
	}
	return nil
}

// Validate checks one mounted or empty PVE virtual media slot readback.
func (result PVEMediaResult) Validate() error {
	if !nodeIdentifierPattern.MatchString(result.AssignmentID) || result.Slot > 3 ||
		!pveConfigDigestPattern.MatchString(result.ConfigurationDigest) ||
		(result.Mounted && (!pveVolumeIDPattern.MatchString(result.VolumeID) || !strings.Contains(result.VolumeID, ":iso/"))) ||
		(!result.Mounted && result.VolumeID != "") {
		return fmt.Errorf("PVE media result is invalid")
	}
	return nil
}

// ServerVolumeGrowInputDigest binds the exact Volume revision and target size.
func ServerVolumeGrowInputDigest(request ServerVolumeGrowRequest) (string, error) {
	if !nodeIdentifierPattern.MatchString(string(request.Operation.OperationID)) || request.Operation.BindingGeneration == 0 {
		return "", fmt.Errorf("Operation identity or Binding generation is invalid")
	}
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	if request.Validate() != nil {
		return "", fmt.Errorf("Server Volume growth request is invalid")
	}
	return typedOperationDigest(MethodServerVolumeGrow, request)
}

// ServerVolumeChangeInputDigest binds the complete typed data-disk transition.
func ServerVolumeChangeInputDigest(request ServerVolumeChangeRequest) (string, error) {
	if !nodeIdentifierPattern.MatchString(string(request.Operation.OperationID)) || request.Operation.BindingGeneration == 0 {
		return "", fmt.Errorf("Operation identity or Binding generation is invalid")
	}
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	if request.Validate() != nil {
		return "", fmt.Errorf("Server Volume change request is invalid")
	}
	return typedOperationDigest(MethodServerVolumeChange, request)
}

// ServerNICChangeInputDigest binds the complete before/after network attachment.
func ServerNICChangeInputDigest(request ServerNICChangeRequest) (string, error) {
	if !nodeIdentifierPattern.MatchString(string(request.Operation.OperationID)) || request.Operation.BindingGeneration == 0 {
		return "", fmt.Errorf("Operation identity or Binding generation is invalid")
	}
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	if request.Validate() != nil {
		return "", fmt.Errorf("Server NIC change request is invalid")
	}
	return typedOperationDigest(MethodServerNICChange, request)
}

// NativeMediaMountInputDigest binds one immutable catalog copy and slot.
func NativeMediaMountInputDigest(request NativeMediaMountRequest) (string, error) {
	if !nodeIdentifierPattern.MatchString(string(request.Operation.OperationID)) || request.Operation.BindingGeneration == 0 {
		return "", fmt.Errorf("Operation identity or Binding generation is invalid")
	}
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	if request.Validate() != nil {
		return "", fmt.Errorf("Native media mount request is invalid")
	}
	return typedOperationDigest(MethodServerMediaMount, request)
}

// NativeMediaEjectInputDigest binds one exact current assignment.
func NativeMediaEjectInputDigest(request NativeMediaEjectRequest) (string, error) {
	if !nodeIdentifierPattern.MatchString(string(request.Operation.OperationID)) || request.Operation.BindingGeneration == 0 {
		return "", fmt.Errorf("Operation identity or Binding generation is invalid")
	}
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	if request.Validate() != nil {
		return "", fmt.Errorf("Native media eject request is invalid")
	}
	return typedOperationDigest(MethodServerMediaEject, request)
}

// PVEMediaMountInputDigest binds one immutable PVE ISO and fixed slot.
func PVEMediaMountInputDigest(request PVEMediaMountRequest) (string, error) {
	if !nodeIdentifierPattern.MatchString(string(request.Operation.OperationID)) || request.Operation.BindingGeneration == 0 {
		return "", fmt.Errorf("Operation identity or Binding generation is invalid")
	}
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	if request.Validate() != nil {
		return "", fmt.Errorf("PVE media mount request is invalid")
	}
	return typedOperationDigest(MethodServerMediaMount, request)
}

// PVEMediaEjectInputDigest binds one exact mounted PVE ISO assignment.
func PVEMediaEjectInputDigest(request PVEMediaEjectRequest) (string, error) {
	if !nodeIdentifierPattern.MatchString(string(request.Operation.OperationID)) || request.Operation.BindingGeneration == 0 {
		return "", fmt.Errorf("Operation identity or Binding generation is invalid")
	}
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	if request.Validate() != nil {
		return "", fmt.Errorf("PVE media eject request is invalid")
	}
	return typedOperationDigest(MethodServerMediaEject, request)
}

func typedOperationDigest(method Method, request any) (string, error) {
	payload, err := json.Marshal(struct {
		Method  Method `json:"method"`
		Request any    `json:"request"`
	}{Method: method, Request: request})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(payload)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

// NativeConfigureInputDigest binds the exact optimistic revision and desired
// typed configuration to one journal intent.
func NativeConfigureInputDigest(request NativeConfigureRequest) (string, error) {
	if !nodeIdentifierPattern.MatchString(string(request.Operation.OperationID)) || request.Operation.BindingGeneration == 0 {
		return "", fmt.Errorf("Operation identity or Binding generation is invalid")
	}
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	if err := request.Validate(); err != nil {
		return "", err
	}
	payload, err := json.Marshal(struct {
		Method                 Method              `json:"method"`
		Target                 ServerTarget        `json:"target"`
		ExpectedConfigDigest   string              `json:"expected_config_digest"`
		ExpectedProviderDigest string              `json:"expected_provider_digest"`
		PlanDigest             string              `json:"plan_digest"`
		Current                domain.NativeConfig `json:"current"`
		Desired                domain.NativeConfig `json:"desired"`
		BindingGeneration      uint64              `json:"binding_generation"`
	}{Method: MethodServerConfigure, Target: request.Target,
		ExpectedConfigDigest:   request.ExpectedConfigDigest,
		ExpectedProviderDigest: request.ExpectedProviderDigest,
		PlanDigest:             request.PlanDigest, Current: request.Current, Desired: request.Desired,
		BindingGeneration: request.Operation.BindingGeneration})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(payload)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

// NativeNormalizationInputDigest binds one immutable plan to an exact
// backend incarnation. The digest covers typed converter inputs only.
func NativeNormalizationInputDigest(request NativeNormalizationRequest) (string, error) {
	if !nodeIdentifierPattern.MatchString(string(request.Operation.OperationID)) ||
		request.Operation.BindingGeneration == 0 {
		return "", fmt.Errorf("Operation identity or Binding generation is invalid")
	}
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	if request.Validate() != nil {
		return "", fmt.Errorf("Native normalization request is invalid")
	}
	return typedOperationDigest(MethodServerNormalize, request)
}

// NativeConfigurationPlanDigest binds UI confirmation to one exact libvirt
// incarnation and current configuration revision.
func NativeConfigurationPlanDigest(target ServerTarget, expectedConfigDigest,
	expectedProviderDigest string, current, desired domain.NativeConfig) (string, error) {
	if target.Validate() != nil || target.Native == nil || !digestPattern.MatchString(expectedConfigDigest) ||
		!digestPattern.MatchString(expectedProviderDigest) || current.Validate() != nil ||
		desired.ValidateChangeFrom(current) != nil {
		return "", fmt.Errorf("Native configuration plan input is invalid")
	}
	currentDigest, err := current.Digest()
	if err != nil || currentDigest != expectedConfigDigest {
		return "", fmt.Errorf("Native current configuration digest differs")
	}
	payload, err := json.Marshal(struct {
		Target                ServerTarget        `json:"target"`
		CurrentConfigDigest   string              `json:"current_config_digest"`
		CurrentProviderDigest string              `json:"current_provider_digest"`
		Current               domain.NativeConfig `json:"current"`
		Desired               domain.NativeConfig `json:"desired"`
	}{Target: target, CurrentConfigDigest: expectedConfigDigest,
		CurrentProviderDigest: expectedProviderDigest, Current: current, Desired: desired})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(payload)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

func validOptionalGuestTimezone(zone string) bool {
	return zone == "" || domain.ValidGuestTimezone(zone)
}

func validateNativeUUIDAndDigest(uuid, digest, objectID string) error {
	if !nativeUUIDPattern.MatchString(uuid) || !digestPattern.MatchString(digest) ||
		!nativeObjectPattern.MatchString(objectID) {
		return fmt.Errorf("Native result is invalid")
	}
	return nil
}

func validatePVEIP(config PVEIPConfig, ipv4 bool) error {
	address, err := netip.ParseAddr(config.Address)
	if err != nil || ipv4 != address.Is4() || address.IsUnspecified() || address.IsMulticast() ||
		ipv4 && config.PrefixLength > 32 || !ipv4 && config.PrefixLength > 128 {
		return fmt.Errorf("IP address is invalid")
	}
	if config.Gateway == "" {
		return nil
	}
	gateway, err := netip.ParseAddr(config.Gateway)
	if err != nil || ipv4 != gateway.Is4() || !domain.ValidIPGateway(netip.PrefixFrom(address, int(config.PrefixLength)), gateway) {
		return fmt.Errorf("IP gateway is invalid")
	}
	return nil
}

func validNICIPv6(nextHop *PVEIPConfig, routed []PVEIPConfig) bool {
	if nextHop == nil {
		return len(routed) == 0
	}
	if validatePVEIP(*nextHop, false) != nil {
		return false
	}
	for _, address := range routed {
		if address.Gateway != "" || validatePVEIP(address, false) != nil {
			return false
		}
	}
	return true
}

func validateAdditionalIPv4(primary *PVEIPConfig, additional []PVEIPConfig) error {
	if primary == nil {
		if len(additional) == 0 {
			return nil
		}
		return fmt.Errorf("additional IPv4 addresses require a primary address")
	}
	if validatePVEIP(*primary, true) != nil || len(additional) > 1_011 {
		return fmt.Errorf("IPv4 address set is invalid")
	}
	seen := map[string]struct{}{primary.Address: {}}
	for _, address := range additional {
		if validatePVEIP(address, true) != nil || address.Gateway != "" ||
			address.PrefixLength != primary.PrefixLength {
			return fmt.Errorf("additional IPv4 address is invalid")
		}
		if _, exists := seen[address.Address]; exists {
			return fmt.Errorf("IPv4 address is duplicated")
		}
		seen[address.Address] = struct{}{}
	}
	return nil
}

func validateIPv4Blocks(primary *PVEIPConfig, additional []PVEIPConfig,
	blocks []IPv4Block) error {
	if len(blocks) == 0 {
		return nil
	}
	if len(blocks) != 1 || primary == nil || len(blocks[0].Units) < 1 || len(blocks[0].Units) > 4 ||
		!nodeIdentifierPattern.MatchString(blocks[0].AllocationID) {
		return fmt.Errorf("IPv4 block set is invalid")
	}
	units := make([]netip.Prefix, 0, len(blocks[0].Units))
	seen := make(map[netip.Prefix]struct{}, len(blocks[0].Units))
	for _, item := range blocks[0].Units {
		unit, err := netip.ParsePrefix(item.Prefix)
		if err != nil || !unit.Addr().Is4() || unit.Bits() != 24 || unit != unit.Masked() ||
			item.Gateway != unit.Addr().Next().String() {
			return fmt.Errorf("IPv4 block unit is invalid")
		}
		if _, exists := seen[unit]; exists {
			return fmt.Errorf("IPv4 block unit is duplicated")
		}
		seen[unit] = struct{}{}
		units = append(units, unit)
	}
	addresses := make([]PVEIPConfig, 0, len(additional)+1)
	addresses = append(addresses, *primary)
	addresses = append(addresses, additional...)
	if len(addresses) > len(units)*253 {
		return fmt.Errorf("IPv4 block address set is invalid")
	}
	for index, config := range addresses {
		address, err := netip.ParseAddr(config.Address)
		if err != nil || !address.Is4() || config.PrefixLength != 24 {
			return fmt.Errorf("IPv4 block address is invalid")
		}
		matched := false
		for unitIndex, unit := range units {
			if !unit.Contains(address) {
				continue
			}
			octets := address.As4()
			if octets[3] < 2 || octets[3] > 254 || index == 0 && config.Gateway != blocks[0].Units[unitIndex].Gateway {
				return fmt.Errorf("IPv4 block address is invalid")
			}
			matched = true
			break
		}
		if !matched {
			return fmt.Errorf("IPv4 block address is outside its units")
		}
	}
	return nil
}

func allowedPVEDisk(guestType domain.PVEGuestType, disk string) bool {
	if guestType == domain.PVEGuestTypeLXC {
		return disk == "rootfs"
	}
	switch disk {
	case "scsi0", "virtio0", "sata0", "ide0":
		return true
	default:
		return false
	}
}

func validPVEImportDisk(guestType domain.PVEGuestType, disk string) bool {
	if guestType == domain.PVEGuestTypeLXC {
		return disk == "rootfs" || pveLXCMountPattern.MatchString(disk)
	}
	return pveQEMUDiskPattern.MatchString(disk)
}

// LifecycleInputDigest is independently recomputed by the Node before it
// accepts Manager idempotency metadata. Operation ID and the claimed digest are
// excluded, so the digest has no circular dependency.
func LifecycleInputDigest(method Method, request LifecycleRequest) (string, error) {
	if request.ForceStop && method != MethodServerShutdown && method != MethodServerSuspend {
		return "", fmt.Errorf("forced shutdown is invalid for this lifecycle method")
	}
	if !nodeIdentifierPattern.MatchString(string(request.Operation.OperationID)) || request.Operation.BindingGeneration == 0 {
		return "", fmt.Errorf("Operation identity or Binding generation is invalid")
	}
	if err := request.Target.Validate(); err != nil {
		return "", err
	}
	if request.MigrationRollbackID != "" && (method != MethodServerStart || !nodeIdentifierPattern.MatchString(string(request.MigrationRollbackID))) {
		return "", fmt.Errorf("migration rollback is only valid for an explicit source start")
	}
	requiresPolicy := request.Target.Native != nil && (method == MethodServerStart || method == MethodServerReboot)
	if requiresPolicy != (request.NativePolicy != nil) || request.NativePolicy != nil && request.NativePolicy.Validate() != nil {
		return "", fmt.Errorf("Native lifecycle policy is invalid")
	}
	requiresNativeVolumes := request.Target.Native != nil && method == MethodServerDestroy
	if requiresNativeVolumes {
		if err := ValidateNativeManagedVolumes(request.NativeDestroyVolumes); err != nil {
			return "", err
		}
	} else if len(request.NativeDestroyVolumes) != 0 {
		return "", fmt.Errorf("Native destroy Volumes are invalid for lifecycle method")
	}
	payload, err := json.Marshal(struct {
		Method               Method                      `json:"method"`
		Target               ServerTarget                `json:"target"`
		BindingGeneration    uint64                      `json:"binding_generation"`
		NativePolicy         *NICPolicySnapshot          `json:"native_policy,omitempty"`
		NativeDestroyVolumes []NativeManagedVolumeTarget `json:"native_destroy_volumes,omitempty"`
		MigrationRollbackID  domain.OperationID          `json:"migration_rollback_id,omitempty"`
		ForceStop            bool                        `json:"force_stop,omitzero"`
	}{Method: method, Target: request.Target, BindingGeneration: request.Operation.BindingGeneration,
		ForceStop:    request.ForceStop,
		NativePolicy: request.NativePolicy, NativeDestroyVolumes: request.NativeDestroyVolumes,
		MigrationRollbackID: request.MigrationRollbackID})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(payload)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

// PasswordResetInputDigest binds the non-secret target, generation and user.
// Secret equivalence is enforced only by the Manager's encrypted idempotency
// record; storing a password-derived digest on every Host would create an
// offline guessing oracle.
func PasswordResetInputDigest(request PasswordResetRequest) (string, error) {
	request.Password = []byte("valid-placeholder")
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	if request.Validate() != nil {
		return "", fmt.Errorf("password reset request is invalid")
	}
	payload, err := json.Marshal(struct {
		Method            Method                     `json:"method"`
		Target            ServerTarget               `json:"target"`
		Username          string                     `json:"username"`
		Crypted           bool                       `json:"crypted"`
		BindingGeneration uint64                     `json:"binding_generation"`
		NativeSeed        *NativeManagedVolumeTarget `json:"native_seed,omitempty"`
	}{
		Method: MethodServerPasswordReset, Target: request.Target, Username: request.Username, NativeSeed: request.NativeSeed,
		Crypted: request.Crypted, BindingGeneration: request.Operation.BindingGeneration,
	})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(payload)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

// ImageImportInputDigest binds the immutable manifest, revision generation,
// and typed pool target without retaining the transient bearer URL.
func ImageImportInputDigest(request ImageImportRequest) (string, error) {
	request.SourceURL = nil
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	if request.ValidateIntent() != nil {
		return "", fmt.Errorf("image import request is invalid")
	}
	payload, err := json.Marshal(struct {
		Method     Method                   `json:"method"`
		Operation  OperationMeta            `json:"operation"`
		TransferID domain.DataTransferID    `json:"transfer_id"`
		RevisionID domain.ImageRevisionID   `json:"revision_id"`
		Storage    domain.StorageRef        `json:"storage"`
		Manifest   domain.ObjectManifest    `json:"manifest"`
		Maximum    domain.Bytes             `json:"maximum_bytes"`
		Format     string                   `json:"format"`
		PVE        *PVEImageImportTarget    `json:"pve,omitempty"`
		PVEMedia   *PVEMediaImportTarget    `json:"pve_media,omitempty"`
		Native     *NativeImageImportTarget `json:"native,omitempty"`
	}{
		Method: MethodImageImport, Operation: request.Operation,
		TransferID: request.TransferID, RevisionID: request.RevisionID,
		Storage: request.Storage, Manifest: request.Manifest, Maximum: request.MaximumBytes, Format: request.Format,
		PVE: request.PVE, PVEMedia: request.PVEMedia, Native: request.Native,
	})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(payload)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

// ImageDeleteInputDigest binds the exact catalog copy and backend identity.
func ImageDeleteInputDigest(request ImageDeleteRequest) (string, error) {
	request.Operation.InputDigest = "sha256:" + strings.Repeat("0", 64)
	if request.Validate() != nil {
		return "", fmt.Errorf("image delete request is invalid")
	}
	payload, err := json.Marshal(struct {
		Method  Method             `json:"method"`
		Request ImageDeleteRequest `json:"request"`
	}{Method: MethodImageDelete, Request: request})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(payload)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

// OperationStatus is the Node journal fact returned after reconnect.
type OperationStatus struct {
	RetainedVolume  *VolumeRetention      `json:"retained_volume,omitempty"`
	Deletion        *DeletionReview       `json:"deletion,omitempty"`
	OperationID     domain.OperationID    `json:"operation_id"`
	InputDigest     string                `json:"input_digest"`
	State           domain.OperationState `json:"state"`
	Phase           string                `json:"phase"`
	ProviderTaskRef string                `json:"provider_task_ref,omitempty"`
	ErrorCode       string                `json:"error_code,omitempty"`
	Result          json.RawMessage       `json:"result,omitempty"`
	UpdatedAt       time.Time             `json:"updated_at"`
}

// OperationGetRequest identifies one journal record without exposing paths.
type OperationGetRequest struct {
	OperationID domain.OperationID `json:"operation_id"`
}

// LifecycleObservation separates executor activity from the current guest state.
type LifecycleObservation struct {
	Exists           bool              `json:"exists"`
	Power            domain.PowerState `json:"power"`
	Suspended        bool              `json:"suspended"`
	Active           bool              `json:"active"`
	Pending          bool              `json:"pending"`
	Lock             string            `json:"lock,omitempty"`
	Revision         string            `json:"revision,omitempty"`
	Tasks            []LifecycleTask   `json:"tasks"`
	RemainingVolumes []string          `json:"remaining_volumes"`
}

// LifecycleTask is a candidate backend task, never an inferred operation match.
type LifecycleTask struct {
	Reference string `json:"reference"`
	Type      string `json:"type"`
	Active    bool   `json:"active"`
}

// OperationInspectRequest binds recovery to an existing durable intent.
type OperationInspectRequest struct {
	OperationID    domain.OperationID `json:"operation_id"`
	InputDigest    string             `json:"input_digest"`
	EvidenceDigest string             `json:"evidence_digest,omitempty"`
}

// OperationInspection reports recovery evidence without changing execution state.
type OperationInspection struct {
	Volume      *VolumeRetention     `json:"volume,omitempty"`
	Operation   OperationStatus      `json:"operation"`
	Observation LifecycleObservation `json:"observation"`
	Deletion    *DeletionReview      `json:"deletion,omitempty"`
}

// PVEGuestLockRequest addresses the current bound PVE guest on this Node.
type PVEGuestLockRequest struct {
	Target            ServerTarget `json:"target"`
	BindingGeneration uint64       `json:"binding_generation"`
}

// PVEGuestUnlockRequest pins the configuration and lock approved by an administrator.
type PVEGuestUnlockRequest struct {
	Operation        OperationMeta `json:"operation"`
	Target           ServerTarget  `json:"target"`
	ExpectedRevision string        `json:"expected_revision"`
	ExpectedLock     string        `json:"expected_lock"`
}

// PVEGuestUnlockInputDigest fixes the exact configuration lock selected for removal.
func PVEGuestUnlockInputDigest(request PVEGuestUnlockRequest) (string, error) {
	if !nodeIdentifierPattern.MatchString(string(request.Operation.OperationID)) || request.Operation.BindingGeneration == 0 ||
		request.Target.Validate() != nil || request.Target.PVE == nil || request.ExpectedRevision == "" ||
		len(request.ExpectedRevision) > 128 || request.ExpectedLock == "" || len(request.ExpectedLock) > 64 {
		return "", fmt.Errorf("PVE unlock identity and revision are required")
	}
	request.Operation.InputDigest = ""
	request.Operation.OperationID = ""
	raw, err := json.Marshal(request)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

// OperationCancelRequest binds cancellation to the exact durable Node intent
// and Provider task already acknowledged to the Manager. An empty task reference
// can cancel only an intent proven not to have crossed its dispatch boundary.
type OperationCancelRequest struct {
	OperationID     domain.OperationID `json:"operation_id"`
	InputDigest     string             `json:"input_digest"`
	ProviderTaskRef string             `json:"provider_task_ref"`
}

// Validate checks cancellation identity shape; the journal verifies its binding.
func (request OperationCancelRequest) Validate() error {
	if !nodeIdentifierPattern.MatchString(string(request.OperationID)) ||
		!digestPattern.MatchString(request.InputDigest) ||
		len(request.ProviderTaskRef) > 512 || strings.ContainsAny(request.ProviderTaskRef, "\x00\r\n") {
		return fmt.Errorf("Operation cancellation identity is invalid")
	}
	return nil
}

// ProviderTask is the accepted asynchronous Provider work identity.
type ProviderTask struct {
	Reference string `json:"reference"`
	Complete  bool   `json:"complete"`
	Succeeded bool   `json:"succeeded"`
	ErrorCode string `json:"error_code,omitempty"`
}

// DecodePayload performs strict DTO decoding with one value and no unknown fields.
func DecodePayload[T any](payload []byte, maximum int) (T, error) {
	var output T
	if len(payload) == 0 || len(payload) > maximum {
		return output, fmt.Errorf("payload is empty or exceeds %d bytes", maximum)
	}
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&output); err != nil {
		return output, err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return output, fmt.Errorf("payload contains trailing data")
	}
	return output, nil
}

var (
	nodeIdentifierPattern      = regexp.MustCompile(`^[A-Za-z0-9_-]{1,160}$`)
	digestPattern              = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
	releaseArtifactPattern     = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,127}$`)
	pveStoragePattern          = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	pveVolumeIDPattern         = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}:[A-Za-z0-9][A-Za-z0-9_./-]{0,447}$`)
	pveQEMUDiskPattern         = regexp.MustCompile(`^(scsi|sata|virtio|ide)[0-9]{1,2}$`)
	pveLXCMountPattern         = regexp.MustCompile(`^mp[0-9]{1,2}$`)
	pveBridgePattern           = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,31}$`)
	pveGuestNamePattern        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,62}$`)
	pveTagPattern              = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	pveStorageKindPattern      = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
	pveNetworkKindPattern      = regexp.MustCompile(`^(bridge|bond|eth|vlan|OVSBridge|OVSBond|OVSPort|OVSIntPort|unknown)$`)
	pveInterfacePattern        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:@-]{0,63}$`)
	bootIDPattern              = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)
	pveConfigDigestPattern     = regexp.MustCompile(`^[a-f0-9]{40,64}$`)
	pveConfigFieldPattern      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
	nativeUUIDPattern          = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)
	nativeNamePattern          = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	nativeObjectPattern        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,159}$`)
	nativeObservedTokenPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.+-]*$`)
	nativeAddressPattern       = regexp.MustCompile(`^[A-Za-z0-9_.+-]+(?::[A-Za-z]+=[A-Za-z0-9_.+-]+)*$`)
	nativeFeaturePattern       = regexp.MustCompile(`^[A-Za-z0-9_.+-]{1,64}:[A-Za-z0-9_.+-]{1,16}$`)
	pbsArchivePattern          = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}\.(img|conf|log)$`)
	pbsTokenIDPattern          = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9._-]+![A-Za-z0-9._-]+$`)
)

func boundedSingleLine(value string, maximum int) bool {
	return value != "" && len(value) <= maximum && strings.TrimSpace(value) == value &&
		!strings.ContainsAny(value, "\x00\r\n")
}

func boolCount(values ...bool) int {
	count := 0
	for _, value := range values {
		if value {
			count++
		}
	}
	return count
}

func boundedBackendObjectID(value string) bool {
	if len(value) == 0 || len(value) > 512 {
		return false
	}
	for _, character := range value {
		if character < 0x21 || character == 0x7f {
			return false
		}
	}
	return true
}
