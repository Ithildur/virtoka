package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// PVERebindPlan is the immutable acceptance boundary for one externally moved
// backend. Service identity and incarnation remain stable across placements.
type PVERebindPlan struct {
	OperationID        domain.OperationID
	ServerID           domain.ServerID
	SourceProviderID   domain.ProviderID
	TargetProviderID   domain.ProviderID
	SourceHostID       domain.HostID
	TargetHostID       domain.HostID
	TargetInstallation string
	TargetNode         string
	InventoryID        string
	ExpectedDigest     string
	ObservedAt         time.Time
	Current            domain.ServerBinding
	Intent             domain.BindingIntent
	Available          bool
}

// PVEPlacementCompletion exposes the service's confirmed target binding.
type PVEPlacementCompletion struct {
	Operation domain.Operation     `json:"operation"`
	Server    domain.Server        `json:"server"`
	Binding   domain.ServerBinding `json:"binding"`
	Reused    bool                 `json:"reused"`
}

// CreatePVERebindIntent reserves target capacity and placement before asking
// the Node to verify the accepted observation. Ordinary inventory never calls
// this path.
func (s *Platform) CreatePVERebindIntent(ctx context.Context, input domain.OperationCreate,
	capacityFreshAfter time.Time) (domain.Operation, bool, error) {
	var operation domain.Operation
	var reused bool
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		operation, reused, err = tx.createPVERebindIntent(ctx, input, capacityFreshAfter)
		return err
	})
	return operation, reused, err
}

func (tx *PlatformTx) createPVERebindIntent(ctx context.Context, input domain.OperationCreate,
	capacityFreshAfter time.Time) (domain.Operation, bool, error) {
	if input.Type != domain.OperationTypeServerRebind || capacityFreshAfter.IsZero() ||
		capacityFreshAfter.After(tx.now) {
		return domain.Operation{}, false, fmt.Errorf("%w: complete PVE rebind intent is required", ErrInvalid)
	}
	var selected domain.RebindServerIntent
	if err := json.Unmarshal(input.Input, &selected); err != nil || selected.InventoryID == "" ||
		selected.ExpectedGeneration == 0 || selected.ExpectedDigest != "" {
		return domain.Operation{}, false, fmt.Errorf("%w: PVE rebind selection is invalid", ErrInvalid)
	}
	if existingID, _, found, err := tx.idempotentOperation(ctx, input.Actor.ID, input.Idempotency); err != nil {
		return domain.Operation{}, false, err
	} else if found {
		existing, err := tx.GetOperation(ctx, existingID)
		if err != nil {
			return domain.Operation{}, false, err
		}
		if existing.Type != domain.OperationTypeServerRebind {
			return domain.Operation{}, false, fmt.Errorf("stored idempotency record does not reference a PVE rebind")
		}
		var stored domain.RebindServerIntent
		if json.Unmarshal(existing.Input, &stored) != nil || stored.InventoryID != selected.InventoryID ||
			stored.ExpectedGeneration != selected.ExpectedGeneration {
			return domain.Operation{}, false, fmt.Errorf("%w: idempotency key was already used with different input", ErrConflict)
		}
		return existing, true, nil
	}
	serverID, err := singleServerResource(input.Resources)
	if err != nil {
		return domain.Operation{}, false, err
	}
	server, err := tx.GetServer(ctx, serverID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if server.AdministrativeState != domain.AdministrativeStateEnabled {
		return domain.Operation{}, false, fmt.Errorf("%w: held Server cannot accept a new rebind", ErrConflict)
	}
	if server.Kind.ProviderKind() != domain.ProviderKindPVE ||
		server.Lifecycle != domain.ServerLifecycleActive && server.Lifecycle != domain.ServerLifecycleError {
		return domain.Operation{}, false, fmt.Errorf("%w: only an active or drifted PVE Server can be rebound", ErrConflict)
	}
	current, err := tx.CurrentBinding(ctx, serverID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if current.PVE == nil || current.Generation != selected.ExpectedGeneration ||
		current.Generation == ^uint64(0) || input.BindingGeneration != current.Generation+1 {
		return domain.Operation{}, false, fmt.Errorf("%w: current Binding generation changed", ErrConflict)
	}

	var providerID domain.ProviderID
	var targetHostID domain.HostID
	var kind domain.ServerKind
	var backendRef, classificationRaw, configRevision string
	var template bool
	var observedRaw string
	var observedTime time.Time
	if err := tx.rw.QueryRowContext(ctx, `SELECT provider_id, host_id, backend_kind, backend_ref,
		template, classification, config_revision, observed_json, observed_at
		FROM backend_inventory WHERE id = ?`, selected.InventoryID).Scan(&providerID, &targetHostID,
		&kind, &backendRef, &template, &classificationRaw, &configRevision,
		&observedRaw, &observedTime); err != nil {
		if errorsIsNoRows(err) {
			return domain.Operation{}, false, ErrNotFound
		}
		return domain.Operation{}, false, err
	}
	observedAt, err := readTime(observedTime)
	if err != nil {
		return domain.Operation{}, false, err
	}
	var observed domain.PVEBackendObservation
	if json.Unmarshal([]byte(observedRaw), &observed) != nil ||
		validatePVEObservations([]domain.PVEBackendObservation{observed}, false) != nil ||
		template || domain.BackendClassification(classificationRaw) != domain.BackendDrift ||
		targetHostID == current.HostID || kind != bindingKind(current) ||
		backendRef != bindingBackendRef(current) ||
		observed.ConfigurationDigest == "" || observed.ConfigurationDigest != configRevision ||
		observedAt.Before(capacityFreshAfter) || observedAt.After(tx.now.Add(time.Minute)) {
		return domain.Operation{}, false, fmt.Errorf("%w: drift inventory is stale or no longer matches the current Binding", ErrConflict)
	}
	selected.ExpectedDigest = observed.ConfigurationDigest
	input.Input, err = json.Marshal(selected)
	if err != nil {
		return domain.Operation{}, false, err
	}

	sourceProvider, err := tx.GetProvider(ctx, current.ProviderID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	source, err := tx.GetHost(ctx, current.HostID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	target, err := tx.GetHost(ctx, targetHostID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	targetProvider, err := tx.GetProvider(ctx, target.ProviderID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if sourceProvider.Kind != domain.ProviderKindPVE || targetProvider.Kind != domain.ProviderKindPVE ||
		sourceProvider.State != domain.ProviderStateActive || targetProvider.State != domain.ProviderStateActive ||
		source.ProviderID != current.ProviderID || source.Profile != domain.NodeProfilePVE ||
		target.ProviderID != providerID || target.Profile != domain.NodeProfilePVE ||
		target.Lifecycle != domain.HostLifecycleEnrolled || target.Maintenance || target.InstallationID == "" ||
		!targetProvider.Capabilities.Has(domain.CapabilityInventoryRead) ||
		!target.Capabilities.Has(domain.CapabilityInventoryRead) {
		return domain.Operation{}, false, fmt.Errorf("%w: target PVE Host cannot commit a rebind", ErrConflict)
	}
	var sourceCluster, targetCluster, targetNode string
	if err := tx.rw.QueryRowContext(ctx, `SELECT source.pve_cluster_identity,
		target.pve_cluster_identity, target.pve_node_name FROM hosts source, hosts target
		WHERE source.id = ? AND source.provider_id = ?
		  AND target.id = ? AND target.provider_id = ?`, current.HostID, current.ProviderID,
		targetHostID, target.ProviderID).Scan(&sourceCluster, &targetCluster, &targetNode); err != nil {
		if errorsIsNoRows(err) {
			return domain.Operation{}, false, fmt.Errorf("%w: PVE Host topology is unavailable", ErrConflict)
		}
		return domain.Operation{}, false, err
	}
	if sourceCluster != targetCluster || targetNode == "" {
		return domain.Operation{}, false, fmt.Errorf("%w: drift target is outside the current PVE cluster", ErrConflict)
	}
	resources, err := tx.currentMigrationResources(ctx, current)
	if err != nil {
		return domain.Operation{}, false, err
	}
	volumePlan, poolIDs, _, err := tx.planPVEPlacementStorage(ctx, current,
		target.ProviderID, targetHostID, capacityFreshAfter)
	if err != nil {
		return domain.Operation{}, false, err
	}
	placements, err := tx.planPlacementNICs(ctx, current, target, false, time.Time{})
	if err != nil {
		return domain.Operation{}, false, err
	}

	operationResources := []domain.ResourceRef{
		{Kind: domain.ResourceKindProvider, ID: string(current.ProviderID)},
		{Kind: domain.ResourceKindHost, ID: strconv.FormatInt(int64(current.HostID), 10)},
		{Kind: domain.ResourceKindHost, ID: strconv.FormatInt(int64(targetHostID), 10)},
		{Kind: domain.ResourceKindServer, ID: string(serverID)},
		{Kind: domain.ResourceKindBackend, ID: selected.InventoryID},
	}
	if target.ProviderID != current.ProviderID {
		operationResources = append(operationResources,
			domain.ResourceRef{Kind: domain.ResourceKindProvider, ID: string(target.ProviderID)})
	}
	for _, volume := range volumePlan {
		operationResources = append(operationResources,
			domain.ResourceRef{Kind: domain.ResourceKindVolume, ID: volume.VolumeID})
	}
	for _, id := range poolIDs {
		operationResources = append(operationResources, domain.ResourceRef{Kind: domain.ResourceKindStoragePool, ID: id})
	}
	input.Resources = placementNetworkResources(operationResources, placements)
	input.Locks = []domain.OperationLock{
		{Resource: domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(serverID)},
			Generation: input.BindingGeneration},
	}
	operation, reused, err := tx.CreateOperation(ctx, input)
	if err != nil || reused {
		return operation, reused, err
	}
	if err := tx.insertPVEPlacementVolumes(ctx, operation.ID, volumePlan); err != nil {
		return domain.Operation{}, false, err
	}
	intent := domain.BindingIntent{
		OperationID: operation.ID, ServerID: serverID, ProviderID: target.ProviderID,
		HostID: targetHostID, Generation: input.BindingGeneration,
		IncarnationID: current.IncarnationID, BackendKind: server.Kind,
		PVEGuestType: current.PVE.GuestType, State: domain.BindingIntentReserved,
		CreatedAt: tx.now, UpdatedAt: tx.now,
	}
	if err := tx.insertBindingIntent(ctx, intent); err != nil {
		return domain.Operation{}, false, err
	}
	if _, err := tx.reserveHostResources(ctx, operation.ID, target.ProviderID,
		targetHostID, serverID, resources, capacityFreshAfter); err != nil {
		return domain.Operation{}, false, err
	}
	if err := tx.reserveMigrationNICs(ctx, intent, placements, false); err != nil {
		return domain.Operation{}, false, err
	}
	boundary := observedAt
	if boundary.After(tx.now) {
		boundary = tx.now
	}
	if err := tx.closeOpenMeterSourcesIncomplete(ctx, serverID, boundary,
		"PVE placement changed without a terminal migration counter boundary"); err != nil {
		return domain.Operation{}, false, err
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE resource_reservations SET state = 'uncertain', updated_at = ?
		WHERE server_id = ? AND host_id = ? AND operation_id <> ? AND state = 'allocated'`,
		databaseTime(tx.now), serverID, current.HostID, operation.ID); err != nil {
		return domain.Operation{}, false, dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE nic_placements SET state = 'uncertain', activated_at = NULL
		WHERE nic_id IN (SELECT id FROM server_nics WHERE server_id = ? AND lifecycle = 'active')
		  AND binding_generation = ? AND host_id = ? AND state = 'active'`,
		serverID, current.Generation, current.HostID); err != nil {
		return domain.Operation{}, false, dbError(err)
	}
	detail, _ := json.Marshal(map[string]any{
		"inventory_id": selected.InventoryID, "source_host_id": current.HostID,
		"target_host_id": targetHostID, "current_generation": current.Generation,
		"target_generation": intent.Generation,
	})
	if err := tx.AppendOperationStep(ctx, operation.ID, "drift_accepted", "succeeded", detail); err != nil {
		return domain.Operation{}, false, err
	}
	return operation, false, nil
}

// PVERebindPlan returns the fixed target used by dispatch and completion.
func (s *Platform) PVERebindPlan(ctx context.Context, operationID domain.OperationID) (PVERebindPlan, error) {
	return loadPVERebindPlan(ctx, s.db, operationID)
}

func loadPVERebindPlan(ctx context.Context, queryer migrationQueryer,
	operationID domain.OperationID) (PVERebindPlan, error) {
	operation, err := getPlatformOperation(ctx, queryer, operationID)
	if err != nil {
		return PVERebindPlan{}, err
	}
	if operation.Type != domain.OperationTypeServerRebind {
		return PVERebindPlan{}, fmt.Errorf("%w: Operation is not a PVE rebind", ErrConflict)
	}
	var selected domain.RebindServerIntent
	if json.Unmarshal(operation.Input, &selected) != nil || selected.InventoryID == "" ||
		selected.ExpectedGeneration == 0 || !validPVERevision(selected.ExpectedDigest) {
		return PVERebindPlan{}, fmt.Errorf("stored PVE rebind input is invalid")
	}
	intent, err := getBindingIntent(ctx, queryer, operationID)
	if err != nil {
		return PVERebindPlan{}, err
	}
	serverID, err := singleServerResource(operation.Resources)
	if err != nil {
		return PVERebindPlan{}, err
	}
	if intent.ServerID != serverID ||
		intent.State != domain.BindingIntentReserved && intent.State != domain.BindingIntentUncertain {
		return PVERebindPlan{}, fmt.Errorf("%w: stored PVE rebind intent is invalid", ErrConflict)
	}
	current, err := currentBinding(ctx, queryer, serverID)
	if err != nil {
		return PVERebindPlan{}, err
	}
	server, err := getPlatformServer(ctx, queryer, serverID)
	if err != nil {
		return PVERebindPlan{}, err
	}
	if current.PVE == nil || current.Generation != selected.ExpectedGeneration ||
		current.Generation+1 != intent.Generation || intent.Generation != operation.BindingGeneration ||
		intent.HostID == current.HostID ||
		intent.IncarnationID != current.IncarnationID || intent.PVEGuestType != current.PVE.GuestType ||
		server.Kind != intent.BackendKind ||
		(server.Lifecycle != domain.ServerLifecycleActive && server.Lifecycle != domain.ServerLifecycleError) {
		return PVERebindPlan{}, fmt.Errorf("%w: current Binding differs from rebind intent", ErrConflict)
	}
	target, err := getPlatformHost(ctx, queryer, intent.HostID)
	if err != nil {
		return PVERebindPlan{}, err
	}
	sourceProvider, err := getPlatformProvider(ctx, queryer, current.ProviderID)
	if err != nil {
		return PVERebindPlan{}, err
	}
	targetProvider, err := getPlatformProvider(ctx, queryer, intent.ProviderID)
	if err != nil {
		return PVERebindPlan{}, err
	}
	sameCluster, err := pveProvidersShareCluster(ctx, queryer, current.ProviderID, intent.ProviderID)
	if err != nil {
		return PVERebindPlan{}, err
	}
	available := sameCluster && sourceProvider.Kind == domain.ProviderKindPVE &&
		targetProvider.Kind == domain.ProviderKindPVE && targetProvider.State == domain.ProviderStateActive &&
		target.ProviderID == intent.ProviderID && target.Profile == domain.NodeProfilePVE &&
		target.Lifecycle == domain.HostLifecycleEnrolled && !target.Maintenance && target.InstallationID != "" &&
		targetProvider.Capabilities.Has(domain.CapabilityInventoryRead) &&
		target.Capabilities.Has(domain.CapabilityInventoryRead)
	var targetNode string
	if err := queryer.QueryRowContext(ctx, `SELECT pve_node_name FROM hosts
		WHERE id = ? AND provider_id = ?`, intent.HostID, intent.ProviderID).Scan(&targetNode); err != nil {
		if errorsIsNoRows(err) {
			return PVERebindPlan{}, fmt.Errorf("%w: target PVE topology is unavailable", ErrConflict)
		}
		return PVERebindPlan{}, err
	}
	var providerID domain.ProviderID
	var hostID domain.HostID
	var kind domain.ServerKind
	var backendRef, classification, observedRaw string
	var observedTime time.Time
	var template bool
	if err := queryer.QueryRowContext(ctx, `SELECT provider_id, host_id, backend_kind, backend_ref,
		template, classification, observed_json, observed_at FROM backend_inventory WHERE id = ?`,
		selected.InventoryID).Scan(&providerID, &hostID, &kind, &backendRef, &template,
		&classification, &observedRaw, &observedTime); err != nil {
		return PVERebindPlan{}, err
	}
	var observed domain.PVEBackendObservation
	observedAt, timeErr := readTime(observedTime)
	if json.Unmarshal([]byte(observedRaw), &observed) != nil || timeErr != nil || template ||
		domain.BackendClassification(classification) != domain.BackendDrift ||
		providerID != intent.ProviderID || hostID != intent.HostID || kind != bindingKind(current) ||
		backendRef != bindingBackendRef(current) ||
		observed.ConfigurationDigest != "" && observed.ConfigurationDigest != selected.ExpectedDigest {
		return PVERebindPlan{}, fmt.Errorf("%w: accepted drift inventory changed", ErrConflict)
	}
	if _, err := pvePlacementStorage(ctx, queryer, operationID, current, intent.ProviderID); err != nil {
		return PVERebindPlan{}, err
	}
	return PVERebindPlan{
		OperationID: operation.ID, ServerID: serverID,
		SourceProviderID: current.ProviderID, TargetProviderID: intent.ProviderID,
		SourceHostID: current.HostID, TargetHostID: intent.HostID,
		TargetInstallation: target.InstallationID, TargetNode: targetNode,
		InventoryID: selected.InventoryID, ExpectedDigest: selected.ExpectedDigest,
		ObservedAt: observedAt, Current: current, Intent: intent, Available: available,
	}, nil
}

// PreparePVERebindDispatch fixes the accepted digest and target Node into the
// read-only RPC that authorizes the Binding generation change.
func (s *Platform) PreparePVERebindDispatch(ctx context.Context,
	operationID domain.OperationID) (OperationDispatch, error) {
	var dispatch OperationDispatch
	err := s.Write(ctx, func(tx *PlatformTx) error {
		if existing, err := getOperationDispatch(ctx, tx.rw, operationID); err == nil {
			dispatch = existing
			return nil
		} else if !errors.Is(err, ErrNotFound) {
			return err
		}
		operation, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		if operation.State != domain.OperationStateQueued {
			return fmt.Errorf("%w: queued rebind Operation is required", ErrConflict)
		}
		plan, err := loadPVERebindPlan(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		if plan.Intent.State != domain.BindingIntentReserved || !plan.Available ||
			tx.now.Sub(plan.ObservedAt) > 2*time.Minute || plan.ObservedAt.After(tx.now.Add(time.Minute)) {
			return fmt.Errorf("%w: accepted PVE drift is no longer available or fresh", ErrConflict)
		}
		request := nodeproto.PVERebindRequest{
			Operation: nodeproto.OperationMeta{OperationID: operation.ID,
				BindingGeneration: plan.Intent.Generation},
			Target: nodeproto.ServerTarget{ServerID: plan.ServerID,
				IncarnationID: plan.Current.IncarnationID, PVE: plan.Current.PVE},
			CurrentGeneration: plan.Current.Generation, ExpectedNode: plan.TargetNode,
			ExpectedDigest: plan.ExpectedDigest,
		}
		digest, err := nodeproto.PVERebindInputDigest(request)
		if err != nil {
			return err
		}
		request.Operation.InputDigest = digest
		payload, err := json.Marshal(request)
		if err != nil || len(payload) > 1<<20 {
			return fmt.Errorf("encode PVE rebind dispatch")
		}
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO operation_dispatches (
			operation_id, host_id, installation_id, protocol, method, payload_json,
			input_digest, state, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, 'prepared', ?)`, operation.ID, plan.TargetHostID,
			plan.TargetInstallation, nodeproto.ProtocolBusinessV1, nodeproto.MethodServerRebind,
			string(payload), digest, databaseTime(tx.now)); err != nil {
			return dbError(err)
		}
		dispatch, err = getOperationDispatch(ctx, tx.rw, operationID)
		return err
	})
	return dispatch, err
}

// CompletePVERebind switches every placement fact in one transaction after
// the Node journal proves the accepted backend still matches.
func (s *Platform) CompletePVERebind(ctx context.Context,
	operationID domain.OperationID) (PVEPlacementCompletion, error) {
	var completed PVEPlacementCompletion
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		completed, err = tx.completePVERebind(ctx, operationID)
		return err
	})
	return completed, err
}

func (tx *PlatformTx) completePVERebind(ctx context.Context,
	operationID domain.OperationID) (PVEPlacementCompletion, error) {
	dispatch, err := getOperationDispatch(ctx, tx.rw, operationID)
	if err != nil {
		return PVEPlacementCompletion{}, err
	}
	if dispatch.Method != nodeproto.MethodServerRebind || dispatch.State != OperationDispatchAcknowledged ||
		dispatch.NodeState != domain.OperationStateSucceeded || len(dispatch.NodeResult) == 0 {
		return PVEPlacementCompletion{}, fmt.Errorf("%w: rebind dispatch has no confirmed result", ErrConflict)
	}
	request, err := nodeproto.DecodePayload[nodeproto.PVERebindRequest](dispatch.Payload, 1<<20)
	if err != nil || request.Validate() != nil {
		return PVEPlacementCompletion{}, fmt.Errorf("stored PVE rebind request is invalid")
	}
	digest, err := nodeproto.PVERebindInputDigest(request)
	if err != nil || digest != dispatch.InputDigest {
		return PVEPlacementCompletion{}, fmt.Errorf("stored PVE rebind digest differs")
	}
	result, err := nodeproto.DecodePayload[nodeproto.PVERebindResult](dispatch.NodeResult, 1<<20)
	if err != nil || !result.Matches(request) {
		return PVEPlacementCompletion{}, fmt.Errorf("stored PVE rebind result is invalid")
	}
	operation, err := tx.GetOperation(ctx, operationID)
	if err != nil {
		return PVEPlacementCompletion{}, err
	}
	if operation.State == domain.OperationStateSucceeded {
		return tx.verifyCompletedPVEPlacement(ctx, operation, request.Target, request.Operation.BindingGeneration)
	}
	plan, err := loadPVERebindPlan(ctx, tx.rw, operationID)
	if err != nil {
		return PVEPlacementCompletion{}, err
	}
	if operation.State != domain.OperationStateRunning && operation.State != domain.OperationStateUncertain ||
		plan.Intent.State != domain.BindingIntentReserved && plan.Intent.State != domain.BindingIntentUncertain ||
		request.Target.ServerID != plan.ServerID || request.Target.IncarnationID != plan.Current.IncarnationID ||
		request.CurrentGeneration != plan.Current.Generation || request.ExpectedNode != plan.TargetNode ||
		request.ExpectedDigest != plan.ExpectedDigest {
		return PVEPlacementCompletion{}, fmt.Errorf("%w: PVE rebind result differs from its fixed plan", ErrConflict)
	}
	return tx.commitPVEPlacement(ctx, operation, dispatch, pvePlacement{ServerID: plan.ServerID,
		SourceHostID: plan.SourceHostID, TargetHostID: plan.TargetHostID, Current: plan.Current, Intent: plan.Intent},
		result.Inspection)
}

func (tx *PlatformTx) commitPVEPlacement(ctx context.Context, operation domain.Operation,
	dispatch OperationDispatch, placement pvePlacement, inspection nodeproto.PVEBackendInspection) (PVEPlacementCompletion, error) {
	operationID := operation.ID
	if err := tx.verifyPVEPlacementVolumes(ctx, placement, inspection); err != nil {
		return PVEPlacementCompletion{}, err
	}
	observation, err := pveObservationFromInspection(inspection)
	if err != nil {
		return PVEPlacementCompletion{}, err
	}
	inventory, err := tx.upsertPVEBackendInventory(ctx, placement.Intent.ProviderID, placement.TargetHostID,
		inspection.CapturedAt, observation, domain.BackendUnclaimed)
	if err != nil {
		return PVEPlacementCompletion{}, err
	}
	if err := tx.CloseCurrentBinding(ctx, placement.ServerID, placement.Current.Generation,
		placement.Current.IncarnationID, inspection.CapturedAt); err != nil {
		return PVEPlacementCompletion{}, err
	}
	bindingID, err := newID("binding")
	if err != nil {
		return PVEPlacementCompletion{}, err
	}
	binding, err := tx.BindServerFromInventory(ctx, BindingClaim{
		OperationID: operationID, InventoryID: inventory.ID,
		Binding: domain.ServerBinding{ID: bindingID, ServerID: placement.ServerID,
			ProviderID: placement.Intent.ProviderID, HostID: placement.TargetHostID, Generation: placement.Intent.Generation,
			IncarnationID: placement.Current.IncarnationID, PVE: placement.Current.PVE,
			BoundAt: inspection.CapturedAt},
	})
	if err != nil {
		return PVEPlacementCompletion{}, err
	}
	if err := tx.switchPlacementNetworks(ctx, placement.Intent, inspection.NICs); err != nil {
		return PVEPlacementCompletion{}, err
	}
	if err := tx.switchPVEPlacement(ctx, operationID, placement); err != nil {
		return PVEPlacementCompletion{}, err
	}
	if err := tx.refreshPVEPlacementState(ctx, operation, placement); err != nil {
		return PVEPlacementCompletion{}, err
	}
	if err := tx.bindReinstallIntent(ctx, placement.Intent, binding.ID, placement.Current); err != nil {
		return PVEPlacementCompletion{}, err
	}
	rawObservation, err := json.Marshal(observation)
	if err != nil {
		return PVEPlacementCompletion{}, err
	}
	if err := tx.recordInventoryObservation(ctx, binding, string(rawObservation),
		inspection.ConfigurationDigest, inspection.CapturedAt); err != nil {
		return PVEPlacementCompletion{}, err
	}

	action := "server.binding.rebind"
	if operation.Type == domain.OperationTypeServerMigrate {
		action = "server.binding.migrate"
	}
	before, _ := json.Marshal(map[string]any{"host_id": placement.SourceHostID, "generation": placement.Current.Generation})
	after, _ := json.Marshal(map[string]any{"host_id": placement.TargetHostID, "generation": binding.Generation})
	if _, err := tx.appendAudit(ctx, AuditCreate{RequestID: "operation:" + string(operationID),
		Actor: operation.Actor, Action: action,
		Resource:    domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(placement.ServerID)},
		OperationID: operationID, ProviderID: placement.Intent.ProviderID, HostID: placement.TargetHostID,
		ServerID: placement.ServerID, BindingGeneration: binding.Generation,
		Before: before, After: after, Result: domain.AuditSucceeded}); err != nil {
		return PVEPlacementCompletion{}, err
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE servers SET lifecycle = 'active',
		availability_zone_id = (SELECT availability_zone_id FROM hosts WHERE id = ?), updated_at = ?
		WHERE id = ? AND lifecycle IN ('active', 'error')`, placement.TargetHostID,
		databaseTime(tx.now), placement.ServerID); err != nil {
		return PVEPlacementCompletion{}, dbError(err)
	}
	server, err := tx.GetServer(ctx, placement.ServerID)
	if err != nil {
		return PVEPlacementCompletion{}, err
	}
	operation, err = tx.FinishOperation(ctx, operationID, operation.State, OperationFinish{
		State: domain.OperationStateSucceeded, Phase: "complete",
		ProviderTaskRef: dispatch.ProviderTaskRef,
	})
	if err != nil {
		return PVEPlacementCompletion{}, err
	}
	return PVEPlacementCompletion{Operation: operation,
		Server: server, Binding: binding}, nil
}

func (tx *PlatformTx) verifyCompletedPVEPlacement(ctx context.Context, operation domain.Operation,
	target nodeproto.ServerTarget, generation uint64) (PVEPlacementCompletion, error) {
	binding, err := tx.CurrentBinding(ctx, target.ServerID)
	if err != nil {
		return PVEPlacementCompletion{}, err
	}
	if binding.PVE == nil || binding.Generation != generation ||
		binding.IncarnationID != target.IncarnationID || *binding.PVE != *target.PVE {
		return PVEPlacementCompletion{}, fmt.Errorf("completed PVE rebind facts differ")
	}
	var complete int
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM servers server
		WHERE server.id = ? AND server.lifecycle = 'active'
		  AND EXISTS (SELECT 1 FROM binding_intents WHERE operation_id = ?
		    AND state = 'bound' AND binding_id = ?)
		  AND EXISTS (SELECT 1 FROM resource_reservations WHERE operation_id = ?
		    AND host_id = ? AND server_id = server.id AND state = 'allocated')
		  AND EXISTS (SELECT 1 FROM server_assignments WHERE server_id = server.id
		    AND effective_from <= ? AND (effective_until IS NULL OR effective_until > ?))
		  AND EXISTS (SELECT 1 FROM server_entitlements WHERE server_id = server.id
		    AND effective_from <= ? AND (effective_until IS NULL OR effective_until > ?))
		  AND EXISTS (SELECT 1 FROM usage_cycles WHERE server_id = server.id
		    AND state = 'open')`, binding.ServerID, operation.ID,
		binding.ID, operation.ID, binding.HostID,
		databaseTime(tx.now), databaseTime(tx.now), databaseTime(tx.now), databaseTime(tx.now)).Scan(&complete); err != nil {
		return PVEPlacementCompletion{}, err
	}
	if complete != 1 {
		return PVEPlacementCompletion{}, fmt.Errorf("completed PVE rebind facts are incomplete")
	}
	server, err := tx.GetServer(ctx, binding.ServerID)
	return PVEPlacementCompletion{Operation: operation,
		Server: server, Binding: binding, Reused: true}, err
}

func pveObservationFromInspection(inspection nodeproto.PVEBackendInspection) (domain.PVEBackendObservation, error) {
	if inspection.Validate() != nil {
		return domain.PVEBackendObservation{}, fmt.Errorf("PVE rebind inspection is invalid")
	}
	observation := domain.PVEBackendObservation{VMID: inspection.Request.VMID,
		Type: inspection.Request.GuestType, Name: inspection.Name, Power: inspection.Power,
		ConfigurationDigest: inspection.ConfigurationDigest}
	switch inspection.Spec.Kind {
	case domain.ServerKindPVEQEMU:
		observation.CPUs = inspection.Spec.PVEQEMU.QEMU.VCPUs
		observation.MemoryBytes = inspection.Spec.PVEQEMU.QEMU.MemoryBytes
	case domain.ServerKindPVELXC:
		observation.CPUs = inspection.Spec.PVELXC.Cores
		observation.MemoryBytes = inspection.Spec.PVELXC.MemoryBytes
	default:
		return domain.PVEBackendObservation{}, fmt.Errorf("PVE rebind inspection kind is invalid")
	}
	for _, disk := range inspection.Disks {
		observation.DiskBytes += disk.SizeBytes
	}
	return observation, nil
}
