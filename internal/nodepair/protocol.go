// Package nodepair defines the small public exchange used to bootstrap an
// outbound-only Node control identity.
package nodepair

import (
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// Purpose is a real administrator action, not a workflow state.
type Purpose string

const (
	PurposeEnroll        Purpose = "enroll"
	PurposeControlRepair Purpose = "control_repair"
)

// IdentityRequest is the public, code-authorized CSR exchange.
type IdentityRequest struct {
	HostID         domain.HostID      `json:"host_id"`
	Purpose        Purpose            `json:"purpose"`
	Code           string             `json:"code"`
	InstallationID string             `json:"installation_id"`
	Profile        domain.NodeProfile `json:"profile"`
	Architecture   string             `json:"architecture"`
	ReleaseDigest  string             `json:"release_digest"`
	CSR            []byte             `json:"csr"`
}

// Identity contains only the public certificate issued for a Node-owned key.
type Identity struct {
	Certificate    []byte    `json:"certificate"`
	Fingerprint    string    `json:"fingerprint"`
	KeyFingerprint string    `json:"key_fingerprint"`
	ExpiresAt      time.Time `json:"expires_at"`
}

// Completion asks Panel to prove the exact outbound mTLS connection before
// committing enrollment or repair.
type Completion struct {
	HostID         domain.HostID      `json:"host_id"`
	Purpose        Purpose            `json:"purpose"`
	Code           string             `json:"code"`
	InstallationID string             `json:"installation_id"`
	Profile        domain.NodeProfile `json:"profile"`
	Architecture   string             `json:"architecture"`
	ReleaseDigest  string             `json:"release_digest"`
	Fingerprint    string             `json:"fingerprint"`
}
