package store

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"strconv"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

func (tx *PlatformTx) createPVEMigrationIntent(ctx context.Context, input domain.OperationCreate,
	selected domain.MigrateServerIntent, freshAfter time.Time) (domain.Operation, bool, error) {
	if selected.PreserveIP {
		return domain.Operation{}, false, fmt.Errorf("%w: PVE migration intent is invalid", ErrInvalid)
	}
	serverID, err := singleServerResource(input.Resources)
	if err != nil {
		return domain.Operation{}, false, err
	}
	server, err := tx.GetServer(ctx, serverID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	current, err := tx.CurrentBinding(ctx, serverID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if current.PVE == nil || current.Generation == ^uint64(0) || current.Generation+1 != input.BindingGeneration ||
		server.Lifecycle != domain.ServerLifecycleActive ||
		current.HostID == selected.TargetHostID {
		return domain.Operation{}, false, fmt.Errorf("%w: current PVE migration binding is unavailable", ErrConflict)
	}
	source, err := tx.GetHost(ctx, current.HostID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	target, err := tx.GetHost(ctx, selected.TargetHostID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	sourceProvider, err := tx.GetProvider(ctx, current.ProviderID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	targetProvider, err := tx.GetProvider(ctx, target.ProviderID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if err := validatePVEPlacementEndpoints(sourceProvider, targetProvider, source, target); err != nil {
		return domain.Operation{}, false, err
	}
	var sourceNode, targetNode, sourceCluster, targetCluster string
	if err := tx.rw.QueryRowContext(ctx, `SELECT source.pve_node_name, target.pve_node_name,
		source.pve_cluster_identity, target.pve_cluster_identity FROM hosts source, hosts target
		WHERE source.id = ? AND target.id = ?`, source.ID, target.ID).Scan(
		&sourceNode, &targetNode, &sourceCluster, &targetCluster); err != nil {
		return domain.Operation{}, false, err
	}
	if sourceCluster != targetCluster {
		return domain.Operation{}, false, fmt.Errorf("%w: PVE migration requires one cluster", ErrConflict)
	}
	var power domain.PowerState
	var generation uint64
	var revision string
	var stale bool
	var observedAt time.Time
	if err := tx.rw.QueryRowContext(ctx, `SELECT power_state, binding_generation, provider_revision, stale, observed_at
		FROM observed_servers WHERE server_id = ?`, serverID).Scan(&power, &generation, &revision, &stale, &observedAt); err != nil {
		return domain.Operation{}, false, err
	}
	if stale || observedAt.Before(freshAfter) || generation != current.Generation || revision != selected.ExpectedRevision ||
		selected.Mode == domain.PVEMigrationOffline && power != domain.PowerStateStopped ||
		selected.Mode != domain.PVEMigrationOffline && power != domain.PowerStateRunning {
		return domain.Operation{}, false, fmt.Errorf("%w: PVE migration observation changed", ErrConflict)
	}
	resources, err := tx.currentMigrationResources(ctx, current)
	if err != nil {
		return domain.Operation{}, false, err
	}
	volumes, pools, storage, err := tx.planPVEPlacementStorage(ctx, current, target.ProviderID, target.ID, freshAfter)
	if err != nil {
		return domain.Operation{}, false, err
	}
	nics, err := tx.planPlacementNICs(ctx, current, target, true, freshAfter)
	if err != nil {
		return domain.Operation{}, false, err
	}
	changesAddresses := false
	for _, nic := range nics {
		if !nic.changesAddresses() {
			continue
		}
		if selected.Mode != domain.PVEMigrationOffline {
			return domain.Operation{}, false, ErrPVEMigrationIPChangeOffline
		}
		if !target.Capabilities.Has(domain.CapabilityNetworkWrite) || !targetProvider.Capabilities.Has(domain.CapabilityNetworkWrite) {
			return domain.Operation{}, false, ErrPVEMigrationIPChangeUnsupported
		}
		if !selected.AllowIPChange {
			return domain.Operation{}, false, ErrPVEMigrationIPChange
		}
		changesAddresses = true
		break
	}
	request := nodeproto.PVEMigrateRequest{Operation: nodeproto.OperationMeta{
		OperationID: "operation_validation", BindingGeneration: input.BindingGeneration},
		CurrentTarget:     nodeproto.ServerTarget{ServerID: serverID, IncarnationID: current.IncarnationID, PVE: current.PVE},
		CurrentGeneration: current.Generation, SourceNode: sourceNode, TargetNode: targetNode,
		ExpectedDigest: selected.ExpectedRevision, TargetStorage: storage, Mode: selected.Mode, ChangesAddresses: changesAddresses}
	if _, err := nodeproto.PVEMigrateInputDigest(request); err != nil {
		return domain.Operation{}, false, fmt.Errorf("%w: unsupported PVE migration mode or target", ErrInvalid)
	}
	input.Resources = []domain.ResourceRef{{Kind: domain.ResourceKindServer, ID: string(serverID)},
		{Kind: domain.ResourceKindHost, ID: strconv.FormatInt(int64(source.ID), 10)},
		{Kind: domain.ResourceKindHost, ID: strconv.FormatInt(int64(target.ID), 10)},
		{Kind: domain.ResourceKindProvider, ID: string(source.ProviderID)}}
	if source.ProviderID != target.ProviderID {
		input.Resources = append(input.Resources, domain.ResourceRef{Kind: domain.ResourceKindProvider, ID: string(target.ProviderID)})
	}
	for _, volume := range volumes {
		input.Resources = append(input.Resources, domain.ResourceRef{Kind: domain.ResourceKindVolume, ID: volume.VolumeID})
	}
	for _, pool := range pools {
		input.Resources = append(input.Resources, domain.ResourceRef{Kind: domain.ResourceKindStoragePool, ID: pool})
	}
	input.Resources = placementNetworkResources(input.Resources, nics)
	input.Locks = []domain.OperationLock{{Resource: domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(serverID)}, Generation: input.BindingGeneration}}
	operation, reused, err := tx.CreateOperation(ctx, input)
	if err != nil || reused {
		return operation, reused, err
	}
	intent := domain.BindingIntent{OperationID: operation.ID, ServerID: serverID, ProviderID: target.ProviderID,
		HostID: target.ID, Generation: input.BindingGeneration, IncarnationID: current.IncarnationID,
		BackendKind: server.Kind, PVEGuestType: current.PVE.GuestType, State: domain.BindingIntentReserved, CreatedAt: tx.now, UpdatedAt: tx.now}
	if err := tx.insertBindingIntent(ctx, intent); err != nil {
		return domain.Operation{}, false, err
	}
	if err := tx.insertPVEPlacementVolumes(ctx, operation.ID, volumes); err != nil {
		return domain.Operation{}, false, err
	}
	if _, err := tx.reserveHostResources(ctx, operation.ID, target.ProviderID, target.ID, serverID, resources, freshAfter); err != nil {
		return domain.Operation{}, false, err
	}
	if err := tx.reserveMigrationNICs(ctx, intent, nics, false); err != nil {
		return domain.Operation{}, false, err
	}
	if err := tx.stagePVEMigrationNICChanges(ctx, current, intent, nics); err != nil {
		return domain.Operation{}, false, err
	}
	request.Operation.OperationID = operation.ID
	request.Operation.InputDigest, err = nodeproto.PVEMigrateInputDigest(request)
	if err != nil {
		return domain.Operation{}, false, err
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO operation_dispatches (operation_id, host_id, installation_id,
		protocol, method, payload_json, input_digest, state, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, 'prepared', ?)`, operation.ID, source.ID, source.InstallationID,
		nodeproto.ProtocolBusinessV1, nodeproto.MethodServerMigrate, string(payload), request.Operation.InputDigest, databaseTime(tx.now)); err != nil {
		return domain.Operation{}, false, dbError(err)
	}
	return operation, false, nil
}

// CompletePVEMigration commits the observed placement of the same service.
func (s *Platform) CompletePVEMigration(ctx context.Context, operationID domain.OperationID, changes *PVEMigrationNetworkReadback) (PVEPlacementCompletion, error) {
	var completed PVEPlacementCompletion
	err := s.Write(ctx, func(tx *PlatformTx) error {
		dispatch, err := getOperationDispatch(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		if dispatch.Method != nodeproto.MethodServerMigrate || dispatch.State != OperationDispatchAcknowledged || dispatch.NodeState != domain.OperationStateSucceeded {
			return fmt.Errorf("%w: PVE migration has no confirmed result", ErrConflict)
		}
		request, err := nodeproto.DecodePayload[nodeproto.PVEMigrateRequest](dispatch.Payload, 1<<20)
		if err != nil || request.Validate() != nil {
			return fmt.Errorf("stored PVE migration request is invalid")
		}
		digest, err := nodeproto.PVEMigrateInputDigest(request)
		if err != nil || digest != dispatch.InputDigest {
			return fmt.Errorf("stored PVE migration digest differs")
		}
		result, err := nodeproto.DecodePayload[nodeproto.PVEMigrateResult](dispatch.NodeResult, 1<<20)
		if err != nil || result.Validate() != nil || result.Inspection.NodeName != request.TargetNode ||
			result.Inspection.Request.GuestType != request.CurrentTarget.PVE.GuestType || result.Inspection.Request.VMID != request.CurrentTarget.PVE.VMID {
			return fmt.Errorf("stored PVE migration result differs")
		}
		operation, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		if operation.State == domain.OperationStateSucceeded {
			completed, err = tx.verifyCompletedPVEPlacement(ctx, operation, request.CurrentTarget, request.Operation.BindingGeneration)
			return err
		}
		if request.ChangesAddresses {
			if err := tx.verifyPVEMigrationNICChanges(ctx, operationID, changes, result.Inspection); err != nil {
				return err
			}
			result.Inspection = changes.Inspection
		}
		current, err := tx.CurrentBinding(ctx, request.CurrentTarget.ServerID)
		if err != nil {
			return err
		}
		intent, err := tx.getBindingIntent(ctx, operationID)
		if err != nil {
			return err
		}
		if operation.Type != domain.OperationTypeServerMigrate ||
			operation.State != domain.OperationStateRunning && operation.State != domain.OperationStateUncertain ||
			current.Generation != request.CurrentGeneration || current.IncarnationID != request.CurrentTarget.IncarnationID ||
			intent.ServerID != current.ServerID || intent.Generation != request.Operation.BindingGeneration ||
			intent.State != domain.BindingIntentReserved && intent.State != domain.BindingIntentUncertain {
			return fmt.Errorf("%w: PVE migration binding changed", ErrConflict)
		}
		var unclosed bool
		if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM meter_sources WHERE server_id = ? AND ended_at IS NULL)`, current.ServerID).Scan(&unclosed); err != nil {
			return err
		}
		if unclosed {
			return fmt.Errorf("%w: PVE migration source meter boundary is not recorded", ErrConflict)
		}
		completed, err = tx.commitPVEPlacement(ctx, operation, dispatch, pvePlacement{ServerID: current.ServerID,
			SourceHostID: current.HostID, TargetHostID: intent.HostID, Current: current, Intent: intent}, result.Inspection)
		return err
	})
	return completed, err
}
