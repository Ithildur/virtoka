package nodeproto

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// DataTransferRole fixes whether a Node reads or writes the one authorized
// object. A request can never ask one Node to select both endpoints.
type DataTransferRole string

const (
	DataTransferSource      DataTransferRole = "source"
	DataTransferDestination DataTransferRole = "destination"
)

// NativeDataTransferObjectKind identifies the Native object classes that a
// cold migration may stream.
type NativeDataTransferObjectKind string

const (
	NativeDataTransferVolume NativeDataTransferObjectKind = "volume"
	NativeDataTransferNVRAM  NativeDataTransferObjectKind = "nvram"
	NativeDataTransferTPM    NativeDataTransferObjectKind = "tpm"
)

// NativeDataTransferObject identifies one platform-generated volume inside a
// verified StorageLocation or one domain NVRAM object. Native volume paths are
// relative to the administrator-selected root.
type NativeDataTransferObject struct {
	Kind        NativeDataTransferObjectKind `json:"kind"`
	Location    *NativeStorageTarget         `json:"location,omitempty"`
	ObjectPath  string                       `json:"object_path"`
	DomainUUID  string                       `json:"domain_uuid,omitempty"`
	OperationID domain.OperationID           `json:"operation_id,omitempty"`
	Generation  uint64                       `json:"generation,omitempty"`
	SourceType  string                       `json:"source_type,omitempty"`
}

func (object NativeDataTransferObject) Validate() error {
	switch object.Kind {
	case NativeDataTransferVolume:
		if object.Location == nil || object.Location.Validate() != nil ||
			!nativeObjectPattern.MatchString(object.ObjectPath) || object.DomainUUID != "" ||
			object.OperationID != "" || object.Generation != 0 || object.SourceType != "" {
			return fmt.Errorf("Native DataTransfer Volume is invalid")
		}
	case NativeDataTransferNVRAM:
		if object.Location != nil || !nativeUUIDPattern.MatchString(object.DomainUUID) ||
			object.ObjectPath != "nvram" || object.OperationID != "" ||
			object.Generation != 0 || object.SourceType != "" {
			return fmt.Errorf("Native DataTransfer NVRAM is invalid")
		}
	case NativeDataTransferTPM:
		if object.Location != nil || !nativeUUIDPattern.MatchString(object.DomainUUID) ||
			object.ObjectPath != "tpm" || !nodeIdentifierPattern.MatchString(string(object.OperationID)) ||
			object.Generation == 0 || (object.SourceType != "file" && object.SourceType != "dir") {
			return fmt.Errorf("Native DataTransfer TPM state is invalid")
		}
	default:
		return fmt.Errorf("Native DataTransfer object kind is invalid")
	}
	return nil
}

// PVEDataTransferObjectKind identifies an operation-owned PVE migration spool.
// The Node derives its local path from these stable identities; neither the
// Manager nor a peer Node can provide a filesystem path.
type PVEDataTransferObjectKind string

const (
	PVEDataTransferDisk  PVEDataTransferObjectKind = "disk"
	PVEDataTransferNVRAM PVEDataTransferObjectKind = "nvram"
)

// PVEDataTransferObject identifies one exact source or destination spool. A
// PVE Driver creates it only after verifying the stopped guest or the reserved
// destination VMID; the generic data plane merely streams the fixed bytes.
type PVEDataTransferObject struct {
	Kind        PVEDataTransferObjectKind `json:"kind"`
	OperationID domain.OperationID        `json:"operation_id"`
	ObjectID    string                    `json:"object_id"`
	Generation  uint64                    `json:"generation"`
}

// Validate rejects path-shaped or caller-selected PVE transfer identities.
func (object PVEDataTransferObject) Validate() error {
	if (object.Kind != PVEDataTransferDisk && object.Kind != PVEDataTransferNVRAM) ||
		!nodeIdentifierPattern.MatchString(string(object.OperationID)) ||
		!nodeIdentifierPattern.MatchString(object.ObjectID) || object.Generation == 0 {
		return fmt.Errorf("PVE DataTransfer object is invalid")
	}
	if object.Kind == PVEDataTransferNVRAM && object.ObjectID != "nvram" {
		return fmt.Errorf("PVE NVRAM DataTransfer object is invalid")
	}
	return nil
}

// DataTransferObject is the Provider-discriminated local object resolved by
// one Node. Exactly one body is present; adding PVE here keeps the transport
// generic without pretending that PVE storage and Native locations share an
// identity model.
type DataTransferObject struct {
	Native *NativeDataTransferObject `json:"native,omitempty"`
	PVE    *PVEDataTransferObject    `json:"pve,omitempty"`
}

// Validate checks the exact Provider object union.
func (object DataTransferObject) Validate() error {
	if (object.Native == nil) == (object.PVE == nil) {
		return fmt.Errorf("DataTransfer object must contain exactly one Provider body")
	}
	if object.Native != nil {
		return object.Native.Validate()
	}
	return object.PVE.Validate()
}

// DataTransferIdentity is the exact common contract pinned on both Nodes.
type DataTransferIdentity struct {
	TransferID        domain.DataTransferID `json:"transfer_id"`
	OperationID       domain.OperationID    `json:"operation_id"`
	SourceHostID      domain.HostID         `json:"source_host_id"`
	DestinationHostID domain.HostID         `json:"destination_host_id"`
	Manifest          domain.ObjectManifest `json:"manifest"`
	ExpiresAt         time.Time             `json:"expires_at"`
}

func (identity DataTransferIdentity) Validate() error {
	if !nodeIdentifierPattern.MatchString(string(identity.TransferID)) ||
		!nodeIdentifierPattern.MatchString(string(identity.OperationID)) ||
		identity.SourceHostID <= 0 || identity.DestinationHostID <= 0 ||
		identity.SourceHostID == identity.DestinationHostID ||
		!nodeIdentifierPattern.MatchString(identity.Manifest.ObjectID) ||
		identity.Manifest.SizeBytes == 0 || !digestPattern.MatchString(identity.Manifest.Digest) ||
		identity.Manifest.ChunkSize < 64<<10 || identity.Manifest.ChunkSize > 16<<20 ||
		identity.Manifest.ChunkSize&(identity.Manifest.ChunkSize-1) != 0 ||
		identity.ExpiresAt.IsZero() {
		return fmt.Errorf("DataTransfer identity is invalid")
	}
	return nil
}

// DataTransferPrepareRequest creates or reopens one root-owned ephemeral
// endpoint. The local storage object is resolved only by the fixed Driver.
type DataTransferPrepareRequest struct {
	Identity DataTransferIdentity     `json:"identity"`
	Role     DataTransferRole         `json:"role"`
	Native   NativeDataTransferObject `json:"native,omitempty"`
	PVE      *PVEDataTransferObject   `json:"pve,omitempty"`
}

func (request DataTransferPrepareRequest) Validate() error {
	nativePresent := request.Native != (NativeDataTransferObject{})
	if request.Identity.Validate() != nil || nativePresent == (request.PVE != nil) ||
		request.Object().Validate() != nil ||
		(request.Role != DataTransferSource && request.Role != DataTransferDestination) {
		return fmt.Errorf("DataTransfer prepare request is invalid")
	}
	return nil
}

// Object returns the generic resolver input while retaining the v1 Native
// field spelling on the wire for existing same-Provider migrations.
func (request DataTransferPrepareRequest) Object() DataTransferObject {
	if request.PVE != nil {
		object := *request.PVE
		return DataTransferObject{PVE: &object}
	}
	object := request.Native
	return DataTransferObject{Native: &object}
}

// DataTransferPrepareResponse exposes only the ephemeral public-key
// fingerprint and the fixed listener port selected by Node configuration.
type DataTransferPrepareResponse struct {
	TransferID      domain.DataTransferID    `json:"transfer_id"`
	Role            DataTransferRole         `json:"role"`
	Fingerprint     string                   `json:"fingerprint"`
	ListenerPort    uint16                   `json:"listener_port,omitempty"`
	CommittedOffset domain.Bytes             `json:"committed_offset"`
	State           domain.DataTransferState `json:"state"`
}

func (response DataTransferPrepareResponse) Validate() error {
	if !nodeIdentifierPattern.MatchString(string(response.TransferID)) ||
		(response.Role != DataTransferSource && response.Role != DataTransferDestination) ||
		!digestPattern.MatchString(response.Fingerprint) ||
		response.Role == DataTransferSource && response.ListenerPort != 0 ||
		response.Role == DataTransferDestination && response.ListenerPort == 0 ||
		!validNodeTransferState(response.State) {
		return fmt.Errorf("DataTransfer prepare response is invalid")
	}
	return nil
}

// DataTransferAuthorizeRequest binds the local endpoint to the peer public
// key and common authorization digest. Only a source receives the registered
// destination address; the destination listener itself is fixed locally.
type DataTransferAuthorizeRequest struct {
	Identity            DataTransferIdentity `json:"identity"`
	Role                DataTransferRole     `json:"role"`
	PeerFingerprint     string               `json:"peer_fingerprint"`
	AuthorizationDigest string               `json:"authorization_digest"`
	PeerAddress         string               `json:"peer_address,omitempty"`
}

func (request DataTransferAuthorizeRequest) Validate() error {
	if request.Identity.Validate() != nil || !digestPattern.MatchString(request.PeerFingerprint) ||
		!digestPattern.MatchString(request.AuthorizationDigest) ||
		(request.Role != DataTransferSource && request.Role != DataTransferDestination) {
		return fmt.Errorf("DataTransfer authorization is invalid")
	}
	if request.Role == DataTransferDestination {
		if request.PeerAddress != "" {
			return fmt.Errorf("destination cannot select a peer address")
		}
		return nil
	}
	host, port, err := net.SplitHostPort(request.PeerAddress)
	if err != nil || host == "" || len(host) > 253 || port == "" {
		return fmt.Errorf("source DataTransfer peer address is invalid")
	}
	value, err := strconv.ParseUint(port, 10, 16)
	if err != nil || value == 0 || strings.ContainsAny(host, "/\\\x00\r\n") {
		return fmt.Errorf("source DataTransfer peer address is invalid")
	}
	return nil
}

// DataTransferRef selects an already prepared endpoint only by stable ID.
type DataTransferRef struct {
	TransferID  domain.DataTransferID `json:"transfer_id"`
	OperationID domain.OperationID    `json:"operation_id"`
}

func (request DataTransferRef) Validate() error {
	if !nodeIdentifierPattern.MatchString(string(request.TransferID)) ||
		!nodeIdentifierPattern.MatchString(string(request.OperationID)) {
		return fmt.Errorf("DataTransfer ID is invalid")
	}
	return nil
}

// DataTransferStatus is a secret-free durable endpoint fact.
type DataTransferStatus struct {
	TransferID      domain.DataTransferID    `json:"transfer_id"`
	Role            DataTransferRole         `json:"role"`
	State           domain.DataTransferState `json:"state"`
	CommittedOffset domain.Bytes             `json:"committed_offset"`
	ErrorCode       string                   `json:"error_code,omitempty"`
	UpdatedAt       time.Time                `json:"updated_at"`
}

// Terminal source errors reported by the Node and surfaced in migration tasks.
const (
	DataTransferSourceUnreadable = "source_object_unreadable"
	DataTransferSourceTruncated  = "source_object_truncated"
)

func (status DataTransferStatus) Validate() error {
	if !nodeIdentifierPattern.MatchString(string(status.TransferID)) ||
		(status.Role != DataTransferSource && status.Role != DataTransferDestination) ||
		!validNodeTransferState(status.State) || status.UpdatedAt.IsZero() ||
		(status.ErrorCode != "" && !nodeIdentifierPattern.MatchString(status.ErrorCode)) {
		return fmt.Errorf("DataTransfer status is invalid")
	}
	return nil
}

// DataTransferAuthorizationDigest binds both ephemeral keys to the common
// object contract. It is not a secret and cannot authorize a different object.
func DataTransferAuthorizationDigest(identity DataTransferIdentity, sourceFingerprint,
	destinationFingerprint string) (string, error) {
	if identity.Validate() != nil || !digestPattern.MatchString(sourceFingerprint) ||
		!digestPattern.MatchString(destinationFingerprint) {
		return "", fmt.Errorf("DataTransfer authorization input is invalid")
	}
	payload, err := json.Marshal(struct {
		Protocol               string               `json:"protocol"`
		Identity               DataTransferIdentity `json:"identity"`
		SourceFingerprint      string               `json:"source_fingerprint"`
		DestinationFingerprint string               `json:"destination_fingerprint"`
	}{"data-transfer-v1", identity, sourceFingerprint, destinationFingerprint})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(payload)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

func validNodeTransferState(state domain.DataTransferState) bool {
	switch state {
	case domain.DataTransferStatePending, domain.DataTransferStateAuthorized,
		domain.DataTransferStateTransferring, domain.DataTransferStateVerifying,
		domain.DataTransferStateSucceeded, domain.DataTransferStateFailed,
		domain.DataTransferStateUncertain, domain.DataTransferStateExpired:
		return true
	default:
		return false
	}
}
