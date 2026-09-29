package native

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// hostKernel owns Native Host packet policy and traffic control.
type hostKernel interface {
	ApplyNICPolicies(context.Context, []domain.EffectiveNICPolicy) error
	InspectNICPolicies(context.Context, []domain.EffectiveNICPolicy) (bool, error)
	AttachNICPolicies(context.Context, []domain.EffectiveNICPolicy) error
	Restore(context.Context, domain.AppliedHostState) error
}

func (driver *Driver) ApplyNICPolicies(ctx context.Context, policies []domain.EffectiveNICPolicy) error {
	if driver.hostKernel == nil {
		return fmt.Errorf("Native Host kernel is unavailable")
	}
	return driver.hostKernel.ApplyNICPolicies(ctx, policies)
}

// ApplyOperatorNICPolicies updates Host policy independently of tenant rules.
func (driver *Driver) ApplyOperatorNICPolicies(ctx context.Context, policies []domain.EffectiveNICPolicy) error {
	kernel, ok := driver.hostKernel.(interface {
		ApplyOperatorNICPolicies(context.Context, []domain.EffectiveNICPolicy) error
	})
	if !ok {
		return provider.ErrCapabilityMissing
	}
	return kernel.ApplyOperatorNICPolicies(ctx, policies)
}

// InspectOperatorNICPolicies verifies Host policy without consulting tenant rules.
func (driver *Driver) InspectOperatorNICPolicies(ctx context.Context, policies []domain.EffectiveNICPolicy) (bool, error) {
	kernel, ok := driver.hostKernel.(interface {
		InspectOperatorNICPolicies(context.Context, []domain.EffectiveNICPolicy) (bool, error)
	})
	if !ok {
		return false, provider.ErrCapabilityMissing
	}
	return kernel.InspectOperatorNICPolicies(ctx, policies)
}

// ApplyTenantFirewall changes one NIC without rewriting the operator policy.
func (driver *Driver) ApplyTenantFirewall(ctx context.Context, request nodeproto.NICFirewallStatusRequest, policy domain.EffectiveNICPolicy) error {
	kernel, ok := driver.hostKernel.(interface {
		ApplyTenantFirewall(context.Context, domain.EffectiveNICPolicy) error
	})
	if !ok {
		return provider.ErrCapabilityMissing
	}
	err := driver.backend.Do(ctx, func(session Session) error {
		_, config, err := managedDomain(session, request.Target, request.BindingGeneration)
		if err != nil {
			return err
		}
		for _, owned := range config.Ownership.NICs {
			if domain.NICID(owned.NICID) != request.NICID {
				continue
			}
			for _, nic := range config.document.Devices.Interfaces {
				if nic.MAC.Address == owned.MAC && domain.ValidNativeNICTarget(nic.Target.Device) {
					policy.Target = nic.Target.Device
					return nil
				}
			}
		}
		return provider.ErrInvalidTarget
	})
	if err != nil {
		return err
	}
	return kernel.ApplyTenantFirewall(ctx, policy)
}

func (driver *Driver) InspectNICPolicies(ctx context.Context, policies []domain.EffectiveNICPolicy) (bool, error) {
	if driver.hostKernel == nil {
		return false, fmt.Errorf("Native Host kernel is unavailable")
	}
	return driver.hostKernel.InspectNICPolicies(ctx, policies)
}

// RestoreAppliedHostState restores the exact last committed Host fact without
// changing VM power state. It runs on both Host and Node process restarts.
func (driver *Driver) RestoreAppliedHostState(ctx context.Context, state domain.AppliedHostState) error {
	if driver.hostKernel == nil {
		return fmt.Errorf("Native Host kernel is unavailable")
	}
	return driver.hostKernel.Restore(ctx, state)
}

// OnBootGuests snapshots managed startup candidates in stable UUID order.
func (driver *Driver) OnBootGuests(ctx context.Context) ([]provider.OnBootGuest, error) {
	var domains []DomainRef
	if err := driver.backend.Do(ctx, func(session Session) error {
		var err error
		domains, err = session.Domains()
		return err
	}); err != nil {
		return nil, err
	}
	slices.SortFunc(domains, func(a, b DomainRef) int { return strings.Compare(a.UUID, b.UUID) })
	var guests []provider.OnBootGuest
	for _, ref := range domains {
		guest := provider.OnBootGuest{UUID: ref.UUID}
		eligible := false
		err := driver.backend.Do(ctx, func(session Session) error {
			document, err := session.DomainXML(ref)
			if err != nil {
				return fmt.Errorf("read Native onboot domain %s: %w", ref.UUID, err)
			}
			config, err := parseDomain(document)
			// Readable foreign domains do not belong to the startup queue.
			if err != nil || config.UUID != ref.UUID || config.MarkerState != domain.MarkerStateValid || config.Marker == nil || !config.Spec.OnBoot || config.Ownership.Suspended {
				return nil
			}
			guest.Marker, eligible = *config.Marker, true
			return nil
		})
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			guest.ReadError = err.Error()
		}
		if eligible || err != nil {
			guests = append(guests, guest)
		}
	}
	return guests, nil
}

// StartOnBootGuest rechecks identity and intent immediately before startup.
// The caller serializes Host policy changes until tap protection is attached.
func (driver *Driver) StartOnBootGuest(ctx context.Context, guest provider.OnBootGuest, state domain.AppliedHostState) error {
	ref := DomainRef{UUID: guest.UUID}
	policies := make(map[string]domain.EffectiveNICPolicy, len(state.NICPolicies))
	for _, policy := range state.NICPolicies {
		policies[policy.Target] = policy
	}
	var domainPolicies []domain.EffectiveNICPolicy
	err := driver.backend.Do(ctx, func(session Session) error {
		config, err := readDomain(session, ref, false)
		if err != nil {
			return err
		}
		if config.UUID != guest.UUID || config.MarkerState != domain.MarkerStateValid || config.Marker == nil || *config.Marker != guest.Marker {
			return provider.ErrOwnershipConflict
		}
		if !config.Spec.OnBoot || config.Ownership.Suspended {
			return nil
		}
		autostart, err := session.DomainAutostart(ref)
		if err != nil {
			return fmt.Errorf("read Native autostart: %w", err)
		}
		if autostart {
			if err := session.SetDomainAutostart(ref, false); err != nil {
				return fmt.Errorf("disable libvirt autostart: %w", err)
			}
		}
		for _, nic := range config.NICs {
			policy, exists := policies[nic.Target]
			if !exists || policy.NICID != nic.ID || policy.MAC != nic.MAC {
				return fmt.Errorf("onboot domain %s has no committed NIC policy", ref.UUID)
			}
			domainPolicies = append(domainPolicies, policy)
		}
		if len(domainPolicies) == 0 {
			return fmt.Errorf("onboot domain %s has no managed NIC", ref.UUID)
		}
		if err := verifyManagedVirtFusionPolicies(ctx, config); err != nil {
			return err
		}
		power, err := session.DomainState(ref)
		if err != nil {
			return err
		}
		if power == domain.PowerStateStopped {
			if err := session.StartDomain(ref); err != nil {
				return fmt.Errorf("start onboot domain %s: %w", ref.UUID, err)
			}
		} else if power != domain.PowerStateRunning {
			return fmt.Errorf("onboot domain %s is not startable", ref.UUID)
		}
		return nil
	})
	if err != nil || len(domainPolicies) == 0 {
		return err
	}
	attachContext, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := driver.hostKernel.AttachNICPolicies(attachContext, domainPolicies); err != nil {
		return errors.Join(fmt.Errorf("attach onboot domain %s NIC policy: %w", ref.UUID, err), driver.stopUnprotectedDomain(ctx, ref, guest.Marker))
	}
	return nil
}

// A failed attachment leaves a running domain unprotected, including one
// left running by an earlier failed stop. Compensation gets a fresh session
// and deadline, and must prove the same incarnation is stopped.
func (driver *Driver) stopUnprotectedDomain(ctx context.Context, ref DomainRef, marker domain.OwnershipMarker) error {
	stopContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	err := driver.backend.Do(stopContext, func(session Session) error {
		config, err := readDomain(session, ref, false)
		if err != nil {
			return err
		}
		if config.MarkerState != domain.MarkerStateValid || config.Marker == nil || *config.Marker != marker {
			return provider.ErrOwnershipConflict
		}
		power, err := session.DomainState(ref)
		if err != nil || power == domain.PowerStateStopped {
			return err
		}
		if err := session.PowerOffDomain(ref); err != nil {
			return err
		}
		power, err = session.DomainState(ref)
		if err != nil {
			return err
		}
		if power != domain.PowerStateStopped {
			return provider.ErrProviderBusy
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("stop unprotected Native domain %s: %w", ref.UUID, err)
	}
	return nil
}
