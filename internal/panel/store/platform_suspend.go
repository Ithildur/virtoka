package store

import (
	"context"

	"github.com/Ithildur/virtoka/internal/domain"
)

// A suspension operation changes only backend startup policy and power. Its
// verified policy readback advances the configuration revision before inventory
// performs the ordinary drift comparison.
func (tx *PlatformTx) acceptSuspensionObservation(ctx context.Context, binding domain.ServerBinding, inventory InventorySnapshot) error {
	var revision string
	if binding.Native != nil && inventory.Native != nil {
		for _, guest := range inventory.Native.Domains {
			if guest.DomainUUID == binding.Native.DomainUUID && guest.Marker != nil &&
				guest.Marker.ServerID == binding.ServerID && guest.Marker.Generation == binding.Generation &&
				guest.Marker.IncarnationID == binding.IncarnationID {
				revision = guest.ConfigurationDigest
			}
		}
	} else if binding.PVE != nil && inventory.PVE != nil {
		for _, guest := range inventory.PVE.Guests {
			if guest.Type == binding.PVE.GuestType && guest.VMID == binding.PVE.VMID {
				revision = guest.ConfigurationDigest
			}
		}
	}
	if revision == "" {
		return nil
	}
	_, err := tx.rw.ExecContext(ctx, `UPDATE observed_servers SET provider_revision = ? WHERE server_id = ? AND binding_generation = ?`, revision, binding.ServerID, binding.Generation)
	return err
}
