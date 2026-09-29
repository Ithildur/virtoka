package native

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// ShutdownAndStop waits for graceful shutdown, then stops the same pinned VM.
func (driver *Driver) ShutdownAndStop(ctx context.Context, target nodeproto.ServerTarget, generation uint64) (nodeproto.ProviderTask, error) {
	return driver.shutdownAndStop(ctx, target, generation, provider.ShutdownGrace)
}

func (driver *Driver) shutdownAndStop(ctx context.Context, target nodeproto.ServerTarget, generation uint64, grace time.Duration) (nodeproto.ProviderTask, error) {
	task, err := driver.startLifecycle(ctx, nodeproto.MethodServerShutdown, target, generation, false)
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	graceContext, cancel := context.WithTimeout(ctx, grace)
	err = driver.waitStopped(graceContext, target, generation)
	cancel()
	if err == nil {
		return task, nil
	}
	if !errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil {
		return nodeproto.ProviderTask{}, err
	}
	stop, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	task, err = driver.StartLifecycle(stop, nodeproto.MethodServerPowerOff, target, generation)
	if err == nil {
		err = driver.waitStopped(stop, target, generation)
	}
	if err != nil {
		return nodeproto.ProviderTask{}, err
	}
	task.Reference = nativeTaskRef(nodeproto.MethodServerShutdown, target.Native.DomainUUID)
	return task, nil
}

// shutdownCall limits libvirt I/O, never the time a Guest needs to shut down.
func (driver *Driver) shutdownCall(ctx context.Context, action func(Session) error) error {
	select {
	case driver.shutdownSlots <- struct{}{}:
		defer func() { <-driver.shutdownSlots }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return driver.backend.Do(ctx, action)
}

// waitStopped confirms graceful shutdown without escalating to power-off.
func (driver *Driver) waitStopped(ctx context.Context, target nodeproto.ServerTarget, generation uint64) error {
	poll := time.NewTicker(250 * time.Millisecond)
	defer poll.Stop()
	for {
		stopped := false
		err := driver.shutdownCall(ctx, func(session Session) error {
			ref, _, err := managedDomain(session, target, generation)
			if err != nil {
				return err
			}
			power, err := session.DomainState(ref)
			stopped = power == domain.PowerStateStopped
			return err
		})
		if err != nil || stopped {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-poll.C:
		}
	}
}

// finishRestart closes the running QEMU process before reopening the persistent
// configuration and seed. A guest reboot cannot apply those host-side changes.
func (driver *Driver) finishRestart(ctx context.Context, target nodeproto.ServerTarget, generation uint64) error {
	grace := time.NewTimer(time.Minute)
	defer grace.Stop()
	poll := time.NewTicker(250 * time.Millisecond)
	defer poll.Stop()
	force := false
	for {
		started := false
		err := driver.backend.Do(ctx, func(session Session) error {
			ref, config, err := managedDomain(session, target, generation)
			if err != nil {
				return err
			}
			power, err := session.DomainState(ref)
			if err != nil {
				return err
			}
			if power != domain.PowerStateStopped && force {
				if err := session.PowerOffDomain(ref); err != nil {
					return err
				}
				power, err = session.DomainState(ref)
				if err != nil {
					return err
				}
				if power != domain.PowerStateStopped {
					return fmt.Errorf("Native restart shutdown is unconfirmed")
				}
			}
			if power == domain.PowerStateStopped {
				if err := ctx.Err(); err != nil {
					return err
				}
				if err := verifyManagedVirtFusionPolicies(ctx, config); err != nil {
					return err
				}
				if err := session.StartDomain(ref); err != nil {
					return err
				}
				started = true
			}
			return nil
		})
		if err != nil {
			return err
		}
		if started {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-grace.C:
			force = true
		case <-poll.C:
		}
	}
}
