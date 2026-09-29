// Package provider defines the narrow error categories shared by Node Drivers.
package provider

import (
	"errors"
	"fmt"

	"github.com/Ithildur/virtoka/internal/outbound"
)

var (
	// ErrBackupPublish means the guest backup has finished, but publishing its
	// archive failed. It does not leave a running guest operation to reconcile.
	ErrBackupPublish = errors.New("backup publication failed")
	// ErrBackupCleanup means a failed publication may have left remote objects.
	ErrBackupCleanup = errors.New("backup publication cleanup failed")
	// ErrCapabilityMissing means the selected typed Driver does not implement the method.
	ErrCapabilityMissing = errors.New("provider capability is missing")
	// ErrInvalidTarget means a typed backend locator is malformed for this Driver.
	ErrInvalidTarget = errors.New("provider target is invalid")
	// ErrGuestTimezoneUnsupported means the requested timezone has no accepted Provider value.
	ErrGuestTimezoneUnsupported = errors.New("guest timezone is unsupported")
	// ErrOwnershipConflict means a Provider object or owned artifact no longer
	// matches the identity fixed by the Operation.
	ErrOwnershipConflict = errors.New("provider object identity conflicts")
	// ErrProviderUnavailable means safe reads may work but writes are currently forbidden.
	ErrProviderUnavailable = errors.New("provider is unavailable for writes")
	// ErrConfigChanged means the optimistic Provider revision or confirmed plan is stale.
	ErrConfigChanged = errors.New("provider configuration changed")
	// ErrWriteUncertain means a write or its resource cleanup lacks a confirmed
	// outcome. It takes precedence over any wrapped preflight rejection.
	ErrWriteUncertain = errors.New("provider write outcome is uncertain")
	// ErrProviderBusy means an explicit backend lock, pending change, or HA transition blocks the write.
	ErrProviderBusy = errors.New("provider resource is busy")
	// ErrSerialConsoleBusy means libvirt already has an exclusive serial session.
	ErrSerialConsoleBusy = errors.New("serial console is already in use")
	// ErrSerialConsoleUnavailable means the serial console could not be opened.
	ErrSerialConsoleUnavailable = errors.New("serial console could not be opened")
	// ErrNetworkChangeRolledBack means a Host network write failed after it
	// started, and the exact committed pre-change topology was restored.
	ErrNetworkChangeRolledBack = errors.New("provider network change was rolled back")
	// ErrCapacity means a fixed Provider-owned allocation range has no free value.
	ErrCapacity = errors.New("provider capacity is exhausted")
	// ErrSourceUnavailable means a bounded external content fetch completed no
	// provider write and may be retried through a fresh Operation.
	ErrSourceUnavailable = errors.New("content source is unavailable")
	// ErrSourceNotFound means the requested image object returned HTTP 404.
	ErrSourceNotFound = fmt.Errorf("%w: image object not found", ErrSourceUnavailable)
	// ErrContentInvalid means bytes did not satisfy the immutable manifest or
	// supported image-format policy.
	ErrContentInvalid = errors.New("content is invalid")
)

// ImageDownloadError maps a failed image fetch to its bounded journal cause.
func ImageDownloadError(err error) error {
	if errors.Is(err, outbound.ErrDownloadNotFound) {
		return ErrSourceNotFound
	}
	return ErrSourceUnavailable
}
