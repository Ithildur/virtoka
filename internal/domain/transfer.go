package domain

import (
	"path"
	"strings"
	"time"
)

// DataTransferJournalRetention is the reconciliation grace period for
// terminal, keyless endpoint journals. It is shared by Node orphan cleanup and
// Panel cleanup expiry so neither side can retain or forget a journal earlier.
const DataTransferJournalRetention = 7 * 24 * time.Hour

// DataTransferID is the stable identity of one constrained large-object transfer.
type DataTransferID string

// DataTransferPurpose limits which protocol and endpoints may be opened.
type DataTransferPurpose string

const (
	DataTransferImageImport   DataTransferPurpose = "image_import"
	DataTransferBackupRead    DataTransferPurpose = "backup_read"
	DataTransferBackupWrite   DataTransferPurpose = "backup_write"
	DataTransferColdMigration DataTransferPurpose = "cold_migration"
)

// DataTransferEndpointKind identifies one side of a constrained transfer.
type DataTransferEndpointKind string

const (
	DataTransferEndpointHost                     DataTransferEndpointKind = "host"
	DataTransferEndpointCatalog                  DataTransferEndpointKind = "catalog"
	DataTransferEndpointBackupRepositoryRevision DataTransferEndpointKind = "backup_repository_revision"
)

// DataTransferEndpoint references an allowed Host, catalog, or repository.
// It is a transfer-local reference, not a configurable network endpoint.
type DataTransferEndpoint struct {
	Kind DataTransferEndpointKind `json:"kind"`
	ID   string                   `json:"id"`
}

// ObjectManifest binds a transfer to one immutable object and byte contract.
type ObjectManifest struct {
	ObjectID  string `json:"object_id"`
	SizeBytes Bytes  `json:"size_bytes"`
	Digest    string `json:"digest"`
	ChunkSize uint32 `json:"chunk_size"`
}

// ValidObjectKey reports whether a manifest key is a canonical relative object
// name. Drivers may prepend their fixed root, but may never reinterpret it as
// a URL, absolute path, remote syntax, or argv.
func ValidObjectKey(value string) bool {
	return value != "" && len(value) <= 1024 && !strings.HasPrefix(value, "/") &&
		portableObjectPath(value) && path.Clean(value) == value && value != "." &&
		value != ".." && !strings.HasPrefix(value, "../")
}

// ValidObjectPrefix reports whether value is a canonical portable directory
// prefix. The closed alphabet prevents URL, SSH remote, and shell syntax from
// acquiring a second meaning at a Driver boundary.
func ValidObjectPrefix(value string) bool {
	return value == "" || ValidObjectKey(value)
}

func portableObjectPath(value string) bool {
	for index := range len(value) {
		character := value[index]
		if character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' ||
			character >= '0' && character <= '9' || character == '.' || character == '_' ||
			character == '-' || character == '/' {
			continue
		}
		return false
	}
	return true
}

// DataTransferState is the durable state of a constrained data transfer.
type DataTransferState string

const (
	DataTransferStatePending      DataTransferState = "pending"
	DataTransferStateAuthorized   DataTransferState = "authorized"
	DataTransferStateTransferring DataTransferState = "transferring"
	DataTransferStateVerifying    DataTransferState = "verifying"
	DataTransferStateSucceeded    DataTransferState = "succeeded"
	DataTransferStateFailed       DataTransferState = "failed"
	DataTransferStateUncertain    DataTransferState = "uncertain"
	DataTransferStateExpired      DataTransferState = "expired"
)

// DataTransfer authorizes exactly one purpose-bound, size-limited object stream.
type DataTransfer struct {
	ID                     DataTransferID       `json:"id"`
	OperationID            OperationID          `json:"operation_id"`
	Purpose                DataTransferPurpose  `json:"purpose"`
	Source                 DataTransferEndpoint `json:"source"`
	Destination            DataTransferEndpoint `json:"destination"`
	Manifest               ObjectManifest       `json:"manifest"`
	SourceFingerprint      string               `json:"source_fingerprint,omitempty"`
	DestinationFingerprint string               `json:"destination_fingerprint,omitempty"`
	AuthorizationDigest    string               `json:"authorization_digest,omitempty"`
	State                  DataTransferState    `json:"state"`
	CommittedOffset        Bytes                `json:"committed_offset"`
	CreatedAt              time.Time            `json:"created_at"`
	ExpiresAt              time.Time            `json:"expires_at"`
	FinishedAt             *time.Time           `json:"finished_at,omitempty"`
}
