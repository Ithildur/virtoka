// Package control owns Provider-neutral authorization and application policy.
package control

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

var (
	// ErrForbidden means current policy does not grant the typed action.
	ErrForbidden = errors.New("forbidden")
	// ErrRecentAuthentication means an authorized browser session needs fresh credentials.
	ErrRecentAuthentication = errors.New("recent authentication required")
	// ErrValidation means a typed public input is invalid.
	ErrValidation = errors.New("validation failed")
	// ErrCapabilityMissing means the selected Provider cannot implement the action.
	ErrCapabilityMissing = errors.New("capability missing")
	// ErrConfigChanged means a confirmed optimistic revision is stale.
	ErrConfigChanged = errors.New("configuration changed")
	// ErrProviderUnavailable means fresh Provider truth is unavailable.
	ErrProviderUnavailable = errors.New("provider unavailable")
	// ErrHostUnreachable means the authenticated Node control path is unavailable.
	ErrHostUnreachable = errors.New("host unreachable")
	// ErrOperationUncertain requires reconciliation or an explicit resolution.
	ErrOperationUncertain = errors.New("operation uncertain")
	// ErrSecretExpired means a purpose-bound secret crossed its fixed lifetime.
	ErrSecretExpired = errors.New("secret expired")
)

func recentAuthenticationError(principal domain.AuthPrincipal) error {
	if principal.Kind == domain.PrincipalKindAPIToken || principal.SessionID == "" {
		return ErrForbidden
	}
	return ErrRecentAuthentication
}

// AllowedServerActions computes the actions available to the principal for one Server.
func AllowedServerActions(principal domain.AuthPrincipal, facts domain.ServerAccessFacts) []domain.Action {
	if principal.Role == domain.RoleUser && facts.Server.Lifecycle == domain.ServerLifecycleActive &&
		(facts.UsageReadiness == nil || facts.UsageReadiness.ActivatedAt == nil) {
		return nil
	}
	owner := principalOwnsServer(principal, facts.OwnerID)
	delegated := delegatedActions(facts.Delegations)
	canUse := func(action domain.Action) bool {
		return principal.Role != domain.RoleUser || owner || delegated[action]
	}
	userCanRead := principal.Role == domain.RoleUser && (owner || delegated[domain.ActionServerRead])
	if !(canReadAllServers(principal.Role) || userCanRead) || !principal.HasScope("servers:read") {
		return nil
	}
	actions := []domain.Action{domain.ActionServerRead}
	if facts.InstallationPending && !facts.ActiveOperationLock && owner && principal.HasScope("servers:write") &&
		facts.Server.AdministrativeState == domain.AdministrativeStateEnabled && !facts.Server.Suspended {
		actions = append(actions, domain.ActionServerInstall)
	}
	if principal.Role == domain.RoleUser && owner && facts.Binding != nil &&
		facts.Server.Lifecycle == domain.ServerLifecycleActive && principal.HasScope("servers:write") {
		actions = append(actions, domain.ActionServerCredentialRead)
	}
	if facts.Binding != nil && facts.Capabilities.Has(domain.CapabilityServerAddressRead) &&
		canUse(domain.ActionServerAddressRead) {
		actions = append(actions, domain.ActionServerAddressRead)
	}
	if facts.Observed != nil && facts.Capabilities.Has(domain.CapabilityMetricsRead) && principal.HasScope("metrics:read") &&
		canUse(domain.ActionServerMetricsRead) {
		actions = append(actions, domain.ActionServerMetricsRead)
	}
	if canReadUsage(principal, facts) && canUse(domain.ActionServerUsageRead) && principal.HasScope("usage:read") {
		actions = append(actions, domain.ActionServerUsageRead)
	}
	user := principal.Role == domain.RoleUser
	backup := facts.BackupPlanRevision.Policy
	backupEnabled := backup.Enabled()
	if (!user || backupEnabled && backup.Access.View) && canUse(domain.ActionBackupRead) {
		actions = append(actions, domain.ActionBackupRead)
	}
	if facts.Server.Lifecycle != domain.ServerLifecycleDeleted && requireBackupPlanAssignment(principal) == nil {
		actions = append(actions, domain.ActionBackupPlanAssign)
	}
	if backupEnabled && backup.Schedule.WindowDurationMinutes > 0 && facts.Server.Lifecycle == domain.ServerLifecycleActive &&
		principal.HasScope("servers:write") &&
		(principal.Role == domain.RoleAdministrator || principal.Role == domain.RoleOperator ||
			user && backup.Access.Schedule && canUse(domain.ActionBackupSchedule)) {
		actions = append(actions, domain.ActionBackupSchedule)
	}
	policy := facts.PlanRevision.Spec.SelfService
	if principal.HasScope("servers:write") && facts.Server.Lifecycle == domain.ServerLifecycleActive &&
		(principal.Role == domain.RoleAdministrator || principal.Role == domain.RoleOperator ||
			(user && owner && policy.DestructiveLock)) {
		actions = append(actions, domain.ActionServerDestructiveLock)
	}
	if principal.HasScope("servers:write") && facts.Migration != nil &&
		(facts.Migration.State == domain.MigrationSourceRetained || facts.Migration.State == domain.MigrationSourceCleaning) &&
		(principal.Role == domain.RoleAdministrator || principal.Role == domain.RoleOperator) {
		actions = append(actions, domain.ActionServerMigrateFinish)
	}
	if principal.HasScope("servers:write") && facts.Server.Lifecycle == domain.ServerLifecycleActive &&
		facts.Server.AdministrativeState != domain.AdministrativeStateHeld &&
		facts.EntitlementSatisfied && facts.ReverseDNSAvailable && (!user || owner && policy.ReverseDNS) &&
		canUse(domain.ActionServerReverseDNS) {
		actions = append(actions, domain.ActionServerReverseDNS)
	}
	if !canMutateServer(principal, facts) || !principal.HasScope("servers:write") {
		return finalizeServerActions(facts, actions)
	}
	if facts.Server.Suspended {
		if !user && facts.Server.Kind != domain.ServerKindPVELXC && facts.Capabilities.Has(domain.CapabilityServerUnsuspend) {
			actions = append(actions, domain.ActionServerUnsuspend)
		}
		return finalizeServerActions(facts, actions)
	}
	allow := func(action domain.Action, capability domain.Capability, ownerAllowed bool) bool {
		power := action == domain.ActionServerStart || action == domain.ActionServerReboot || action == domain.ActionServerShutdown || action == domain.ActionServerPowerOff
		return (facts.EntitlementSatisfied || power && facts.PowerAppliesPlan) && facts.Capabilities.Has(capability) &&
			(!user || ownerAllowed) && canUse(action)
	}
	power := domain.PowerStateUnknown
	if facts.Observed != nil {
		power = facts.Observed.Power
	}
	consolePermitted := serverConsolePermitted(facts, user, canUse(domain.ActionServerConsole))
	if facts.Rescue != nil {
		if facts.Rescue.State == domain.RescueStateActive {
			if power == domain.PowerStateRunning && consolePermitted {
				actions = append(actions, domain.ActionServerConsole)
			}
			if facts.Capabilities.Has(domain.CapabilityServerRescue) && canUse(domain.ActionServerRescueExit) {
				actions = append(actions, domain.ActionServerRescueExit)
			}
		}
		return finalizeServerActions(facts, actions)
	}
	if !user && facts.Server.Kind != domain.ServerKindPVELXC && power == domain.PowerStateRunning &&
		facts.Capabilities.Has(domain.CapabilityServerSuspend) {
		actions = append(actions, domain.ActionServerSuspend)
	}
	if (power == domain.PowerStateStopped || power == domain.PowerStatePaused) &&
		allow(domain.ActionServerStart, domain.CapabilityServerStart, policy.Start) {
		actions = append(actions, domain.ActionServerStart)
	}
	if (power == domain.PowerStateRunning || power == domain.PowerStatePaused) && allow(domain.ActionServerShutdown, domain.CapabilityServerShutdown, policy.Shutdown) {
		actions = append(actions, domain.ActionServerShutdown)
	}
	if (power == domain.PowerStateRunning || power == domain.PowerStatePaused) && allow(domain.ActionServerPowerOff, domain.CapabilityServerPowerOff, policy.PowerOff) {
		actions = append(actions, domain.ActionServerPowerOff)
	}
	if power == domain.PowerStateRunning && allow(domain.ActionServerReboot, domain.CapabilityServerReboot, policy.Shutdown) {
		actions = append(actions, domain.ActionServerReboot)
	}
	if power == domain.PowerStateRunning && consolePermitted {
		actions = append(actions, domain.ActionServerConsole)
	}
	if facts.Server.Kind != domain.ServerKindPVELXC &&
		allow(domain.ActionServerReinstall, domain.CapabilityServerReinstall, policy.Reinstall) {
		actions = append(actions, domain.ActionServerReinstall)
	}
	if power == domain.PowerStateStopped && allow(domain.ActionServerRescueEnter,
		domain.CapabilityServerRescue, policy.Rescue) {
		actions = append(actions, domain.ActionServerRescueEnter)
	}
	canEditDevices := power == domain.PowerStateStopped || facts.Server.Kind == domain.ServerKindNativeQEMU &&
		(power == domain.PowerStateRunning || power == domain.PowerStatePaused)
	if canEditDevices && facts.EntitlementSatisfied &&
		facts.Capabilities.Has(domain.CapabilityStorageWrite) && (!user || policy.Storage) {
		for _, action := range []domain.Action{domain.ActionServerVolumeCreate, domain.ActionServerVolumeAttach,
			domain.ActionServerVolumeDetach, domain.ActionServerVolumeDelete, domain.ActionServerVolumeGrow} {
			if (!user || action != domain.ActionServerVolumeDetach) && canUse(action) {
				actions = append(actions, action)
			}
		}
	}
	if canEditDevices && facts.EntitlementSatisfied &&
		facts.Capabilities.Has(domain.CapabilityNetworkWrite) && (!user || policy.Network) {
		for _, action := range []domain.Action{domain.ActionServerNICCreate, domain.ActionServerNICUpdate,
			domain.ActionServerNICReaddress, domain.ActionServerNICDelete} {
			if user && facts.Server.Kind == domain.ServerKindNativeQEMU && action == domain.ActionServerNICUpdate {
				continue
			}
			if canUse(action) {
				actions = append(actions, action)
			}
		}
	}
	if canEditDevices && user && owner && facts.Binding.Native != nil &&
		allow(domain.ActionServerFirewall, domain.CapabilityNetworkWrite, policy.Firewall) {
		actions = append(actions, domain.ActionServerFirewall)
	}
	if canEditDevices && facts.Server.Kind != domain.ServerKindPVELXC &&
		facts.EntitlementSatisfied && facts.Capabilities.Has(domain.CapabilityMediaWrite) {
		if (!user || policy.Media) && len(facts.PlanRevision.Spec.Media.AllowedImageIDs) > 0 &&
			canUse(domain.ActionServerMediaMount) {
			actions = append(actions, domain.ActionServerMediaMount)
		}
		if canUse(domain.ActionServerMediaEject) {
			actions = append(actions, domain.ActionServerMediaEject)
		}
	}
	if allow(domain.ActionServerPasswordReset, domain.CapabilityServerPasswordReset, policy.PasswordReset) {
		actions = append(actions, domain.ActionServerPasswordReset)
	}
	if backupEnabled && allow(domain.ActionBackupCreate, domain.CapabilityBackupCreate, backup.Access.Create) {
		actions = append(actions, domain.ActionBackupCreate)
	}
	if backupEnabled && allow(domain.ActionBackupDelete, domain.CapabilityBackupDelete, backup.Access.Delete) {
		actions = append(actions, domain.ActionBackupDelete)
	}
	if !user && backupEnabled && power == domain.PowerStateStopped && allow(domain.ActionBackupRestore, domain.CapabilityBackupRestore, false) {
		actions = append(actions, domain.ActionBackupRestore)
	}
	if !user {
		if facts.Capabilities.Has(domain.CapabilityServerConfigure) {
			actions = append(actions, domain.ActionServerConfigure)
		}
		if facts.Capabilities.Has(domain.CapabilityServerDestroy) {
			actions = append(actions, domain.ActionServerDestroy)
		}
		if facts.EntitlementSatisfied && facts.Capabilities.Has(domain.CapabilityServerMigrate) {
			actions = append(actions, domain.ActionServerMigrate)
		}
	}
	return finalizeServerActions(facts, actions)
}

func serverConsolePermitted(facts domain.ServerAccessFacts, user, granted bool) bool {
	return granted && facts.EntitlementSatisfied && facts.Capabilities.Has(domain.CapabilityServerConsole) &&
		(!user || facts.PlanRevision.Spec.SelfService.Console)
}

// ServerConsoleRequiresStart describes the disabled console entry on an authorized Server detail.
func ServerConsoleRequiresStart(principal domain.AuthPrincipal, facts domain.ServerAccessFacts) bool {
	if !canMutateServer(principal, facts) || !principal.HasScope("servers:read") || !principal.HasScope("servers:write") ||
		facts.Observed.Power != domain.PowerStateStopped || facts.Server.Suspended || facts.Rescue != nil {
		return false
	}
	user := principal.Role == domain.RoleUser
	granted := !user || principalOwnsServer(principal, facts.OwnerID) || delegatedActions(facts.Delegations)[domain.ActionServerConsole]
	return (!user || facts.UsageReadiness != nil && facts.UsageReadiness.ActivatedAt != nil) && serverConsolePermitted(facts, user, granted)
}

func finalizeServerActions(facts domain.ServerAccessFacts, actions []domain.Action) []domain.Action {
	if facts.Server.DestructiveLock {
		actions = slices.DeleteFunc(actions, blockedByDestructiveLock)
	}
	if facts.Migration != nil {
		actions = slices.DeleteFunc(actions, func(action domain.Action) bool {
			return action == domain.ActionServerMigrate
		})
	}
	slices.Sort(actions)
	return actions
}

func blockedByDestructiveLock(action domain.Action) bool {
	switch action {
	case domain.ActionServerDestroy, domain.ActionServerReinstall, domain.ActionServerRescueEnter,
		domain.ActionServerVolumeDetach, domain.ActionServerVolumeDelete,
		domain.ActionServerNICDelete, domain.ActionBackupDelete, domain.ActionBackupRestore:
		return true
	default:
		return false
	}
}

// AuthorizeServer verifies one action against the same list returned to clients.
func AuthorizeServer(principal domain.AuthPrincipal, facts domain.ServerAccessFacts, action domain.Action) error {
	if slices.Contains(AllowedServerActions(principal, facts), action) {
		return nil
	}
	return ErrForbidden
}

// AuthorizeServerReads checks every requested Server without loading action-specific facts.
func AuthorizeServerReads(ctx context.Context, database *store.Platform, principal domain.AuthPrincipal,
	ids []domain.ServerID, at time.Time) error {
	userID := serverReadUserID(principal)
	if !(canReadAllServers(principal.Role) || userID != "") || !principal.HasScope("servers:read") {
		return ErrForbidden
	}
	allowed, err := database.CheckServerReads(ctx, ids, userID, at)
	if err != nil {
		return err
	}
	if !allowed {
		return ErrForbidden
	}
	return nil
}

func canReadAllServers(role domain.Role) bool {
	switch role {
	case domain.RoleAdministrator, domain.RoleOperator, domain.RoleSupport, domain.RoleViewer:
		return true
	default:
		return false
	}
}

func principalOwnsServer(principal domain.AuthPrincipal, ownerID domain.UserID) bool {
	return ownerID != "" && ownerID == serverReadUserID(principal)
}

func serverReadUserID(principal domain.AuthPrincipal) domain.UserID {
	if principal.Role != domain.RoleUser {
		return ""
	}
	if principal.Kind == domain.PrincipalKindAPIToken {
		return principal.OwnerScopeID
	}
	return domain.UserID(principal.ID)
}

func delegatedActions(grants []domain.DelegationAccess) map[domain.Action]bool {
	actions := make(map[domain.Action]bool)
	for _, grant := range grants {
		for _, action := range grant.Actions {
			actions[action] = true
		}
	}
	return actions
}

func canReadUsage(principal domain.AuthPrincipal, facts domain.ServerAccessFacts) bool {
	if facts.PlanRevision.ID == "" {
		return false
	}
	if principal.Role != domain.RoleUser {
		return true
	}
	return facts.PlanRevision.Spec.SelfService.UsageVisible
}

func canMutateServer(principal domain.AuthPrincipal, facts domain.ServerAccessFacts) bool {
	if principal.Role != domain.RoleAdministrator && principal.Role != domain.RoleOperator && principal.Role != domain.RoleUser {
		return false
	}
	if facts.Server.Lifecycle != domain.ServerLifecycleActive ||
		facts.Server.AdministrativeState != domain.AdministrativeStateEnabled ||
		facts.Binding == nil || facts.Observed == nil || facts.Observed.Stale ||
		facts.Observed.BindingGeneration != facts.Binding.Generation ||
		!facts.ProviderActive || !facts.HostControlReady || facts.ActiveOperationLock {
		return false
	}
	return true
}
