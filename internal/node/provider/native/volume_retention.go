package native

import (
	"context"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// InspectVolumeRetention reads only. It never deletes, attaches or rewrites a disk.
func (driver *Driver) InspectVolumeRetention(ctx context.Context, request nodeproto.ServerVolumeChangeRequest) (nodeproto.VolumeRetention, error) {
	var review nodeproto.VolumeRetention
	if request.Validate() != nil || request.Target.Native == nil ||
		request.Change != domain.VolumeCreateAttach && request.Change != domain.VolumeDelete {
		return review, provider.ErrInvalidTarget
	}
	err := driver.backend.Do(ctx, func(session Session) error {
		ref, config, err := managedDomain(session, request.Target, request.Operation.BindingGeneration)
		if err != nil {
			return err
		}
		power, err := session.DomainState(ref)
		if err != nil {
			return err
		}
		if power != domain.PowerStateStopped {
			return provider.ErrProviderBusy
		}
		digest, err := configurationDigest(config)
		if err != nil {
			return err
		}
		if digest != request.ExpectedProviderDigest || !nativeVolumeIdentityAbsent(config, request.VolumeID, request.ObjectID) {
			return provider.ErrConfigChanged
		}
		if _, err := driver.verifiedRuntimeVolume(ctx, request); err != nil {
			return err
		}
		fact, err := driver.readNativeVolumeFact(ctx, request.VolumeID, *request.NativeLocation, request.ObjectID)
		if err != nil {
			return err
		}
		review = nodeproto.VolumeRetention{Object: fact, DeviceIndex: request.DeviceIndex, Change: request.Change,
			DeleteMode: request.DeleteMode, ConfigurationDigest: digest, CapturedAt: time.Now().UTC()}
		review.EvidenceDigest, err = review.Digest(request.Operation.InputDigest)
		return err
	})
	return review, err
}
