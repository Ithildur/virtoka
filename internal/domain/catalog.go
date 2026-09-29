package domain

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// ImageLifecycle is the stable catalog image lifecycle.
type ImageLifecycle string

const (
	ImageLifecycleActive  ImageLifecycle = "active"
	ImageLifecycleRetired ImageLifecycle = "retired"
)

// CatalogImageKind fixes whether one stable catalog identity contains
// bootable disk images or optical installation media.
type CatalogImageKind string

const (
	CatalogImageKindBootable     CatalogImageKind = "bootable"
	CatalogImageKindInstallMedia CatalogImageKind = "install_media"
	// MaximumCatalogImageBytes bounds one source download independently of
	// whether the caller supplied an expected digest.
	MaximumCatalogImageBytes Bytes = 512 << 30
)

// Validate rejects ambiguous catalog identities.
func (kind CatalogImageKind) Validate() error {
	if kind != CatalogImageKindBootable && kind != CatalogImageKindInstallMedia {
		return fmt.Errorf("catalog image kind is invalid")
	}
	return nil
}

// Accepts enforces that every immutable revision keeps the stable catalog
// identity in the same product class.
func (kind CatalogImageKind) Accepts(contract ImageContract, format string) error {
	if err := kind.Validate(); err != nil {
		return err
	}
	if kind == CatalogImageKindInstallMedia {
		if contract.Purpose != ImagePurposeInstallMedia || format != "iso" {
			return fmt.Errorf("CD/DVD catalog accepts only installation ISO revisions")
		}
		return nil
	}
	if contract.Purpose == ImagePurposeInstallMedia || format == "iso" {
		return fmt.Errorf("bootable image catalog does not accept installation media")
	}
	return nil
}

// CatalogImage is a stable name whose revisions are immutable content.
type CatalogImage struct {
	ID               string           `json:"id"`
	Name             string           `json:"name"`
	Kind             CatalogImageKind `json:"kind"`
	SubscriptionID   string           `json:"subscription_id,omitempty"`
	SubscriptionName string           `json:"subscription_name,omitempty"`
	NameConflict     bool             `json:"name_conflict,omitzero"`
	Enabled          bool             `json:"enabled"`
	Lifecycle        ImageLifecycle   `json:"lifecycle"`
	CreatedAt        time.Time        `json:"created_at"`
	UpdatedAt        time.Time        `json:"updated_at"`
}

// ImagePurpose fixes how immutable image content may be attached to a Server.
type ImagePurpose string

const (
	ImagePurposeProvisioning ImagePurpose = "provisioning"
	ImagePurposeInstallMedia ImagePurpose = "install_media"
	ImagePurposeRescue       ImagePurpose = "rescue"
)

// GuestOSFamily is the bounded guest initialization family supported by the
// platform. A wider inventory observation does not expand this create allowlist.
type GuestOSFamily string

const (
	GuestOSLinux   GuestOSFamily = "linux"
	GuestOSWindows GuestOSFamily = "windows"
)

// GuestInitialization fixes the on-disk metadata protocol expected by an image.
type GuestInitialization struct {
	Kind       string `json:"kind"`
	DataSource string `json:"data_source"`
}

// GuestFirmwareContract fixes image-visible firmware and security device ABI.
type GuestFirmwareContract struct {
	Type       string `json:"type"`
	SecureBoot bool   `json:"secure_boot"`
	TPMModel   string `json:"tpm_model,omitempty"`
	TPMVersion string `json:"tpm_version,omitempty"`
}

// GuestImageContract is the verified operating-system contract of one bootable
// image. It contains facts needed to provision the guest, not descriptive tags.
type GuestImageContract struct {
	Family              GuestOSFamily         `json:"family"`
	Architecture        string                `json:"architecture"`
	CredentialUser      string                `json:"credential_user"`
	Initialization      GuestInitialization   `json:"initialization"`
	Generalized         bool                  `json:"generalized"`
	GuestAgent          bool                  `json:"guest_agent"`
	Firmware            GuestFirmwareContract `json:"firmware"`
	HyperVFeatures      []string              `json:"hyper_v_features,omitempty"`
	SignedVirtIODrivers bool                  `json:"signed_virtio_drivers"`
}

// GuestSSHAccess is an immutable public-key snapshot applied while a Linux
// guest is initialized. Names and mutable key records stay in the Panel.
type GuestSSHAccess struct {
	Username   string   `json:"username"`
	PublicKeys []string `json:"public_keys"`
}

// Validate rejects non-canonical or duplicated authorized keys.
func (access GuestSSHAccess) Validate() error {
	if !ValidLinuxUsername(access.Username) || len(access.PublicKeys) == 0 || len(access.PublicKeys) > 10 {
		return fmt.Errorf("guest SSH access is invalid")
	}
	seen := make(map[string]struct{}, len(access.PublicKeys))
	for _, value := range access.PublicKeys {
		canonical, _, err := NormalizeSSHPublicKey(value)
		if err != nil || canonical != value {
			return fmt.Errorf("guest SSH public key is invalid")
		}
		if _, exists := seen[canonical]; exists {
			return fmt.Errorf("guest SSH public key is duplicated")
		}
		seen[canonical] = struct{}{}
	}
	return nil
}

// NormalizeSSHPublicKey parses one OpenSSH authorized-key line, removes its
// comment, and returns stable public material and fingerprint.
func NormalizeSSHPublicKey(value string) (string, string, error) {
	if value == "" || len(value) > 16384 || strings.ContainsAny(value, "\x00\r") {
		return "", "", fmt.Errorf("SSH public key is invalid")
	}
	key, comment, options, rest, err := ssh.ParseAuthorizedKey([]byte(value))
	if err != nil || len(options) != 0 || len(bytes.TrimSpace(rest)) != 0 || strings.ContainsAny(comment, "\n\r") {
		return "", "", fmt.Errorf("SSH public key is invalid")
	}
	switch key.Type() {
	case ssh.KeyAlgoRSA, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521,
		ssh.KeyAlgoED25519, ssh.KeyAlgoSKECDSA256, ssh.KeyAlgoSKED25519:
	default:
		return "", "", fmt.Errorf("SSH public key algorithm is unsupported")
	}
	canonical := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
	return canonical, ssh.FingerprintSHA256(key), nil
}

// ImageContract is the complete immutable use contract of catalog content.
// Install media has no Guest body; provisioning and rescue images always do.
type ImageContract struct {
	Purpose   ImagePurpose        `json:"purpose"`
	Guest     *GuestImageContract `json:"guest,omitzero"`
	ExpiresAt *time.Time          `json:"expires_at,omitempty"`
}

var allowedWindowsHyperVFeatures = []string{
	"frequencies", "ipi", "relaxed", "runtime", "stimer", "synic", "tlbflush", "vapic", "vpindex",
}

// ValidWindowsHyperVFeature reports whether one state=on enlightenment is in
// the canonical Windows image allowlist.
func ValidWindowsHyperVFeature(value string) bool {
	return slices.Contains(allowedWindowsHyperVFeatures, value)
}

// Validate checks the content format together with the declared use contract.
func (contract ImageContract) Validate(format string) error {
	switch contract.Purpose {
	case ImagePurposeInstallMedia:
		if format != "iso" || contract.Guest != nil || contract.ExpiresAt != nil {
			return fmt.Errorf("install media contract is invalid")
		}
		return nil
	case ImagePurposeProvisioning:
		if contract.ExpiresAt != nil {
			return fmt.Errorf("provisioning image cannot expire")
		}
	case ImagePurposeRescue:
		if contract.ExpiresAt == nil || contract.ExpiresAt.IsZero() {
			return fmt.Errorf("rescue image requires an expiry")
		}
	default:
		return fmt.Errorf("image purpose is invalid")
	}
	if format != "qcow2" && format != "raw" || contract.Guest == nil || !contract.Guest.GuestAgent {
		return fmt.Errorf("bootable image contract is invalid")
	}
	if contract.Purpose == ImagePurposeRescue && (contract.Guest.Family == GuestOSLinux && contract.Guest.CredentialUser != "root" ||
		contract.Guest.Family == GuestOSWindows && contract.Guest.CredentialUser != "Administrator") {
		return fmt.Errorf("rescue image requires Guest Agent and its canonical administrator")
	}
	return contract.Guest.Validate()
}

// Validate checks the exact Guest ABI and initialization allowlist.
func (guest GuestImageContract) Validate() error {
	if guest.Architecture != "x86_64" && guest.Architecture != "aarch64" || !guest.Generalized ||
		!validCredentialUser(guest.CredentialUser) ||
		guest.Firmware.Validate() != nil || guest.Architecture == "aarch64" && guest.Firmware.Type != "uefi" ||
		!slices.IsSorted(guest.HyperVFeatures) {
		return fmt.Errorf("guest image contract is invalid")
	}
	for index, feature := range guest.HyperVFeatures {
		if !ValidWindowsHyperVFeature(feature) || index > 0 && feature == guest.HyperVFeatures[index-1] {
			return fmt.Errorf("guest Hyper-V feature is invalid")
		}
	}
	switch guest.Family {
	case GuestOSLinux:
		if guest.Initialization != (GuestInitialization{Kind: "linux_cloud_init", DataSource: "nocloud"}) ||
			!ValidLinuxUsername(guest.CredentialUser) || len(guest.HyperVFeatures) != 0 || guest.SignedVirtIODrivers {
			return fmt.Errorf("Linux image contract is invalid")
		}
	case GuestOSWindows:
		if guest.Architecture != "x86_64" ||
			guest.Initialization != (GuestInitialization{Kind: "windows_config_drive", DataSource: "config_drive_v2"}) ||
			guest.CredentialUser != "Administrator" || !guest.GuestAgent || !guest.SignedVirtIODrivers {
			return fmt.Errorf("Windows image contract is invalid")
		}
	default:
		return fmt.Errorf("guest OS family is invalid")
	}
	return nil
}

// ValidLinuxUsername reports whether value is a portable existing Linux
// account name that can be targeted by Guest Agent and LXC chpasswd flows.
func ValidLinuxUsername(value string) bool {
	if len(value) == 0 || len(value) > 32 {
		return false
	}
	for index := range len(value) {
		character := value[index]
		if index == 0 {
			if character != '_' && (character < 'a' || character > 'z') {
				return false
			}
			continue
		}
		if character != '_' && character != '-' &&
			(character < 'a' || character > 'z') && (character < '0' || character > '9') {
			return false
		}
	}
	return true
}

func validCredentialUser(value string) bool {
	if len(value) == 0 || len(value) > 128 {
		return false
	}
	for _, character := range value {
		if character < 0x21 || character == 0x7f {
			return false
		}
	}
	return true
}

// Validate checks the firmware/security-device combinations used by new VMs.
func (firmware GuestFirmwareContract) Validate() error {
	if firmware.Type != "bios" && firmware.Type != "uefi" || firmware.Type == "bios" && firmware.SecureBoot ||
		(firmware.TPMModel == "") != (firmware.TPMVersion == "") {
		return fmt.Errorf("guest firmware contract is invalid")
	}
	if firmware.TPMModel != "" && (firmware.Type != "uefi" || firmware.TPMModel != "tpm-crb" || firmware.TPMVersion != "2.0") {
		return fmt.Errorf("guest TPM contract is invalid")
	}
	return nil
}

// ImageRevision is a catalog object whose content facts are sealed when its
// first import succeeds and are immutable afterwards.
type ImageRevision struct {
	ID        ImageRevisionID `json:"id"`
	ImageID   string          `json:"image_id"`
	Number    uint64          `json:"number"`
	Digest    string          `json:"digest"`
	SizeBytes Bytes           `json:"size_bytes"`
	Format    string          `json:"format"`
	Contract  ImageContract   `json:"contract"`
	CreatedAt time.Time       `json:"created_at"`
	CreatedBy string          `json:"created_by"`
	RetiredAt *time.Time      `json:"retired_at,omitempty"`
}

// PVEImageCopyRef identifies a prepared template without exposing a storage
// path or an arbitrary PVE config string.
type PVEImageCopyRef struct {
	GuestType    PVEGuestType `json:"guest_type"`
	TemplateVMID uint32       `json:"template_vmid"`
	SystemDisk   string       `json:"system_disk"`
}

// PVEMediaImageCopyRef identifies one immutable ISO volume in controlled PVE
// storage. The volume ID is generated and discovered by the Node, never input
// by a platform user.
type PVEMediaImageCopyRef struct {
	VolumeID string `json:"volume_id"`
}

// NativeImageCopyRef is a platform-generated relative object identity inside
// a verified StorageLocation, never a user-provided host path.
type NativeImageCopyRef struct {
	ObjectPath string `json:"object_path"`
}

// ImageCopyRef is a Provider-specific discriminated storage identity.
type ImageCopyRef struct {
	PVE      *PVEImageCopyRef      `json:"pve,omitzero"`
	PVEMedia *PVEMediaImageCopyRef `json:"pve_media,omitzero"`
	Native   *NativeImageCopyRef   `json:"native,omitzero"`
}

// ImageCopyTarget is one Provider storage domain applicable to a revision.
// HostID identifies the stable owner of local storage; shared storage has no owner.
type ImageCopyTarget struct {
	Storage         StorageRef   `json:"storage"`
	StorageName     string       `json:"storage_name"`
	ProviderID      ProviderID   `json:"provider_id"`
	ProviderKind    ProviderKind `json:"provider_kind"`
	HostID          *HostID      `json:"host_id,omitzero"`
	HostName        string       `json:"host_name,omitempty"`
	Shared          bool         `json:"shared"`
	SyncAvailable   bool         `json:"sync_available"`
	UpdateAvailable bool         `json:"update_available,omitzero"`
	State           string       `json:"state"`
	CopyID          string       `json:"copy_id,omitempty"`
	OperationID     OperationID  `json:"operation_id,omitempty"`
	OperationState  string       `json:"operation_state,omitempty"`
	VerifiedAt      *time.Time   `json:"verified_at,omitempty"`
}

// ImportImageIntent fixes the immutable content contract and controlled
// storage target before any Node receives the transient source URL.
type ImportImageIntent struct {
	ImageID        string          `json:"image_id"`
	RevisionID     ImageRevisionID `json:"revision_id"`
	Storage        StorageRef      `json:"storage"`
	SourceManifest ObjectManifest  `json:"source_manifest"`
	MaximumBytes   Bytes           `json:"maximum_bytes"`
	Format         string          `json:"format"`
}
