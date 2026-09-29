package native

import (
	"context"
	"errors"
	"os"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// ObserveLifecycle reads the exact domain and the destroy intent's owned volumes.
func (driver *Driver) ObserveLifecycle(ctx context.Context, request nodeproto.LifecycleRequest) (nodeproto.LifecycleObservation, error) {
	observation := nodeproto.LifecycleObservation{Power: domain.PowerStateUnknown,
		Tasks: []nodeproto.LifecycleTask{}, RemainingVolumes: []string{}}
	if request.Target.Validate() != nil || request.Target.Native == nil || request.Operation.BindingGeneration == 0 {
		return observation, provider.ErrInvalidTarget
	}
	err := driver.backend.Do(ctx, func(session Session) error {
		domains, err := session.Domains()
		if err != nil {
			return err
		}
		for _, ref := range domains {
			if ref.UUID != request.Target.Native.DomainUUID {
				continue
			}
			_, config, err := managedDomain(session, request.Target, request.Operation.BindingGeneration)
			if err != nil {
				return err
			}
			observation.Exists = true
			observation.Suspended = config.Ownership.Suspended
			observation.Power, err = session.DomainState(ref)
			return err
		}
		return nil
	})
	if err != nil {
		return observation, err
	}
	for _, volume := range request.NativeDestroyVolumes {
		if volume.ValidateExisting() != nil {
			return observation, provider.ErrInvalidTarget
		}
		object, err := driver.storage.Info(ctx, volume.Location, volume.ObjectPath)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return observation, err
		}
		if object.Format != volume.Format {
			return observation, provider.ErrOwnershipConflict
		}
		observation.RemainingVolumes = append(observation.RemainingVolumes, volume.ObjectPath)
	}
	return observation, nil
}

// RecoverDestroy continues the fixed deletion intent without deriving ownership
// from a missing domain. A volume still attached anywhere is never removed.
func (driver *Driver) RecoverDestroy(ctx context.Context, request nodeproto.LifecycleRequest) (nodeproto.ProviderTask, error) {
	if _, err := nodeproto.LifecycleInputDigest(nodeproto.MethodServerDestroy, request); err != nil || request.Target.Native == nil {
		return nodeproto.ProviderTask{}, provider.ErrInvalidTarget
	}
	observation, err := driver.ObserveLifecycle(ctx, request)
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	if observation.Exists {
		return driver.StartDestroy(ctx, request.Target, request.Operation.BindingGeneration, request.NativeDestroyVolumes)
	}
	paths := map[string]struct{}{}
	for _, volume := range request.NativeDestroyVolumes {
		path, err := driver.storage.Path(volume.Location, volume.ObjectPath)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nodeproto.ProviderTask{}, err
		}
		paths[path] = struct{}{}
	}
	err = driver.backend.Do(ctx, func(session Session) error {
		domains, err := session.Domains()
		if err != nil {
			return err
		}
		for _, ref := range domains {
			config, err := readDomain(session, ref, false)
			if err != nil {
				return err
			}
			configs := []domainConfig{config}
			power, err := session.DomainState(ref)
			if err != nil {
				return err
			}
			if power != domain.PowerStateStopped {
				live, err := readDomain(session, ref, true)
				if err != nil {
					return err
				}
				configs = append(configs, live)
			}
			for _, config := range configs {
				for _, disk := range config.Disks {
					if _, owned := paths[disk.Path]; owned {
						return provider.ErrOwnershipConflict
					}
				}
				if config.CloudInit != nil {
					if _, owned := paths[config.CloudInit.Path]; owned {
						return provider.ErrOwnershipConflict
					}
				}
			}
		}
		return driver.deleteManagedVolumes(request.NativeDestroyVolumes)
	})
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	return nodeproto.ProviderTask{Reference: nativeTaskRef(nodeproto.MethodServerDestroy, request.Target.Native.DomainUUID), Complete: true, Succeeded: true}, nil
}
