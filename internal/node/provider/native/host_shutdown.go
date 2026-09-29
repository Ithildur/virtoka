package native

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
)

// ShutdownHost stops local Guests while the physical Host is shutting down.
// This root-only local path covers all domains, including ones without onboot
// or Panel ownership. It must run after the Node has stopped accepting work.
func (driver *Driver) ShutdownHost(ctx context.Context) error {
	var guests []DomainRef
	if err := driver.backend.Do(ctx, func(session Session) error {
		var err error
		guests, err = session.Domains()
		return err
	}); err != nil {
		return err
	}
	var workers sync.WaitGroup
	failures := make([]error, len(guests))
	for index, guest := range guests {
		workers.Go(func() {
			if err := driver.shutdownHostGuest(ctx, guest, provider.ShutdownGrace); err != nil {
				slog.Error("Host Guest shutdown failed", "domain", guest.UUID, "error", err)
				failures[index] = fmt.Errorf("domain %s: %w", guest.UUID, err)
			}
		})
	}
	workers.Wait()
	return errors.Join(failures...)
}

func (driver *Driver) shutdownHostGuest(ctx context.Context, guest DomainRef, grace time.Duration) error {
	if err := driver.shutdownCall(ctx, func(session Session) error {
		power, err := session.DomainState(guest)
		if err != nil || power == domain.PowerStateStopped {
			return err
		}
		if err := session.ShutdownDomain(guest); err != nil {
			// A rejected ACPI request does not grant extra time to a Guest when
			// the physical Host is going down. Still allow the grace period.
			slog.Warn("Host Guest graceful shutdown rejected", "domain", guest.UUID, "error", err)
		}
		return nil
	}); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, grace+time.Minute)
	defer cancel()
	deadline := time.NewTimer(grace)
	defer deadline.Stop()
	poll := time.NewTicker(250 * time.Millisecond)
	defer poll.Stop()
	force := false
	for {
		stopped := false
		err := driver.shutdownCall(ctx, func(session Session) error {
			power, err := session.DomainState(guest)
			if err != nil {
				return err
			}
			if force && power != domain.PowerStateStopped {
				slog.Warn("Host Guest shutdown timed out; forcing stop", "domain", guest.UUID)
				if err := session.PowerOffDomain(guest); err != nil {
					return err
				}
				power, err = session.DomainState(guest)
			}
			stopped = power == domain.PowerStateStopped
			return err
		})
		if err != nil || stopped {
			return err
		}
		if force {
			return fmt.Errorf("forced stop was not confirmed")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			force = true
		case <-poll.C:
		}
	}
}
