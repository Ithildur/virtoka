package store

import (
	"context"

	"github.com/Ithildur/virtoka/internal/domain"
)

// NativeResourceAccess is the target-specific write surface derived from the
// current immutable Native configuration. It deliberately exposes only
// booleans; compatibility reasons and Provider device facts stay in the
// administrator configuration boundary.
type NativeResourceAccess struct {
	VolumeCreate bool
	Volumes      map[string]NativeVolumeAccess
	NICCreate    bool
	NICs         map[domain.NICID]NativeNICAccess
	MediaMount   bool
	Media        map[string]NativeMediaAccess
}

type NativeVolumeAccess struct {
	Grow   bool
	Attach bool
	Detach bool
	Delete bool
}

type NativeNICAccess struct {
	Update bool
	Delete bool
}

type NativeMediaAccess struct {
	Eject bool
}

// NativeServerResourceAccess resolves exact component capabilities without
// treating one preserved-only device as a VM-wide legacy mode.
func (s *Platform) NativeServerResourceAccess(ctx context.Context,
	serverID domain.ServerID) (NativeResourceAccess, error) {
	state, err := s.NativeConfigState(ctx, serverID)
	if err != nil {
		return NativeResourceAccess{}, err
	}
	volumes, err := s.ListServerVolumes(ctx, serverID)
	if err != nil {
		return NativeResourceAccess{}, err
	}
	nics, err := s.ListServerNICs(ctx, serverID)
	if err != nil {
		return NativeResourceAccess{}, err
	}
	media, err := s.ListServerMedia(ctx, serverID)
	if err != nil {
		return NativeResourceAccess{}, err
	}
	access := NativeResourceAccess{
		Volumes: make(map[string]NativeVolumeAccess, len(volumes)),
		NICs:    make(map[domain.NICID]NativeNICAccess, len(nics)),
		Media:   make(map[string]NativeMediaAccess, len(media)),
	}

	usedVolumeDevices := make(map[uint8]struct{}, len(volumes))
	for _, volume := range volumes {
		usedVolumeDevices[volume.DeviceIndex] = struct{}{}
		attachment, attached := nativeDiskAttachment(state.Committed.Config, volume.ID)
		item := NativeVolumeAccess{
			Grow: volume.Lifecycle == domain.VolumeLifecycleActive &&
				(volume.Role == "system" || volume.Role == "data") && attached,
			Delete: volume.Role == "data" && volume.Lifecycle == domain.VolumeLifecycleDetached,
		}
		if volume.Role == "data" {
			item.Detach = volume.Lifecycle == domain.VolumeLifecycleActive && attached &&
				attachment.Management.Level != domain.NativeManagementPreservedOnly
			if volume.Lifecycle == domain.VolumeLifecycleDetached {
				previous, previousErr := previousNativeDiskAttachmentFrom(ctx, s.db, serverID, volume.ID)
				if previousErr == nil && previous.Management.Level != domain.NativeManagementPreservedOnly {
					_, attachErr := state.Committed.Config.WithDiskAttachment(previous, true)
					item.Attach = attachErr == nil
				}
			}
		}
		access.Volumes[volume.ID] = item
	}
	for index := uint8(1); index <= 15; index++ {
		if _, used := usedVolumeDevices[index]; used {
			continue
		}
		_, err := state.Committed.Config.NewDataDiskAttachment("volume_capability", index, "qcow2")
		access.VolumeCreate = err == nil
		break
	}

	usedNICDevices := make(map[uint8]struct{}, len(nics))
	seedManageable := nativeNICSeedManageable(state.Committed.Config)
	for _, detail := range nics {
		usedNICDevices[detail.NIC.DeviceIndex] = struct{}{}
		attachment, exists := nativeNICAttachment(state.Committed.Config, detail.NIC.ID)
		writable := exists && attachment.Management.Level != domain.NativeManagementPreservedOnly
		access.NICs[detail.NIC.ID] = NativeNICAccess{
			Update: writable,
			Delete: writable && len(nics) > 1,
		}
	}
	for index := uint8(0); seedManageable && index < 8; index++ {
		if _, used := usedNICDevices[index]; used {
			continue
		}
		access.NICCreate = state.Committed.Config.CanAddNIC(index)
		break
	}

	for slot := uint8(0); slot < 4; slot++ {
		if _, exists := nativeMediaAttachment(state.Committed.Config, slot); exists {
			continue
		}
		if _, err := state.Committed.Config.NewMediaAttachment(slot,
			"location_capability", "media-capability.iso"); err == nil {
			access.MediaMount = true
			break
		}
	}
	for _, assignment := range media {
		attachment, exists := nativeMediaAttachment(state.Committed.Config, assignment.Slot)
		access.Media[assignment.AssignmentID] = NativeMediaAccess{Eject: exists &&
			attachment.Management.Level != domain.NativeManagementPreservedOnly}
	}
	return access, nil
}
