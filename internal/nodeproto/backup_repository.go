package nodeproto

import (
	"fmt"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// ObjectRepositoryTarget pins one immutable external endpoint revision. A
// local_mount endpoint carries the Node-resolved StorageLocation facts; remote
// endpoints never carry a host filesystem path.
type ObjectRepositoryTarget struct {
	EndpointRevisionID domain.ObjectEndpointRevisionID     `json:"endpoint_revision_id"`
	Spec               domain.ObjectEndpointSpec           `json:"spec"`
	CredentialKind     domain.ObjectEndpointCredentialKind `json:"credential_kind"`
	NativeLocation     *NativeStorageTarget                `json:"native_location,omitempty"`
}

// ObjectRepositoryCredential is the closed transient credential union for an
// ObjectEndpointRevision. Only fields selected by Kind may be populated.
type ObjectRepositoryCredential struct {
	Kind            domain.ObjectEndpointCredentialKind `json:"kind"`
	Username        string                              `json:"username,omitempty"`
	Password        string                              `json:"password,omitempty"`
	PrivateKey      string                              `json:"private_key,omitempty"`
	AccessKeyID     string                              `json:"access_key_id,omitempty"`
	SecretAccessKey string                              `json:"secret_access_key,omitempty"`
	SessionToken    string                              `json:"session_token,omitempty"`
}

// PBSRepositoryCredential is one operation-scoped PBS API token.
type PBSRepositoryCredential struct {
	TokenID     string `json:"token_id"`
	TokenSecret string `json:"token_secret"`
}

// BackupRepositorySecrets contains all operation-scoped repository material.
// It is injected only while dispatching and must never enter the Node journal.
type BackupRepositorySecrets struct {
	DataKey []byte                      `json:"data_key,omitempty"`
	Object  *ObjectRepositoryCredential `json:"object,omitempty"`
	PBS     *PBSRepositoryCredential    `json:"pbs,omitempty"`
}

// Clear drops all secret-bearing fields after one dispatch attempt.
func (credential *ObjectRepositoryCredential) Clear() {
	if credential == nil {
		return
	}
	credential.Password = ""
	credential.PrivateKey = ""
	credential.SecretAccessKey = ""
	credential.SessionToken = ""
}

// Clear drops all secret-bearing fields after one dispatch attempt.
func (secrets *BackupRepositorySecrets) Clear() {
	if secrets == nil {
		return
	}
	clear(secrets.DataKey)
	secrets.DataKey = nil
	if secrets.Object != nil {
		secrets.Object.Clear()
		secrets.Object = nil
	}
	if secrets.PBS != nil {
		secrets.PBS.TokenSecret = ""
		secrets.PBS = nil
	}
}

// BackupRepositoryTarget is one immutable typed repository revision. Provider
// storage, generic object endpoints and PBS remain distinct protocols.
type BackupRepositoryTarget struct {
	RepositoryID         domain.BackupRepositoryID         `json:"repository_id"`
	RepositoryRevisionID domain.BackupRepositoryRevisionID `json:"repository_revision_id"`
	Driver               domain.BackupRepositoryDriver     `json:"driver"`
	Storage              domain.StorageRef                 `json:"storage"`
	PVEStorage           string                            `json:"pve_storage,omitempty"`
	NativeLocation       *NativeStorageTarget              `json:"native_location,omitempty"`
	Object               *ObjectRepositoryTarget           `json:"object,omitempty"`
	PBS                  *domain.PBSRepository             `json:"pbs,omitempty"`
	EncryptionRequired   bool                              `json:"encryption_required"`
	Secrets              BackupRepositorySecrets           `json:"secrets,omitempty"`
}

// IsPBS reports whether the target contains a PBS snapshot repository.
func (target BackupRepositoryTarget) IsPBS() bool {
	return target.Driver == domain.BackupRepositoryPBS && target.PBS != nil
}

// IsRemoteObject reports whether objects must be transferred off the local mount.
func (target BackupRepositoryTarget) IsRemoteObject() bool {
	return target.Driver == domain.BackupRepositoryObject && target.Object != nil &&
		target.Object.Spec.Driver != domain.ObjectEndpointLocalMount
}

// NeedsStaging reports whether the provider must stage archives before transfer.
func (target BackupRepositoryTarget) NeedsStaging() bool {
	return target.IsPBS() || target.IsRemoteObject()
}

// NeedsSecrets reports whether dispatch must materialize an operation secret.
func (target BackupRepositoryTarget) NeedsSecrets() bool {
	if target.EncryptionRequired {
		return true
	}
	switch target.Driver {
	case domain.BackupRepositoryObject:
		return target.Object != nil && target.Object.CredentialKind != domain.ObjectEndpointCredentialNone
	case domain.BackupRepositoryPBS:
		return true
	default:
		return false
	}
}

// ClearSecrets detaches transient material from a durable request copy. It
// deliberately does not erase shared backing storage; the owner of the
// original injected secret must call BackupRepositorySecrets.Clear.
func (target *BackupRepositoryTarget) ClearSecrets() {
	if target == nil {
		return
	}
	target.Secrets = BackupRepositorySecrets{}
}

func (target BackupRepositoryTarget) validateSecrets() error {
	if target.EncryptionRequired != (len(target.Secrets.DataKey) != 0) ||
		len(target.Secrets.DataKey) != 0 && len(target.Secrets.DataKey) != 32 {
		return fmt.Errorf("Backup Repository data key is invalid")
	}
	switch target.Driver {
	case domain.BackupRepositoryProviderStorage:
		if target.Secrets.Object != nil || target.Secrets.PBS != nil {
			return fmt.Errorf("Provider Backup Repository has unexpected credentials")
		}
	case domain.BackupRepositoryObject:
		if target.Object == nil || target.Secrets.PBS != nil ||
			!validObjectRepositoryCredential(target.Object.CredentialKind, target.Secrets.Object) {
			return fmt.Errorf("Object Backup Repository credential is invalid")
		}
	case domain.BackupRepositoryPBS:
		if target.Secrets.Object != nil || target.Secrets.PBS == nil ||
			!pbsTokenIDPattern.MatchString(target.Secrets.PBS.TokenID) ||
			!boundedSecretText(target.Secrets.PBS.TokenSecret, 4096, false) {
			return fmt.Errorf("PBS Backup Repository credential is invalid")
		}
	default:
		return fmt.Errorf("Backup Repository driver is invalid")
	}
	return nil
}

func validObjectRepositoryCredential(kind domain.ObjectEndpointCredentialKind,
	credential *ObjectRepositoryCredential) bool {
	if kind == domain.ObjectEndpointCredentialNone {
		return credential == nil
	}
	if credential == nil || credential.Kind != kind {
		return false
	}
	unused := func(values ...string) bool {
		for _, value := range values {
			if value != "" {
				return false
			}
		}
		return true
	}
	switch kind {
	case domain.ObjectEndpointCredentialUsernamePassword:
		return boundedSecretText(credential.Username, 256, false) &&
			boundedSecretText(credential.Password, 4096, false) &&
			unused(credential.PrivateKey, credential.AccessKeyID,
				credential.SecretAccessKey, credential.SessionToken)
	case domain.ObjectEndpointCredentialSSHPrivateKey:
		return boundedSecretText(credential.Username, 64, false) &&
			boundedSecretText(credential.PrivateKey, 64<<10, true) &&
			unused(credential.Password, credential.AccessKeyID,
				credential.SecretAccessKey, credential.SessionToken)
	case domain.ObjectEndpointCredentialS3AccessKey:
		return boundedSecretText(credential.AccessKeyID, 1024, false) &&
			boundedSecretText(credential.SecretAccessKey, 4096, false) &&
			len(credential.SessionToken) <= 16<<10 &&
			!strings.ContainsAny(credential.SessionToken, "\x00\r\n") &&
			unused(credential.Username, credential.Password, credential.PrivateKey)
	default:
		return false
	}
}

func boundedSecretText(value string, maximum int, allowNewline bool) bool {
	if value == "" || len(value) > maximum || strings.ContainsRune(value, 0) {
		return false
	}
	return allowNewline || !strings.ContainsAny(value, "\r\n")
}

func (target BackupRepositoryTarget) validateIntent() error {
	if !nodeIdentifierPattern.MatchString(string(target.RepositoryID)) ||
		!nodeIdentifierPattern.MatchString(string(target.RepositoryRevisionID)) {
		return fmt.Errorf("Backup Repository identity is invalid")
	}
	if target.Secrets.DataKey != nil || target.Secrets.Object != nil || target.Secrets.PBS != nil {
		return fmt.Errorf("durable Backup Repository intent contains secrets")
	}
	switch target.Driver {
	case domain.BackupRepositoryProviderStorage:
		if target.Storage.Validate() != nil || target.Object != nil || target.PBS != nil {
			return fmt.Errorf("Provider Backup Repository is invalid")
		}
	case domain.BackupRepositoryObject:
		if target.Storage != (domain.StorageRef{}) || target.PVEStorage != "" ||
			target.NativeLocation != nil || target.Object == nil || target.PBS != nil ||
			target.Object.EndpointRevisionID == "" || !validObjectEndpointIntent(*target.Object) {
			return fmt.Errorf("Object Backup Repository is invalid")
		}
	case domain.BackupRepositoryPBS:
		if target.Storage != (domain.StorageRef{}) || target.PVEStorage != "" ||
			target.NativeLocation != nil || target.Object != nil || target.PBS == nil ||
			!validPBSRepositoryIntent(*target.PBS) {
			return fmt.Errorf("PBS Backup Repository is invalid")
		}
	default:
		return fmt.Errorf("Backup Repository driver is invalid")
	}
	return nil
}

func validObjectEndpointIntent(target ObjectRepositoryTarget) bool {
	spec := target.Spec
	policy := spec.Policy
	if policy.ConnectTimeoutSeconds < 5 || policy.ConnectTimeoutSeconds > 300 ||
		policy.IOTimeoutSeconds < 5 || policy.IOTimeoutSeconds > 3600 ||
		policy.MaxConcurrent == 0 || policy.MaxConcurrent > 32 ||
		policy.MaxObjectBytes < 1<<20 || policy.MaxObjectBytes > 1<<50 ||
		policy.BandwidthLimitBPS != 0 && policy.BandwidthLimitBPS < 64<<10 {
		return false
	}
	variants := 0
	for _, present := range []bool{spec.LocalMount != nil, spec.WebDAV != nil, spec.SFTP != nil,
		spec.FTPS != nil, spec.S3 != nil, spec.RsyncSSH != nil} {
		if present {
			variants++
		}
	}
	if variants != 1 {
		return false
	}
	switch spec.Driver {
	case domain.ObjectEndpointLocalMount:
		return target.CredentialKind == domain.ObjectEndpointCredentialNone &&
			spec.LocalMount != nil && spec.LocalMount.HostID > 0 &&
			spec.LocalMount.StorageLocationID != "" && target.NativeLocation != nil &&
			target.NativeLocation.Validate() == nil &&
			target.NativeLocation.LocationID == spec.LocalMount.StorageLocationID
	case domain.ObjectEndpointWebDAV:
		return target.CredentialKind == domain.ObjectEndpointCredentialUsernamePassword &&
			spec.WebDAV != nil && target.NativeLocation == nil &&
			validRemoteEndpoint(spec.WebDAV.Host, spec.WebDAV.Port, spec.WebDAV.Root) && spec.WebDAV.CAPEM != ""
	case domain.ObjectEndpointSFTP:
		return target.CredentialKind == domain.ObjectEndpointCredentialSSHPrivateKey &&
			spec.SFTP != nil && target.NativeLocation == nil &&
			validRemoteEndpoint(spec.SFTP.Host, spec.SFTP.Port, spec.SFTP.Root) && spec.SFTP.HostKey != ""
	case domain.ObjectEndpointFTPS:
		return target.CredentialKind == domain.ObjectEndpointCredentialUsernamePassword &&
			spec.FTPS != nil && target.NativeLocation == nil &&
			(spec.FTPS.TLSMode == domain.FTPSTLSExplicit || spec.FTPS.TLSMode == domain.FTPSTLSImplicit) &&
			validRemoteEndpoint(spec.FTPS.Host, spec.FTPS.Port, spec.FTPS.Root) && spec.FTPS.CAPEM != ""
	case domain.ObjectEndpointS3:
		return target.CredentialKind == domain.ObjectEndpointCredentialS3AccessKey &&
			spec.S3 != nil && target.NativeLocation == nil && validEndpointHost(spec.S3.Host) &&
			spec.S3.Port != 0 && spec.S3.Region != "" && spec.S3.Bucket != "" &&
			domain.ValidObjectPrefix(spec.S3.Prefix) && spec.S3.CAPEM != ""
	case domain.ObjectEndpointRsyncSSH:
		return target.CredentialKind == domain.ObjectEndpointCredentialSSHPrivateKey &&
			spec.RsyncSSH != nil && target.NativeLocation == nil &&
			validRemoteEndpoint(spec.RsyncSSH.Host, spec.RsyncSSH.Port, spec.RsyncSSH.Root) &&
			spec.RsyncSSH.Root != "/" && spec.RsyncSSH.HostKey != ""
	default:
		return false
	}
}

func validRemoteEndpoint(host string, port uint16, root string) bool {
	return validEndpointHost(host) && port != 0 && len(root) <= 1024 && strings.HasPrefix(root, "/") &&
		!strings.Contains(root, "//") && domain.ValidObjectPrefix(strings.TrimPrefix(root, "/"))
}

func validEndpointHost(host string) bool {
	return host != "" && len(host) <= 253 && host == strings.ToLower(host) &&
		!strings.ContainsAny(host, "\x00/\\@[] \t\r\n")
}

func validPBSRepositoryIntent(repository domain.PBSRepository) bool {
	validNamespace := repository.Namespace == "" ||
		len(strings.Split(repository.Namespace, "/")) <= 8
	return validEndpointHost(repository.Host) && repository.Port != 0 &&
		repository.Datastore != "" && len(repository.Datastore) <= 64 &&
		!strings.ContainsAny(repository.Datastore, "\x00/\\@ \t\r\n") &&
		domain.ValidObjectPrefix(repository.Namespace) && validNamespace &&
		digestPattern.MatchString(repository.Fingerprint)
}

func validPBSSnapshot(value string) bool {
	parts := strings.Split(value, "/")
	if len(parts) != 3 || parts[0] != "host" || !nodeIdentifierPattern.MatchString(parts[1]) {
		return false
	}
	stamp, err := time.Parse(time.RFC3339, parts[2])
	return err == nil && stamp.Location() == time.UTC && stamp.Format(time.RFC3339) == parts[2]
}

func validPBSArchive(value string) bool {
	return pbsArchivePattern.MatchString(value)
}
