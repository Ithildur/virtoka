package nodeproto

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// LiveMigrationTunnelRole fixes which side may listen on the externally
// reachable, session-bound mTLS ports. Only the destination listens publicly.
type LiveMigrationTunnelRole string

const (
	LiveMigrationTunnelSource      LiveMigrationTunnelRole = "source"
	LiveMigrationTunnelDestination LiveMigrationTunnelRole = "destination"
)

// LiveMigrationTunnelSpec is the small immutable identity shared by both
// endpoint journals. It deliberately excludes libvirt cookies and definitions.
type LiveMigrationTunnelSpec struct {
	SessionID         domain.LiveMigrationSessionID `json:"session_id"`
	OperationID       domain.OperationID            `json:"operation_id"`
	Mode              domain.MigrationMode          `json:"mode"`
	SourceHostID      domain.HostID                 `json:"source_host_id"`
	DestinationHostID domain.HostID                 `json:"destination_host_id"`
	CloudInitVolumeID string                        `json:"cloud_init_volume_id,omitempty"`
	ExpiresAt         time.Time                     `json:"expires_at"`
}

func (spec LiveMigrationTunnelSpec) Validate() error {
	if !nodeIdentifierPattern.MatchString(string(spec.SessionID)) ||
		!nodeIdentifierPattern.MatchString(string(spec.OperationID)) ||
		spec.CloudInitVolumeID != "" && !nodeIdentifierPattern.MatchString(spec.CloudInitVolumeID) ||
		spec.Mode != domain.MigrationHybrid ||
		spec.SourceHostID <= 0 || spec.DestinationHostID <= 0 ||
		spec.SourceHostID == spec.DestinationHostID || spec.ExpiresAt.IsZero() {
		return fmt.Errorf("Live migration tunnel identity is invalid")
	}
	return nil
}

// LiveMigrationTunnelEndpoint is public endpoint material exchanged through
// the authenticated control lane. The corresponding private key is Node-local.
type LiveMigrationTunnelEndpoint struct {
	Spec           LiveMigrationTunnelSpec `json:"spec"`
	HostID         domain.HostID           `json:"host_id"`
	Role           LiveMigrationTunnelRole `json:"role"`
	CertificatePEM []byte                  `json:"certificate_pem"`
	Fingerprint    string                  `json:"fingerprint"`
	MemoryPort     uint16                  `json:"memory_port,omitempty"`
	DiskPort       uint16                  `json:"disk_port,omitempty"`
}

func (endpoint LiveMigrationTunnelEndpoint) Validate() error {
	if endpoint.Spec.Validate() != nil ||
		(endpoint.Role != LiveMigrationTunnelSource && endpoint.Role != LiveMigrationTunnelDestination) ||
		endpoint.HostID <= 0 || len(endpoint.CertificatePEM) == 0 || len(endpoint.CertificatePEM) > 16<<10 ||
		!digestPattern.MatchString(endpoint.Fingerprint) {
		return fmt.Errorf("Live migration tunnel endpoint is invalid")
	}
	wantedHost := endpoint.Spec.SourceHostID
	if endpoint.Role == LiveMigrationTunnelDestination {
		wantedHost = endpoint.Spec.DestinationHostID
	}
	if endpoint.HostID != wantedHost ||
		endpoint.Role == LiveMigrationTunnelSource && (endpoint.MemoryPort != 0 || endpoint.DiskPort != 0) ||
		endpoint.Role == LiveMigrationTunnelDestination && (endpoint.MemoryPort == 0 || endpoint.DiskPort == 0) ||
		endpoint.MemoryPort != 0 && endpoint.MemoryPort == endpoint.DiskPort {
		return fmt.Errorf("Live migration tunnel endpoint role is invalid")
	}
	block, rest := pem.Decode(endpoint.CertificatePEM)
	if block == nil || block.Type != "CERTIFICATE" || len(rest) != 0 {
		return fmt.Errorf("Live migration tunnel certificate is invalid")
	}
	certificate, err := x509.ParseCertificate(block.Bytes)
	if err != nil || certificate.PublicKeyAlgorithm != x509.Ed25519 ||
		certificate.CheckSignature(certificate.SignatureAlgorithm,
			certificate.RawTBSCertificate, certificate.Signature) != nil ||
		certificate.NotAfter.Before(endpoint.Spec.ExpiresAt) ||
		certificate.NotBefore.After(time.Now().UTC().Add(time.Minute)) {
		return fmt.Errorf("Live migration tunnel certificate is invalid")
	}
	if _, ok := certificate.PublicKey.(ed25519.PublicKey); !ok {
		return fmt.Errorf("Live migration tunnel certificate key is invalid")
	}
	fingerprint := sha256.Sum256(certificate.Raw)
	if endpoint.Fingerprint != "sha256:"+hex.EncodeToString(fingerprint[:]) {
		return fmt.Errorf("Live migration tunnel certificate fingerprint differs")
	}
	return nil
}

type LiveMigrationTunnelPrepareRequest struct {
	Spec LiveMigrationTunnelSpec `json:"spec"`
	Role LiveMigrationTunnelRole `json:"role"`
}

func (request LiveMigrationTunnelPrepareRequest) Validate() error {
	if request.Spec.Validate() != nil ||
		request.Role != LiveMigrationTunnelSource && request.Role != LiveMigrationTunnelDestination {
		return fmt.Errorf("Live migration tunnel preparation is invalid")
	}
	return nil
}

// LiveMigrationTunnelAuthorization is the complete control-plane exchange.
// The digest is persisted centrally; certificates remain public Node facts.
type LiveMigrationTunnelAuthorization struct {
	Spec               LiveMigrationTunnelSpec     `json:"spec"`
	Source             LiveMigrationTunnelEndpoint `json:"source"`
	Destination        LiveMigrationTunnelEndpoint `json:"destination"`
	DestinationAddress string                      `json:"destination_address"`
	Digest             string                      `json:"digest"`
}

// LiveMigrationTunnelAuthorizeRequest installs one complete Manager-selected
// exchange on the indicated endpoint. It cannot select a local forwarding
// target; those are supplied only by the local libvirt phase adapter.
type LiveMigrationTunnelAuthorizeRequest struct {
	Role          LiveMigrationTunnelRole          `json:"role"`
	Authorization LiveMigrationTunnelAuthorization `json:"authorization"`
}

type LiveMigrationTunnelAuthorizeResult struct {
	AuthorizationDigest string `json:"authorization_digest"`
}

func (result LiveMigrationTunnelAuthorizeResult) Validate(
	authorization LiveMigrationTunnelAuthorization) error {
	if authorization.Validate() != nil || result.AuthorizationDigest != authorization.Digest {
		return fmt.Errorf("Live migration tunnel authorization result is invalid")
	}
	return nil
}

func (request LiveMigrationTunnelAuthorizeRequest) Validate() error {
	if request.Authorization.Validate() != nil ||
		request.Role != LiveMigrationTunnelSource && request.Role != LiveMigrationTunnelDestination {
		return fmt.Errorf("Live migration tunnel authorization is invalid")
	}
	return nil
}

func (authorization LiveMigrationTunnelAuthorization) Validate() error {
	if authorization.Spec.Validate() != nil || authorization.Source.Validate() != nil ||
		authorization.Destination.Validate() != nil ||
		authorization.Source.Role != LiveMigrationTunnelSource ||
		authorization.Destination.Role != LiveMigrationTunnelDestination ||
		!authorization.Spec.Equal(authorization.Source.Spec) ||
		!authorization.Spec.Equal(authorization.Destination.Spec) ||
		!validLiveMigrationHost(authorization.DestinationAddress) ||
		!digestPattern.MatchString(authorization.Digest) {
		return fmt.Errorf("Live migration tunnel authorization is invalid")
	}
	digest, err := LiveMigrationAuthorizationDigest(authorization.Spec,
		authorization.Source, authorization.Destination, authorization.DestinationAddress)
	if err != nil || digest != authorization.Digest {
		return fmt.Errorf("Live migration tunnel authorization digest differs")
	}
	return nil
}

// LiveMigrationAuthorizationDigest binds both short-lived certificates, the
// selected destination address and ports, and the immutable session identity.
func LiveMigrationAuthorizationDigest(spec LiveMigrationTunnelSpec, source,
	destination LiveMigrationTunnelEndpoint, destinationAddress string) (string, error) {
	if spec.Validate() != nil || source.Validate() != nil || destination.Validate() != nil ||
		source.Role != LiveMigrationTunnelSource || destination.Role != LiveMigrationTunnelDestination ||
		!spec.Equal(source.Spec) ||
		!spec.Equal(destination.Spec) ||
		!validLiveMigrationHost(destinationAddress) {
		return "", fmt.Errorf("Live migration authorization input is invalid")
	}
	payload := struct {
		Spec                   LiveMigrationTunnelSpec `json:"spec"`
		SourceFingerprint      string                  `json:"source_fingerprint"`
		DestinationFingerprint string                  `json:"destination_fingerprint"`
		DestinationAddress     string                  `json:"destination_address"`
		MemoryPort             uint16                  `json:"memory_port"`
		DiskPort               uint16                  `json:"disk_port,omitempty"`
	}{spec, source.Fingerprint, destination.Fingerprint, destinationAddress,
		destination.MemoryPort, destination.DiskPort}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

// Equal compares the authorized session and its optional read-only disk.
func (left LiveMigrationTunnelSpec) Equal(right LiveMigrationTunnelSpec) bool {
	return left.SessionID == right.SessionID && left.OperationID == right.OperationID &&
		left.CloudInitVolumeID == right.CloudInitVolumeID && left.Mode == right.Mode && left.SourceHostID == right.SourceHostID &&
		left.DestinationHostID == right.DestinationHostID && left.ExpiresAt.Equal(right.ExpiresAt)
}

var liveMigrationHostLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)

func validLiveMigrationHost(value string) bool {
	if value == "" || strings.TrimSpace(value) != value || len(value) > 253 ||
		strings.ContainsAny(value, "/@?#:") {
		if address, err := netip.ParseAddr(value); err == nil {
			return address.String() == value
		}
		return false
	}
	if address, err := netip.ParseAddr(value); err == nil {
		return address.String() == value
	}
	for _, label := range strings.Split(strings.ToLower(value), ".") {
		if !liveMigrationHostLabel.MatchString(label) {
			return false
		}
	}
	return strings.ToLower(value) == value
}
