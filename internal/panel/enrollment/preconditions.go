package enrollment

import (
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

var (
	// ErrPairingActive prevents SSH installation while manual pairing is open.
	ErrPairingActive = fmt.Errorf("%w: manual pairing is active for this Host", store.ErrConflict)
	// ErrHostEnrolled prevents replacing an enrolled Node through initial installation.
	ErrHostEnrolled = fmt.Errorf("%w: Host is already enrolled", store.ErrConflict)
	// ErrHostRemoved prevents reusing a removed Host record for enrollment.
	ErrHostRemoved = fmt.Errorf("%w: Host has been removed", store.ErrConflict)
	// ErrHostKeyUnconfirmed prevents sending credentials before verifying the SSH key.
	ErrHostKeyUnconfirmed = fmt.Errorf("%w: Host SSH key is not confirmed", store.ErrConflict)
)

// ValidateSSHEnrollment checks Host state before accepting a root credential.
func ValidateSSHEnrollment(host domain.Host) error {
	if host.Lifecycle == domain.HostLifecycleRemoved {
		return ErrHostRemoved
	}
	if host.Lifecycle != domain.HostLifecyclePending || host.InstallationID != "" {
		return ErrHostEnrolled
	}
	if host.HostKeyState != domain.HostKeyConfirmed || host.SSHHostKey == "" {
		return ErrHostKeyUnconfirmed
	}
	return nil
}
