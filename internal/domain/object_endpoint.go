package domain

import (
	"fmt"
	"slices"
	"time"
)

// ObjectEndpointID identifies one administrator-owned external object source.
type ObjectEndpointID string

// ObjectEndpointRevisionID identifies one immutable endpoint configuration.
type ObjectEndpointRevisionID string

// ObjectEndpointDriver selects one closed, typed data protocol.
type ObjectEndpointDriver string

const (
	ObjectEndpointLocalMount ObjectEndpointDriver = "local_mount"
	ObjectEndpointWebDAV     ObjectEndpointDriver = "https_webdav"
	ObjectEndpointSFTP       ObjectEndpointDriver = "sftp"
	ObjectEndpointFTPS       ObjectEndpointDriver = "ftps"
	ObjectEndpointS3         ObjectEndpointDriver = "s3_compatible"
	ObjectEndpointRsyncSSH   ObjectEndpointDriver = "rsync_ssh"
)

// RepositorySupport is the external repository surface currently usable on
// one Host. It is a live Node fact, separate from release-level Provider
// capabilities and from administrator-published endpoint configuration.
type RepositorySupport struct {
	ObjectDrivers []ObjectEndpointDriver `json:"object_drivers"`
	PBS           bool                   `json:"pbs"`
}

// Validate requires a canonical list of remote object protocols. local_mount
// is resolved from a Host StorageLocation and needs no external transfer tool.
func (support RepositorySupport) Validate() error {
	if len(support.ObjectDrivers) > 5 || !slices.IsSorted(support.ObjectDrivers) {
		return fmt.Errorf("Repository support is invalid")
	}
	for index, driver := range support.ObjectDrivers {
		if driver == ObjectEndpointLocalMount || !validRemoteObjectEndpointDriver(driver) ||
			index > 0 && support.ObjectDrivers[index-1] == driver {
			return fmt.Errorf("Repository support is invalid")
		}
	}
	return nil
}

// SupportsObject reports whether this Host can execute one remote object
// endpoint revision. local_mount remains a StorageLocation ownership check.
func (support RepositorySupport) SupportsObject(driver ObjectEndpointDriver) bool {
	return support.Validate() == nil && slices.Contains(support.ObjectDrivers, driver)
}

func validRemoteObjectEndpointDriver(driver ObjectEndpointDriver) bool {
	switch driver {
	case ObjectEndpointWebDAV, ObjectEndpointSFTP, ObjectEndpointFTPS,
		ObjectEndpointS3, ObjectEndpointRsyncSSH:
		return true
	default:
		return false
	}
}

// ObjectEndpointCredentialKind records the secret schema without exposing its value.
type ObjectEndpointCredentialKind string

const (
	ObjectEndpointCredentialNone             ObjectEndpointCredentialKind = "none"
	ObjectEndpointCredentialUsernamePassword ObjectEndpointCredentialKind = "username_password"
	ObjectEndpointCredentialSSHPrivateKey    ObjectEndpointCredentialKind = "ssh_private_key"
	ObjectEndpointCredentialS3AccessKey      ObjectEndpointCredentialKind = "s3_access_key"
)

// ObjectTransferPolicy bounds every transfer using an endpoint revision.
// MaxConcurrent limits active operations using this revision on each Host.
// Node owns admission and retains occupancy until execution is known to end.
type ObjectTransferPolicy struct {
	ConnectTimeoutSeconds uint16 `json:"connect_timeout_seconds"`
	IOTimeoutSeconds      uint16 `json:"io_timeout_seconds"`
	MaxConcurrent         uint8  `json:"max_concurrent"`
	BandwidthLimitBPS     Bytes  `json:"bandwidth_limit_bps"`
	MaxObjectBytes        Bytes  `json:"max_object_bytes"`
}

// LocalMountEndpoint references a Node-qualified StorageLocation. Its root is
// resolved by ID and is never copied into an API request or transfer manifest.
type LocalMountEndpoint struct {
	HostID            HostID            `json:"host_id"`
	StorageLocationID StorageLocationID `json:"storage_location_id"`
}

// HTTPSWebDAVEndpoint is an HTTPS-only WebDAV origin with a fixed object root.
type HTTPSWebDAVEndpoint struct {
	Host  string `json:"host"`
	Port  uint16 `json:"port"`
	Root  string `json:"root"`
	CAPEM string `json:"ca_pem"`
}

// SFTPEndpoint is a host-key-pinned SFTP root.
type SFTPEndpoint struct {
	Host    string `json:"host"`
	Port    uint16 `json:"port"`
	Root    string `json:"root"`
	HostKey string `json:"host_key"`
}

// FTPSTLSMode distinguishes explicit AUTH TLS from implicit TLS.
type FTPSTLSMode string

const (
	FTPSTLSExplicit FTPSTLSMode = "explicit"
	FTPSTLSImplicit FTPSTLSMode = "implicit"
)

// FTPSEndpoint is an encrypted, passive-mode FTP object root.
type FTPSEndpoint struct {
	Host    string      `json:"host"`
	Port    uint16      `json:"port"`
	Root    string      `json:"root"`
	TLSMode FTPSTLSMode `json:"tls_mode"`
	CAPEM   string      `json:"ca_pem"`
}

// S3Endpoint is one fixed bucket and prefix on an HTTPS S3-compatible origin.
type S3Endpoint struct {
	Host      string `json:"host"`
	Port      uint16 `json:"port"`
	Region    string `json:"region"`
	Bucket    string `json:"bucket"`
	Prefix    string `json:"prefix"`
	PathStyle bool   `json:"path_style"`
	CAPEM     string `json:"ca_pem"`
}

// RsyncSSHEndpoint is a fixed rsync-over-SSH root. It deliberately contains
// no remote syntax, command, module, option, or argv field.
type RsyncSSHEndpoint struct {
	Host    string `json:"host"`
	Port    uint16 `json:"port"`
	Root    string `json:"root"`
	HostKey string `json:"host_key"`
}

// ObjectEndpointSpec is a closed discriminated union. Exactly the field named
// by Driver must be present.
type ObjectEndpointSpec struct {
	Driver     ObjectEndpointDriver `json:"driver"`
	Policy     ObjectTransferPolicy `json:"policy"`
	LocalMount *LocalMountEndpoint  `json:"local_mount,omitzero"`
	WebDAV     *HTTPSWebDAVEndpoint `json:"https_webdav,omitzero"`
	SFTP       *SFTPEndpoint        `json:"sftp,omitzero"`
	FTPS       *FTPSEndpoint        `json:"ftps,omitzero"`
	S3         *S3Endpoint          `json:"s3_compatible,omitzero"`
	RsyncSSH   *RsyncSSHEndpoint    `json:"rsync_ssh,omitzero"`
}

// ObjectEndpoint is the stable display identity for immutable revisions.
type ObjectEndpoint struct {
	ID        ObjectEndpointID  `json:"id"`
	Name      string            `json:"name"`
	Lifecycle ResourceLifecycle `json:"lifecycle"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`
}

// ObjectEndpointRevision pins protocol, root, trust, limits, and secret schema.
type ObjectEndpointRevision struct {
	ID                ObjectEndpointRevisionID     `json:"id"`
	EndpointID        ObjectEndpointID             `json:"endpoint_id"`
	Number            uint64                       `json:"number"`
	Spec              ObjectEndpointSpec           `json:"spec"`
	CredentialKind    ObjectEndpointCredentialKind `json:"credential_kind"`
	CredentialPresent bool                         `json:"credential_present"`
	PublishedAt       time.Time                    `json:"published_at"`
	PublishedBy       string                       `json:"published_by"`
}

// ObjectEndpointView returns the stable identity and its latest revision.
type ObjectEndpointView struct {
	ObjectEndpoint
	LatestRevision ObjectEndpointRevision `json:"latest_revision"`
}
