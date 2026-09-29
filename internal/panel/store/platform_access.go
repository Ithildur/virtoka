package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

const delegationAccessSQL = `FROM group_memberships member
	JOIN users grantee ON grantee.id = member.user_id AND grantee.lifecycle = 'active'
	JOIN server_delegations d ON d.grantee_membership_id = member.id
	    AND d.membership_generation = member.generation
	JOIN groups g ON g.id = d.group_id AND g.lifecycle IN ('active', 'owner_unavailable')
	JOIN server_assignments a ON a.id = d.owner_assignment_id
	    AND a.server_id = d.server_id AND a.owner_id = d.grantor_user_id
	WHERE member.user_id = @access_user
	  AND member.effective_from <= @access_at AND (member.effective_until IS NULL OR member.effective_until > @access_at)
	  AND d.effective_from <= @access_at AND (d.effective_until IS NULL OR d.effective_until > @access_at)
	  AND a.effective_from <= @access_at AND (a.effective_until IS NULL OR a.effective_until > @access_at)
	  AND EXISTS (
	      SELECT 1 FROM group_memberships grantor
	      WHERE grantor.group_id = d.group_id AND grantor.user_id = d.grantor_user_id
	        AND grantor.effective_from <= @access_at
	        AND (grantor.effective_until IS NULL OR grantor.effective_until > @access_at)
	  )`

// The destroy lock spans the grace period and dispatch, including reservations
// that still have lifecycle 'provisioning'. Cancellation releases it.
const terminatingServersSQL = `SELECT l.resource_id FROM operation_locks l
	JOIN operations o ON o.id = l.operation_id
	WHERE l.resource_kind = 'server' AND o.type = 'server.destroy'`

// Start with the user's assignments and delegations. UNION gives each
// server one owner row even when multiple groups grant the same action.
const visibleServersSQL = `SELECT access.server_id, access.owner_id
	FROM (
		SELECT server_id, owner_id
		FROM server_assignments
		WHERE owner_id = @access_user AND effective_from <= @access_at
		  AND (effective_until IS NULL OR effective_until > @access_at)
		UNION
		SELECT d.server_id, a.owner_id
		` + delegationAccessSQL + `
	  AND (@access_action = '' OR jsonb_exists(d.actions_json, @access_action))
	) access
	JOIN servers s ON s.id = access.server_id
	LEFT JOIN usage_readiness ready ON ready.server_id = access.server_id
	WHERE (s.lifecycle <> 'active' OR ready.activated_at IS NOT NULL)
	  AND s.id NOT IN (` + terminatingServersSQL + `)`

// UserCanReadServer checks current owner or delegated read access.
func (s *Platform) UserCanReadServer(ctx context.Context, serverID domain.ServerID, userID domain.UserID, at time.Time) (bool, error) {
	var allowed bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM (`+visibleServersSQL+`) visible WHERE visible.server_id = @server_id)`, sql.Named("server_id", serverID),
		sql.Named("access_user", userID), sql.Named("access_at", databaseTime(at)),
		sql.Named("access_action", domain.ActionServerRead)).Scan(&allowed)
	return allowed, err
}

// CheckServerReads checks existence and current read access for a batch.
// An empty user ID selects management access.
func (s *Platform) CheckServerReads(ctx context.Context, ids []domain.ServerID, userID domain.UserID, at time.Time) (bool, error) {
	rawIDs, err := json.Marshal(ids)
	if err != nil {
		return false, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT server.id IS NOT NULL,
		EXISTS (
			SELECT 1 FROM server_assignments assignment
			WHERE assignment.server_id = server.id AND assignment.effective_from <= @access_at
			  AND (assignment.effective_until IS NULL OR assignment.effective_until > @access_at)
		),
		(@access_user = '' OR resource.resource_id IN (SELECT server_id FROM (`+visibleServersSQL+`) visible))
		FROM jsonb_array_elements_text(CAST(@server_ids AS jsonb)) WITH ORDINALITY AS resource(resource_id, position)
		LEFT JOIN servers server ON server.id = resource.resource_id
		ORDER BY resource.position`, sql.Named("server_ids", string(rawIDs)),
		sql.Named("access_user", userID), sql.Named("access_at", databaseTime(at)),
		sql.Named("access_action", domain.ActionServerRead))
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var found, hasOwner, allowed bool
		if err := rows.Scan(&found, &hasOwner, &allowed); err != nil {
			return false, err
		}
		switch {
		case !found:
			return false, ErrNotFound
		case !hasOwner:
			return false, fmt.Errorf("%w: Server has no Owner at this time", ErrInvalid)
		case !allowed:
			return false, nil
		}
	}
	return true, rows.Err()
}

// ServerAccessFacts loads the independent current facts used by control policy.
func (s *Platform) ServerAccessFacts(ctx context.Context, serverID domain.ServerID, at time.Time,
	principal domain.AuthPrincipal) (domain.ServerAccessFacts, error) {
	query := serverSelect
	if principal.Role == domain.RoleUser {
		query += " AND id NOT IN (" + terminatingServersSQL + ")"
	}
	server, err := scanServer(s.db.QueryRowContext(ctx, query, serverID))
	if err != nil {
		return domain.ServerAccessFacts{}, err
	}
	facts := domain.ServerAccessFacts{Server: server}
	hasEntitlement, err := s.loadAccessPlans(ctx, &facts, databaseTime(at))
	if err != nil {
		return domain.ServerAccessFacts{}, err
	}
	binding, err := s.CurrentBinding(ctx, serverID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return domain.ServerAccessFacts{}, err
	}
	if err == nil {
		facts.Binding = &binding
		var providerState domain.ProviderState
		var providerSet, hostSet domain.CapabilitySet
		var hostLifecycle domain.HostLifecycle
		var hostMaintenance bool
		var hostInstallation string
		var healthInstallation, healthControl sql.NullString
		var healthCheckedAt sql.NullTime
		if err := s.db.QueryRowContext(ctx, `SELECT
			provider.state, provider.capabilities,
			host.lifecycle, host.maintenance, host.capabilities,
			host.installation_id,
			health.installation_id, health.control_state, health.checked_at
			FROM providers provider JOIN hosts host ON host.provider_id = provider.id
			LEFT JOIN host_health health ON health.host_id = host.id
			WHERE provider.id = ? AND host.id = ?`, binding.ProviderID, binding.HostID).Scan(
			&providerState, scanTextArray(&providerSet), &hostLifecycle, &hostMaintenance, scanTextArray(&hostSet),
			&hostInstallation,
			&healthInstallation, &healthControl, &healthCheckedAt,
		); err != nil {
			return domain.ServerAccessFacts{}, err
		}
		facts.Capabilities = intersectCapabilities(providerSet, hostSet)
		if binding.Native != nil {
			state, stateErr := s.NativeConfigState(ctx, serverID)
			if stateErr != nil && !errors.Is(stateErr, ErrNotFound) {
				return domain.ServerAccessFacts{}, stateErr
			}
			facts.Capabilities = nativeServerCapabilities(facts.Capabilities, state.Committed.Config)
		}
		if facts.Capabilities.Has(domain.CapabilityServerReinstall) {
			if _, eligibilityErr := readReinstallEligibility(ctx, s.db, at, serverID); eligibilityErr != nil {
				if !errors.Is(eligibilityErr, ErrConflict) {
					return domain.ServerAccessFacts{}, eligibilityErr
				}
				facts.Capabilities = slices.DeleteFunc(facts.Capabilities, func(capability domain.Capability) bool {
					return capability == domain.CapabilityServerReinstall
				})
			}
		}
		facts.ProviderActive = providerState == domain.ProviderStateActive
		if healthInstallation.Valid && healthControl.Valid && healthCheckedAt.Valid {
			checkedAt, parseErr := readTime(healthCheckedAt.Time)
			if parseErr != nil {
				return domain.ServerAccessFacts{}, parseErr
			}
			facts.HostControlReady = !hostMaintenance && hostLifecycle == domain.HostLifecycleEnrolled &&
				healthInstallation.String == hostInstallation &&
				healthControl.String == string(domain.HealthReady) &&
				!checkedAt.Before(at.Add(-maximumHostHealthAge))
		}

		var observed domain.ObservedServer
		var observedJSON string
		var observedAt time.Time
		err = s.db.QueryRowContext(ctx, `SELECT
			server_id, binding_generation, power_state, stale,
			provider_revision, observed_json, observed_at
			FROM observed_servers WHERE server_id = ?`, serverID).Scan(
			&observed.ServerID, &observed.BindingGeneration, &observed.Power,
			&observed.Stale, &observed.ProviderRevision, &observedJSON, &observedAt,
		)
		if err != nil && !errorsIsNoRows(err) {
			return domain.ServerAccessFacts{}, err
		}
		if err == nil {
			observed.ObservedAt, err = readTime(observedAt)
			if err != nil {
				return domain.ServerAccessFacts{}, err
			}
			facts.Observed = &observed
			resources, err := currentServerResources(ctx, s.db, serverID, observedJSON)
			if err != nil {
				return domain.ServerAccessFacts{}, err
			}
			facts.CurrentResources = resources
			limit := facts.PlanRevision.Spec.Resources
			facts.EntitlementSatisfied = hasEntitlement && resources.VCPUs > 0 && resources.MemoryBytes > 0 && limit.Contains(resources)
			if hasEntitlement && (resources.VCPUs > limit.VCPUs || resources.MemoryBytes > limit.MemoryBytes) &&
				resources.StorageBytes <= limit.StorageBytes && resources.NICs <= limit.NICs {
				// A downgrade can require a cold start. Authorize the power action that applies the accepted target.
				err := s.db.QueryRowContext(ctx, `SELECT EXISTS (
					SELECT 1 FROM native_hardware_changes c WHERE c.server_id=? AND c.binding_generation=?
					AND c.change_key='configuration' AND c.superseded_at IS NULL AND c.applied_at IS NULL
					AND c.vcpus BETWEEN 1 AND ?
					AND c.memory_bytes BETWEEN 1 AND ?
					UNION ALL
					SELECT 1 FROM resource_reservations r JOIN operations op ON op.id=r.operation_id
					JOIN server_entitlements e ON e.server_id=r.server_id AND e.effective_from=op.created_at AND e.effective_until IS NULL
					WHERE r.server_id=? AND r.state='allocated' AND op.type='server.configure' AND op.binding_generation=?
					AND r.vcpus BETWEEN 1 AND ? AND r.memory_bytes BETWEEN 1 AND ?
				)`, serverID, binding.Generation, limit.VCPUs, dbBytes(limit.MemoryBytes), serverID, binding.Generation, limit.VCPUs, dbBytes(limit.MemoryBytes)).Scan(&facts.PowerAppliesPlan)
				if err != nil {
					return domain.ServerAccessFacts{}, err
				}
			}
			if facts.EntitlementSatisfied || facts.PowerAppliesPlan {
				qos, qosErr := readServerQoS(ctx, s.db, serverID)
				if qosErr != nil {
					return domain.ServerAccessFacts{}, qosErr
				}
				if !qos.Within(facts.PlanRevision.Spec.QoS) {
					facts.EntitlementSatisfied, facts.PowerAppliesPlan = false, false
				}
			}
		}
	}
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM operation_locks lock
		JOIN operations operation ON operation.id = lock.operation_id
		WHERE lock.resource_kind = 'server' AND lock.resource_id = @server
		  AND operation.state NOT IN ('succeeded', 'failed', 'cancelled')
	), EXISTS(SELECT 1`+reverseDNSAssignmentSource+`
		WHERE nic.server_id = @server AND provider.id IS NOT NULL
	)`, sql.Named("server", serverID)).Scan(&facts.ActiveOperationLock, &facts.ReverseDNSAvailable); err != nil {
		return domain.ServerAccessFacts{}, err
	}
	rescue, rescueErr := currentRescueSession(ctx, s.db, serverID)
	if rescueErr == nil {
		facts.Rescue = &rescue
	} else if !errors.Is(rescueErr, ErrNotFound) {
		return domain.ServerAccessFacts{}, rescueErr
	}
	migration, migrationErr := currentMigrationRetention(ctx, s.db, serverID)
	if migrationErr == nil {
		facts.Migration = &migration
	} else if !errors.Is(migrationErr, ErrNotFound) {
		return domain.ServerAccessFacts{}, migrationErr
	}
	if principal.Role == domain.RoleUser {
		userID := domain.UserID(principal.ID)
		if principal.Kind == domain.PrincipalKindAPIToken {
			userID = principal.OwnerScopeID
		}
		if userID != "" && userID != facts.OwnerID {
			facts.Delegations, err = s.EffectiveServerDelegations(ctx, serverID, userID, at)
			if err != nil {
				return domain.ServerAccessFacts{}, err
			}
		}
	}
	return facts, nil
}

// Read ownership and both assignments at the same instant. A pending Plan
// supplies display and policy data, but only an entitlement authorizes usage.
func (s *Platform) loadAccessPlans(ctx context.Context, facts *domain.ServerAccessFacts, at time.Time) (bool, error) {
	server := facts.Server
	var revisionID domain.PlanRevisionID
	var backupRevisionID domain.BackupPlanRevisionID
	err := s.db.QueryRowContext(ctx, `SELECT assignment.owner_id,
		EXISTS (SELECT 1 FROM server_preallocations p WHERE p.server_id = assignment.server_id AND p.operation_id IS NULL),
		COALESCE(entitlement.plan_revision_id, ''), COALESCE(backup.backup_plan_revision_id, '')
		FROM server_assignments assignment
		LEFT JOIN server_entitlements entitlement ON entitlement.server_id = assignment.server_id
		  AND entitlement.effective_from <= @at AND (entitlement.effective_until IS NULL OR entitlement.effective_until > @at)
		LEFT JOIN server_backup_plan_assignments backup ON backup.server_id = assignment.server_id
		  AND backup.effective_from <= @at AND (backup.effective_until IS NULL OR backup.effective_until > @at)
		WHERE assignment.server_id = @server AND assignment.effective_from <= @at
		  AND (assignment.effective_until IS NULL OR assignment.effective_until > @at)`,
		sql.Named("server", server.ID), sql.Named("at", at)).
		Scan(&facts.OwnerID, &facts.InstallationPending, &revisionID, &backupRevisionID)
	if errorsIsNoRows(err) {
		return false, fmt.Errorf("%w: Server has no Owner at this time", ErrInvalid)
	}
	if err != nil {
		return false, err
	}
	hasEntitlement := revisionID != ""
	readiness, readinessErr := getUsageReadiness(ctx, s.db, server.ID)
	if readinessErr == nil {
		facts.UsageReadiness = &readiness.UsageReadiness
		if revisionID == "" {
			revisionID = readiness.PlanRevisionID
		}
	} else if !errors.Is(readinessErr, ErrNotFound) {
		return false, readinessErr
	}
	pendingActivation := readinessErr == nil && readiness.State == domain.UsageReadinessBlocked &&
		readiness.ActivatedAt == nil && server.Lifecycle == domain.ServerLifecycleActive
	if !hasEntitlement && !pendingActivation && server.Lifecycle != domain.ServerLifecycleProvisioning &&
		server.Lifecycle != domain.ServerLifecycleError {
		return false, fmt.Errorf("%w: Server has no entitlement at this time", ErrInvalid)
	}
	if revisionID != "" {
		facts.PlanRevision, err = s.GetPlanRevision(ctx, revisionID)
		if err != nil {
			return false, err
		}
	}
	if backupRevisionID != "" {
		facts.BackupPlanRevision, err = s.GetBackupPlanRevision(ctx, backupRevisionID)
		if err != nil {
			return false, err
		}
	}
	return hasEntitlement, nil
}

// nativeServerCapabilities keeps imported Provider-managed Servers on the
// non-invasive runtime surface. Configuration and resource ownership move to
// Panel only after an explicit takeover has made the complete definition
// canonical.
func nativeServerCapabilities(capabilities domain.CapabilitySet,
	config domain.NativeConfig) domain.CapabilitySet {
	blocked := make(map[domain.Capability]bool)
	if !config.CanReplaceDefinition() {
		for _, capability := range []domain.Capability{
			domain.CapabilityServerDestroy,
			domain.CapabilityServerReinstall,
			domain.CapabilityServerRescue,
			domain.CapabilityServerConfigure,
			domain.CapabilityServerMigrate,
			domain.CapabilityServerPasswordReset,
			domain.CapabilityStorageWrite,
			domain.CapabilityMediaWrite,
			domain.CapabilityBackupCreate,
			domain.CapabilityBackupDelete,
			domain.CapabilityBackupRestore,
			domain.CapabilityNetworkWrite,
		} {
			blocked[capability] = true
		}
	}
	if len(config.Media) != 0 {
		blocked[domain.CapabilityServerMigrate] = true
	}
	if config.Console.Management.Level == domain.NativeManagementPreservedOnly ||
		config.Console.Protocol != "vnc" ||
		(config.Console.Access != "panel_proxy" && config.Console.Access != "provider_loopback") {
		blocked[domain.CapabilityServerConsole] = true
	}
	if !config.GuestAgent.Enabled ||
		config.GuestAgent.Management.Level == domain.NativeManagementPreservedOnly {
		blocked[domain.CapabilityServerPasswordReset] = true
		blocked[domain.CapabilityServerRescue] = true
	}
	filtered := make(domain.CapabilitySet, 0, len(capabilities))
	for _, capability := range capabilities {
		if !blocked[capability] {
			filtered = append(filtered, capability)
		}
	}
	return filtered
}

func currentServerResources(ctx context.Context, queryer sqlReadWriter, serverID domain.ServerID, observedJSON string) (domain.ResourceLimits, error) {
	var projection struct {
		VCPUs       *uint32     `json:"vcpus"`
		MemoryBytes json.Number `json:"memory_bytes"`
	}
	if err := json.Unmarshal([]byte(observedJSON), &projection); err != nil {
		return domain.ResourceLimits{}, fmt.Errorf("decode observed Server resources: %w", err)
	}
	// Metrics may observe power before inventory supplies a resource snapshot.
	if projection.VCPUs == nil && projection.MemoryBytes == "" {
		return domain.ResourceLimits{}, nil
	}
	if projection.VCPUs == nil {
		return domain.ResourceLimits{}, fmt.Errorf("decode observed Server resources: CPU is absent")
	}
	memory, err := strconv.ParseUint(projection.MemoryBytes.String(), 10, 64)
	if err != nil {
		return domain.ResourceLimits{}, fmt.Errorf("decode observed Server memory: %w", err)
	}
	resources := domain.ResourceLimits{VCPUs: *projection.VCPUs, MemoryBytes: domain.Bytes(memory)}
	if err := queryer.QueryRowContext(ctx, `SELECT COUNT(*) FROM server_nics
		WHERE server_id = ? AND lifecycle <> 'released'`, serverID).Scan(&resources.NICs); err != nil {
		return domain.ResourceLimits{}, err
	}
	resources.StorageBytes, err = planStorageBytes(ctx, queryer, serverID)
	return resources, err
}

func intersectCapabilities(left, right domain.CapabilitySet) domain.CapabilitySet {
	output := make(domain.CapabilitySet, 0, min(len(left), len(right)))
	for _, capability := range left {
		if slices.Contains(right, capability) {
			output = append(output, capability)
		}
	}
	slices.Sort(output)
	return output
}
