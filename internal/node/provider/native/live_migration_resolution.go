package native

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// ObserveLiveMigrationEndpoint returns only exact ownership, power, and
// non-shared object facts. It does not infer an outcome from libvirt journals.
func (driver *Driver) ObserveLiveMigrationEndpoint(ctx context.Context,
	request nodeproto.LiveMigrationEndpointObserveRequest) (nodeproto.LiveMigrationEndpointResult, error) {
	if request.Validate() != nil {
		return nodeproto.LiveMigrationEndpointResult{}, provider.ErrInvalidTarget
	}
	plan := request.Plan
	generation := plan.SourceGeneration
	if request.Role == nodeproto.DataTransferDestination {
		generation = plan.DestinationGeneration
	}
	result := nodeproto.LiveMigrationEndpointResult{SessionID: plan.SessionID,
		ParentOperationID: plan.OperationID, Role: request.Role, Target: plan.Target,
		Generation: generation, Power: domain.PowerStateUnknown}
	for _, volume := range plan.Volumes {
		object := volume.Source
		if request.Role == nodeproto.DataTransferDestination {
			object = volume.Destination
		}
		if _, err := driver.resolveMigrationVolume(ctx, object); err == nil {
			result.VolumeIDs = append(result.VolumeIDs, volume.VolumeID)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nodeproto.LiveMigrationEndpointResult{}, err
		}
	}
	slices.Sort(result.VolumeIDs)
	err := driver.backend.Do(ctx, func(session Session) error {
		domains, err := session.Domains()
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(domains, func(ref DomainRef) bool {
			return ref.UUID == plan.Target.Native.DomainUUID
		}) {
			return nil
		}
		ref, config, err := managedDomain(session, plan.Target, generation)
		if err != nil {
			return err
		}
		result.Present = true
		result.Power, err = session.DomainState(ref)
		if err != nil {
			return err
		}
		result.Autostart, err = session.DomainAutostart(ref)
		if err != nil {
			return err
		}
		result.ConfigurationDigest, err = configurationDigest(config)
		return err
	})
	if err != nil {
		return nodeproto.LiveMigrationEndpointResult{}, err
	}
	result.Removed = !result.Present && len(result.VolumeIDs) == 0
	if result.Removed {
		states, err := liveMigrationCleanupState(plan, request.Role)
		if err != nil {
			return nodeproto.LiveMigrationEndpointResult{}, err
		}
		paths := make([]string, 0, len(states))
		for _, state := range states {
			paths = append(paths, state.Path)
		}
		result.Removed, err = nativeStatePathsAbsent(paths)
		if err != nil {
			return nodeproto.LiveMigrationEndpointResult{}, err
		}
	}
	if result.Validate() != nil || !result.Matches(plan, request.Role) {
		return nodeproto.LiveMigrationEndpointResult{}, provider.ErrConfigChanged
	}
	return result, nil
}

// RecoverLiveMigrationEndpoint starts or resumes the exact retained endpoint.
// The RPC owner applies the complete Host NIC policy before calling this method.
func (driver *Driver) RecoverLiveMigrationEndpoint(ctx context.Context,
	request nodeproto.LiveMigrationEndpointRecoverRequest,
	policies []domain.EffectiveNICPolicy) (nodeproto.LiveMigrationEndpointResult, error) {
	if request.Validate() != nil || len(policies) == 0 || driver.hostKernel == nil {
		return nodeproto.LiveMigrationEndpointResult{}, provider.ErrInvalidTarget
	}
	driver.CloseLiveMigration(request.Plan.SessionID)
	observed, err := driver.ObserveLiveMigrationEndpoint(ctx,
		nodeproto.LiveMigrationEndpointObserveRequest{Plan: request.Plan, Role: request.Role})
	if err != nil || !observed.Present || observed.Autostart ||
		!observed.HasCompleteVolumeSet(request.Plan) ||
		observed.ConfigurationDigest != request.ExpectedConfigurationDigest {
		if err != nil {
			return nodeproto.LiveMigrationEndpointResult{}, err
		}
		return nodeproto.LiveMigrationEndpointResult{}, provider.ErrConfigChanged
	}
	switch observed.Power {
	case domain.PowerStateStopped:
		if _, err := driver.StartLifecycleWithPolicy(ctx, nodeproto.MethodServerStart,
			request.Plan.Target, observed.Generation, policies); err != nil {
			return nodeproto.LiveMigrationEndpointResult{}, err
		}
	case domain.PowerStatePaused:
		var attached []domain.EffectiveNICPolicy
		err := driver.backend.Do(ctx, func(session Session) error {
			pause, ok := session.(DomainPauseSession)
			if !ok {
				return provider.ErrCapabilityMissing
			}
			ref, config, err := managedDomain(session, request.Plan.Target, observed.Generation)
			if err != nil {
				return err
			}
			digest, err := configurationDigest(config)
			if err != nil || digest != request.ExpectedConfigurationDigest {
				return provider.ErrConfigChanged
			}
			attached, err = migrationEndpointPolicies(config, policies)
			if err != nil {
				return err
			}
			if err := pause.ResumeDomain(ref); err != nil {
				return err
			}
			power, err := session.DomainState(ref)
			if err != nil || power != domain.PowerStateRunning {
				return provider.ErrProviderBusy
			}
			return nil
		})
		if err != nil {
			return nodeproto.LiveMigrationEndpointResult{}, err
		}
		if err := driver.hostKernel.AttachNICPolicies(ctx, attached); err != nil {
			attachErr := err
			pauseContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			pauseErr := driver.backend.Do(pauseContext, func(session Session) error {
				pause, ok := session.(DomainPauseSession)
				if !ok {
					return provider.ErrCapabilityMissing
				}
				ref, _, err := managedDomain(session, request.Plan.Target, observed.Generation)
				if err != nil {
					return err
				}
				power, err := session.DomainState(ref)
				if err != nil || power == domain.PowerStatePaused {
					return err
				}
				if power != domain.PowerStateRunning {
					return provider.ErrProviderBusy
				}
				return pause.SuspendDomain(ref)
			})
			cancel()
			if pauseErr != nil {
				return nodeproto.LiveMigrationEndpointResult{}, fmt.Errorf(
					"attach retained endpoint NIC policy: %v; re-pause outcome: %w", attachErr, pauseErr)
			}
			return nodeproto.LiveMigrationEndpointResult{}, fmt.Errorf(
				"attach retained endpoint NIC policy: %w", attachErr)
		}
	case domain.PowerStateRunning:
		// The desired Provider fact already exists; readback below is the proof.
	default:
		return nodeproto.LiveMigrationEndpointResult{}, provider.ErrProviderBusy
	}
	matches, err := driver.hostKernel.InspectNICPolicies(ctx, policies)
	if err != nil {
		return nodeproto.LiveMigrationEndpointResult{}, err
	}
	if !matches {
		return nodeproto.LiveMigrationEndpointResult{}, fmt.Errorf("retained endpoint NIC policy is not applied")
	}
	result, err := driver.ObserveLiveMigrationEndpoint(ctx,
		nodeproto.LiveMigrationEndpointObserveRequest{Plan: request.Plan, Role: request.Role})
	if err != nil || result.Power != domain.PowerStateRunning || result.Autostart ||
		result.ConfigurationDigest != request.ExpectedConfigurationDigest {
		if err != nil {
			return nodeproto.LiveMigrationEndpointResult{}, err
		}
		return nodeproto.LiveMigrationEndpointResult{}, provider.ErrConfigChanged
	}
	return result, nil
}

func migrationEndpointPolicies(config domainConfig,
	policies []domain.EffectiveNICPolicy) ([]domain.EffectiveNICPolicy, error) {
	byTarget := make(map[string]domain.EffectiveNICPolicy, len(policies))
	for _, policy := range policies {
		byTarget[policy.Target] = policy
	}
	attached := make([]domain.EffectiveNICPolicy, 0, len(config.NICs))
	for _, nic := range config.NICs {
		policy, exists := byTarget[nic.Target]
		if !exists || policy.NICID != nic.ID || policy.MAC != nic.MAC {
			return nil, provider.ErrConfigChanged
		}
		attached = append(attached, policy)
	}
	if len(attached) == 0 {
		return nil, provider.ErrConfigChanged
	}
	return attached, nil
}

// CleanupLiveMigrationEndpoint removes only the discarded endpoint. A paused
// destination may be powered off after the source was selected; a paused
// source and every running endpoint remain protected from deletion.
func (driver *Driver) CleanupLiveMigrationEndpoint(ctx context.Context,
	request nodeproto.LiveMigrationEndpointCleanupRequest) (nodeproto.LiveMigrationEndpointResult, error) {
	if request.Validate() != nil {
		return nodeproto.LiveMigrationEndpointResult{}, provider.ErrInvalidTarget
	}
	driver.CloseLiveMigration(request.Plan.SessionID)
	plan := request.Plan
	generation := plan.SourceGeneration
	if request.Role == nodeproto.DataTransferDestination {
		generation = plan.DestinationGeneration
	}
	err := driver.backend.Do(ctx, func(session Session) error {
		domains, err := session.Domains()
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(domains, func(ref DomainRef) bool {
			return ref.UUID == plan.Target.Native.DomainUUID
		}) {
			return nil
		}
		ref, config, err := managedDomain(session, plan.Target, generation)
		if err != nil {
			return err
		}
		digest, err := configurationDigest(config)
		if err != nil || request.ExpectedConfigurationDigest == "" ||
			digest != request.ExpectedConfigurationDigest {
			return provider.ErrConfigChanged
		}
		autostart, err := session.DomainAutostart(ref)
		if err != nil || autostart {
			return provider.ErrConfigChanged
		}
		power, err := session.DomainState(ref)
		if err != nil {
			return err
		}
		if power == domain.PowerStateRunning {
			return provider.ErrProviderBusy
		}
		if power == domain.PowerStatePaused && request.Role == nodeproto.DataTransferDestination {
			if err := session.PowerOffDomain(ref); err != nil {
				return err
			}
			power, err = session.DomainState(ref)
			if err != nil || power != domain.PowerStateStopped {
				return provider.ErrProviderBusy
			}
		} else if power != domain.PowerStateStopped {
			return provider.ErrProviderBusy
		}
		return session.UndefineDomain(ref)
	})
	if err != nil {
		return nodeproto.LiveMigrationEndpointResult{}, err
	}
	for _, volume := range plan.Volumes {
		object := volume.Source
		if request.Role == nodeproto.DataTransferDestination {
			object = volume.Destination
		}
		if err := driver.deleteMigrationVolume(object); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nodeproto.LiveMigrationEndpointResult{}, err
		}
	}
	states, err := liveMigrationCleanupState(plan, request.Role)
	if err != nil {
		return nodeproto.LiveMigrationEndpointResult{}, err
	}
	for _, state := range states {
		if err := removeNativeStateTree(state.Path, state.Root); err != nil {
			return nodeproto.LiveMigrationEndpointResult{}, err
		}
	}
	result, err := driver.ObserveLiveMigrationEndpoint(ctx,
		nodeproto.LiveMigrationEndpointObserveRequest{Plan: plan, Role: request.Role})
	if err != nil || !result.Removed {
		if err != nil {
			return nodeproto.LiveMigrationEndpointResult{}, err
		}
		return nodeproto.LiveMigrationEndpointResult{}, provider.ErrProviderBusy
	}
	return result, nil
}
