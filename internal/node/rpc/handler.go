package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	nodestate "github.com/Ithildur/virtoka/internal/node/state"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

func nodeStorageResource(storage domain.StorageRef, generation uint64) nodestate.Resource {
	if storage.PoolID != "" {
		return nodestate.Resource{Kind: domain.ResourceKindStoragePool, ID: string(storage.PoolID), Generation: generation}
	}
	return nodestate.Resource{Kind: domain.ResourceKindStorageLocation, ID: string(storage.LocationID), Generation: generation}
}

func (server *Server) handleUnary(ctx context.Context, request nodeproto.Frame) nodeproto.Frame {
	spec, _ := nodeproto.LookupMethod(request.Header.Protocol, request.Header.Method)
	identity := server.state.Identity()
	if request.Header.Protocol == nodeproto.ProtocolBusinessV1 && identity.BusinessProtocol != request.Header.Protocol {
		return errorResponse(request, "protocol_mismatch", "Node business protocol does not match the request", false)
	}
	if spec.Privileged {
		if err := server.state.VerifyLease(request.Header.LeaseID, request.Header.LeaseToken); err != nil {
			return errorResponse(request, "controller_lease_invalid", "current controller lease is required", false)
		}
	}
	if capability, required := methodCapability(request.Header.Method); required && !identity.Capabilities.Has(capability) {
		return errorResponse(request, "capability_missing", "Node profile does not provide this method", false)
	}
	maximum := int(spec.MaximumPayload)
	var result any
	var failure *nodeproto.Error
	switch request.Header.Method {
	case nodeproto.MethodScheduleSync:
		result, failure = server.syncSchedules(request.Payload)
	case nodeproto.MethodScheduleReceipts:
		result, failure = server.scheduleReceipts(request.Payload)
	case nodeproto.MethodHello:
		result, failure = server.hello(request.Payload)
	case nodeproto.MethodHealth:
		result, failure = server.health(ctx, request.Payload)
	case nodeproto.MethodHostInitialize:
		result, failure = server.initializeHost(ctx, request.Payload)
	case nodeproto.MethodHostKSMApply:
		result, failure = server.applyHostKSM(ctx, request.Payload)
	case nodeproto.MethodReleaseActivate:
		result, failure = server.releaseActivate(ctx, request.Payload)
	case nodeproto.MethodReleaseRollback:
		result, failure = server.releaseRollback(request.Payload)
	case nodeproto.MethodHostIdentityStage:
		result, failure = server.stageHostIdentity(request.Payload)
	case nodeproto.MethodHostIdentityCommit:
		result, failure = server.commitHostIdentity(request.Payload)
	case nodeproto.MethodHostIdentityRevoke:
		result, failure = server.revokeHostIdentity(request.Payload)
	case nodeproto.MethodControlIdentityPrepare:
		result, failure = server.prepareControlIdentity(request.Payload)
	case nodeproto.MethodControlIdentityInstall:
		result, failure = server.installControlIdentity(request.Payload)
	case nodeproto.MethodHostRemovalPrepare:
		result, failure = server.prepareHostRemoval(request)
	case nodeproto.MethodHostRemovalCommit:
		result, failure = server.commitHostRemoval(ctx, request)
	case nodeproto.MethodLeaseAcquire:
		result, failure = server.acquireLease(request.Payload)
	case nodeproto.MethodLeaseRenew:
		result, failure = server.renewLease(request.Payload)
	case nodeproto.MethodMeterSourceEnsure:
		result, failure = server.ensureMeterSources(ctx, request.Payload)
	case nodeproto.MethodMeterSourceList:
		result, failure = server.listMeterSources(request.Payload)
	case nodeproto.MethodMeterSourceAcknowledge:
		result, failure = server.acknowledgeMeterSources(request.Payload)
	case nodeproto.MethodMeterBoundaryPlan:
		result, failure = server.planMeterBoundary(request.Payload)
	case nodeproto.MethodMeterSourceStop:
		result, failure = server.stopMeterSource(request.Payload)
	case nodeproto.MethodMeterHistoryList:
		result, failure = server.listMeterHistory(request.Payload)
	case nodeproto.MethodMeterQuotaRetire:
		result, failure = server.retireMeterQuota(request.Payload)
	case nodeproto.MethodMeterAcknowledge:
		result, failure = server.acknowledgeMeter(request.Payload)
	case nodeproto.MethodMeterIntegrityRecover:
		result, failure = server.recoverMeterIntegrity(request.Payload)
	case nodeproto.MethodInventoryGet:
		result, failure = server.inventory(ctx, request.Payload)
	case nodeproto.MethodMetricsGet:
		result, failure = server.metrics(ctx, request.Payload)
	case nodeproto.MethodConsoleCredentials:
		result, failure = server.consoleCredentials(ctx, request.Payload)
	case nodeproto.MethodProviderProbe:
		result, failure = server.providerProbe(ctx, request.Payload)
	case nodeproto.MethodNativeStorageProbe:
		result, failure = server.probeNativeStorage(ctx, request.Payload)
	case nodeproto.MethodNativeStorageQualify:
		result, failure = server.qualifyNativeStorage(ctx, request.Payload)
	case nodeproto.MethodNativeProviderArtifactGet:
		result, failure = server.nativeProviderArtifact(ctx, request.Payload)
	case nodeproto.MethodNativeProviderArtifactRelease:
		result, failure = server.releaseNativeProviderArtifact(request.Payload)
	case nodeproto.MethodOperationGet:
		result, failure = server.operation(request)
	case nodeproto.MethodOperationCancel:
		result, failure = server.cancelOperation(ctx, request)
	case nodeproto.MethodPVEVMIDNext:
		result, failure = server.nextPVEVMID(ctx, request.Payload)
	case nodeproto.MethodPVEBackendLocate:
		result, failure = server.locatePVEBackend(ctx, request.Payload)
	case nodeproto.MethodPVEBackendInspect:
		result, failure = server.inspectPVEBackend(ctx, request.Payload)
	case nodeproto.MethodServerConfigGet:
		result, failure = server.configuration(ctx, request.Payload)
	case nodeproto.MethodServerAddressesGet:
		result, failure = server.serverAddresses(ctx, request.Payload)
	case nodeproto.MethodHostNetworkApply:
		result, failure = server.applyHostNetwork(ctx, request)
	case nodeproto.MethodNICPolicyApply:
		result, failure = server.applyNICPolicies(ctx, request)
	case nodeproto.MethodNICFirewallStatus:
		result, failure = server.nicFirewallStatus(ctx, request.Payload)
	case nodeproto.MethodServerProvision:
		result, failure = server.provision(ctx, request)
	case nodeproto.MethodServerImport:
		result, failure = server.importBackend(ctx, request)
	case nodeproto.MethodServerConfigure:
		result, failure = server.configure(ctx, request)
	case nodeproto.MethodServerNormalize:
		result, failure = server.normalizeNative(ctx, request)
	case nodeproto.MethodServerReinstall:
		result, failure = server.reinstall(ctx, request)
	case nodeproto.MethodServerRescue:
		result, failure = server.rescue(ctx, request)
	case nodeproto.MethodServerMigrate:
		result, failure = server.migratePVE(ctx, request)
	case nodeproto.MethodServerRebind:
		result, failure = server.rebindPVE(ctx, request)
	case nodeproto.MethodServerPasswordReset:
		result, failure = server.passwordReset(ctx, request)
	case nodeproto.MethodServerVolumeGrow:
		result, failure = server.growVolume(ctx, request)
	case nodeproto.MethodServerVolumeChange:
		result, failure = server.changeVolume(ctx, request)
	case nodeproto.MethodServerNICChange:
		result, failure = server.changeNIC(ctx, request)
	case nodeproto.MethodServerMediaMount:
		result, failure = server.mountMedia(ctx, request)
	case nodeproto.MethodServerMediaEject:
		result, failure = server.ejectMedia(ctx, request)
	case nodeproto.MethodBackupCreate:
		result, failure = server.createBackup(ctx, request)
	case nodeproto.MethodBackupVerify:
		result, failure = server.verifyBackup(ctx, request)
	case nodeproto.MethodBackupDelete:
		result, failure = server.deleteBackup(ctx, request)
	case nodeproto.MethodBackupRestore:
		result, failure = server.restoreBackup(ctx, request)
	case nodeproto.MethodImageImport:
		result, failure = server.importImage(ctx, request)
	case nodeproto.MethodImageDelete:
		result, failure = server.deleteImage(ctx, request)
	case nodeproto.MethodDataTransferPrepare:
		result, failure = server.prepareDataTransfer(ctx, request)
	case nodeproto.MethodDataTransferAuthorize:
		result, failure = server.authorizeDataTransfer(request)
	case nodeproto.MethodDataTransferRun:
		result, failure = server.runDataTransfer(request)
	case nodeproto.MethodDataTransferStatus:
		result, failure = server.dataTransferStatus(request)
	case nodeproto.MethodDataTransferSourceComplete:
		result, failure = server.completeDataTransferSource(request)
	case nodeproto.MethodDataTransferDestroy:
		result, failure = server.destroyDataTransfer(request)
	case nodeproto.MethodNativeMigrationPreflight:
		result, failure = server.preflightNativeMigration(ctx, request)
	case nodeproto.MethodNativeMigrationSourcePrepare:
		result, failure = server.prepareNativeMigrationSource(ctx, request)
	case nodeproto.MethodNativeMigrationDestinationPrepare:
		result, failure = server.prepareNativeMigrationDestination(ctx, request)
	case nodeproto.MethodNativeMigrationDestinationActivate:
		result, failure = server.activateNativeMigrationDestination(ctx, request)
	case nodeproto.MethodNativeMigrationObserve:
		result, failure = server.observeNativeMigration(ctx, request)
	case nodeproto.MethodNativeMigrationCleanup:
		result, failure = server.cleanupNativeMigration(ctx, request)
	case nodeproto.MethodCrossMigrationSourcePrepare:
		result, failure = server.prepareCrossMigrationSource(ctx, request)
	case nodeproto.MethodCrossMigrationDestinationPrepare:
		result, failure = server.prepareCrossMigrationDestination(ctx, request)
	case nodeproto.MethodCrossMigrationDestinationActivate:
		result, failure = server.activateCrossMigrationDestination(ctx, request)
	case nodeproto.MethodCrossMigrationObserve:
		result, failure = server.observeCrossMigration(ctx, request)
	case nodeproto.MethodCrossMigrationCleanup:
		result, failure = server.cleanupCrossMigration(ctx, request)
	case nodeproto.MethodCrossMigrationArtifactsRemove:
		result, failure = server.removeCrossMigrationArtifacts(ctx, request)
	case nodeproto.MethodLiveMigrationTunnelPrepare:
		result, failure = server.prepareLiveMigrationTunnel(request)
	case nodeproto.MethodLiveMigrationTunnelAuthorize:
		result, failure = server.authorizeLiveMigrationTunnel(request)
	case nodeproto.MethodLiveMigrationArtifactStage:
		result, failure = server.stageLiveMigrationArtifacts(ctx, request)
	case nodeproto.MethodLiveMigrationSourceBegin:
		result, failure = server.beginLiveMigrationSource(ctx, request)
	case nodeproto.MethodLiveMigrationDestinationPrepare:
		result, failure = server.prepareLiveMigrationDestination(ctx, request)
	case nodeproto.MethodLiveMigrationSourcePerform:
		result, failure = server.performLiveMigrationSource(ctx, request)
	case nodeproto.MethodLiveMigrationDestinationFinish:
		result, failure = server.finishLiveMigrationDestination(ctx, request)
	case nodeproto.MethodLiveMigrationSourceConfirm:
		result, failure = server.confirmLiveMigrationSource(ctx, request)
	case nodeproto.MethodLiveMigrationDestinationResume:
		result, failure = server.resumeLiveMigrationDestination(ctx, request)
	case nodeproto.MethodLiveMigrationEndpointObserve:
		result, failure = server.observeLiveMigrationEndpoint(ctx, request)
	case nodeproto.MethodLiveMigrationEndpointRecover:
		result, failure = server.recoverLiveMigrationEndpoint(ctx, request)
	case nodeproto.MethodLiveMigrationEndpointCleanup:
		result, failure = server.cleanupLiveMigrationEndpointResolution(ctx, request)
	case nodeproto.MethodServerStart, nodeproto.MethodServerSuspend, nodeproto.MethodServerUnsuspend, nodeproto.MethodServerShutdown,
		nodeproto.MethodServerPowerOff, nodeproto.MethodServerReboot,
		nodeproto.MethodServerDestroy:
		result, failure = server.lifecycle(ctx, request)
	case nodeproto.MethodOperationInspect:
		result, failure = server.inspectLifecycle(ctx, request, false)
	case nodeproto.MethodOperationResolve:
		result, failure = server.inspectLifecycle(ctx, request, true)
	case nodeproto.MethodPVEGuestLockGet:
		result, failure = server.inspectPVEGuestLock(ctx, request)
	case nodeproto.MethodPVEGuestUnlock:
		result, failure = server.unlockPVEGuest(ctx, request)
	default:
		failure = &nodeproto.Error{Code: "capability_missing", Message: "method is not implemented by this Node release"}
	}
	if failure != nil {
		return responseWithError(request, failure)
	}
	if status, ok := result.(nodeproto.OperationStatus); ok {
		if operation, exists := server.state.Operation(status.OperationID); exists {
			if err := server.refreshQuotaPolicy(operation); err != nil {
				return errorResponse(request, "quota_policy_unavailable", "NIC quota policy could not be persisted", true)
			}
		}
	}
	payload, err := json.Marshal(result)
	if err != nil || len(payload) > maximum {
		return errorResponse(request, "internal_error", "Node response could not be encoded within protocol limits", false)
	}
	return nodeproto.Frame{Header: responseHeader(request), Payload: payload}
}

func (server *Server) applyHostNetwork(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.HostNetworkApplyRequest](frame.Payload, 1<<20)
	if err != nil || frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	return server.applyNetworkConfiguration(ctx, frame, request)
}
func (server *Server) importImage(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	defer clear(frame.Payload)
	request, err := nodeproto.DecodePayload[nodeproto.ImageImportRequest](frame.Payload, 1<<20)
	if err != nil || request.Validate() != nil || frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	transferred := false
	defer func() {
		if !transferred {
			clear(request.SourceURL)
		}
	}()
	digest, err := nodeproto.ImageImportInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch", Message: "Operation input digest does not match typed input"}
	}
	native, nativeOK := server.driver.(nativeImageImporter)
	pve, pveOK := server.driver.(pveImageImporter)
	profile := server.state.Identity().Profile
	if request.Native != nil && (!nativeOK || profile != domain.NodeProfileNativeQEMU) ||
		request.Native == nil && (!pveOK || profile != domain.NodeProfilePVE) {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "image import is unavailable"}
	}
	protected := frame.Payload
	journalRequest := request
	journalRequest.SourceURL = nil
	intent, err := json.Marshal(journalRequest)
	if err != nil {
		return nil, internalFailure()
	}
	operation, _, err := server.state.BeginOperationWithInput(nodestate.Operation{
		ID: request.Operation.OperationID, InputDigest: request.Operation.InputDigest,
		Method: frame.Header.Method, BindingGeneration: request.Operation.BindingGeneration,
		Intent: intent, Resources: []nodestate.Resource{
			{Kind: domain.ResourceKindImageRevision, ID: string(request.RevisionID), Generation: request.Operation.BindingGeneration},
			nodeStorageResource(request.Storage, request.Operation.BindingGeneration),
		},
	}, protected)
	if err != nil {
		if errors.Is(err, nodestate.ErrConflict) {
			return nil, &nodeproto.Error{Code: "operation_conflict", Message: "Operation identity or local resource lock conflicts"}
		}
		return nil, internalFailure()
	}
	transferred = true
	server.startOperationWork(operation, func(ctx context.Context, operation nodestate.Operation) {
		if operation.State != domain.OperationStateQueued {
			server.pollOperation(ctx, operation)
			return
		}
		operation, start := server.beginDataDispatch(operation)
		if !start {
			return
		}
		if request.Native != nil {
			result, err := native.ImportImage(ctx, request)
			if err != nil {
				server.finishDispatchError(operation, err, "image_import_uncertain")
				return
			}
			server.storeImageImportResult(operation, journalRequest, result, nil, "image_finalize_uncertain")
			return
		}
		task, err := pve.StartImageImport(ctx, request)
		if err != nil {
			server.finishDispatchError(operation, err, "image_import_uncertain")
			return
		}
		operation, failure := server.acceptProviderTask(operation, task)
		if failure == nil && task.Complete {
			server.finishPVEImageImport(ctx, operation, journalRequest, task, pve)
		}
	}, func() { clear(request.SourceURL) })
	return operationStatus(operation), nil
}

func (server *Server) finishPVEImageImport(ctx context.Context, operation nodestate.Operation, request nodeproto.ImageImportRequest,
	task nodeproto.ProviderTask, driver pveImageImporter) {
	if task.Succeeded {
		result, err := driver.FinalizeImageImport(ctx, request)
		server.storeImageImportResult(operation, request, result, err, "image_finalize_uncertain")
	}
}

func (server *Server) storeImageImportResult(operation nodestate.Operation, request nodeproto.ImageImportRequest,
	result nodeproto.ImageImportResult, err error, invalidPhase string) {
	if err != nil || !result.Matches(request) {
		server.persistOperationOutcome(operation, domain.OperationStateUncertain, invalidPhase, "image_import_uncertain")
		return
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return
	}
	server.persistReconciledResult(operation, domain.OperationStateSucceeded, "provider_succeeded", "", raw)
}

func (server *Server) deleteImage(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.ImageDeleteRequest](frame.Payload, 1<<20)
	if err != nil || request.Validate() != nil || frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	digest, err := nodeproto.ImageDeleteInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch", Message: "Operation input digest does not match typed input"}
	}
	profile := server.state.Identity().Profile
	driver, ok := server.driver.(imageDeleteDriver)
	if !ok || profile == domain.NodeProfilePVE && request.PVE == nil && request.PVEMedia == nil ||
		profile == domain.NodeProfileNativeQEMU && request.Native == nil {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "image deletion is unavailable"}
	}
	intent, err := json.Marshal(request)
	if err != nil {
		return nil, internalFailure()
	}
	operation, reused, err := server.state.BeginOperation(nodestate.Operation{
		ID: request.Operation.OperationID, InputDigest: request.Operation.InputDigest,
		Method: frame.Header.Method, BindingGeneration: request.Operation.BindingGeneration,
		Intent: intent, Resources: []nodestate.Resource{nodeStorageResource(request.Storage, request.Operation.BindingGeneration)},
	})
	if err != nil {
		if errors.Is(err, nodestate.ErrConflict) {
			return nil, &nodeproto.Error{Code: "operation_conflict", Message: "Operation identity or local resource lock conflicts"}
		}
		return nil, internalFailure()
	}
	if reused && operation.State.Terminal() {
		return operationStatus(operation), nil
	}
	server.startOperationWork(operation, func(ctx context.Context, operation nodestate.Operation) {
		if operation.State != domain.OperationStateQueued {
			server.pollOperation(ctx, operation)
			return
		}
		operation, start := server.beginDataDispatch(operation)
		if !start {
			return
		}
		task, err := driver.StartImageDelete(ctx, request)
		if err != nil {
			server.finishDispatchError(operation, err, "image_delete_uncertain")
			return
		}
		if task.Complete && task.Succeeded && task.Reference == "" {
			server.finishImageDelete(ctx, operation, request, task, driver)
			return
		}
		operation, failure := server.acceptProviderTask(operation, task)
		if failure == nil && task.Complete {
			server.finishImageDelete(ctx, operation, request, task, driver)
		}
	}, nil)
	return operationStatus(operation), nil
}

func (server *Server) finishImageDelete(ctx context.Context, operation nodestate.Operation, request nodeproto.ImageDeleteRequest,
	task nodeproto.ProviderTask, driver imageDeleteDriver) nodestate.Operation {
	result, state, err := driver.ReconcileImageDelete(ctx, request)
	if err == nil && state == domain.OperationStateSucceeded && result.Validate() == nil && result.CopyID == request.CopyID {
		return server.storeImageDeleteResult(operation, result)
	}
	if err == nil && (state == domain.OperationStateFailed || !task.Succeeded && state == domain.OperationStateUncertain) {
		finished, finishErr := server.state.FinishOperation(operation.ID, domain.OperationStateFailed, "image_delete_incomplete", "image_delete_incomplete")
		if finishErr == nil {
			return finished
		}
		return operation
	}
	finished, finishErr := server.state.FinishOperation(operation.ID, domain.OperationStateUncertain, "image_delete_finalize_uncertain", "image_delete_uncertain")
	if finishErr == nil {
		return finished
	}
	return operation
}

func (server *Server) storeImageDeleteResult(operation nodestate.Operation, result nodeproto.ImageDeleteResult) nodestate.Operation {
	raw, err := json.Marshal(result)
	if err != nil {
		return operation
	}
	finished, err := server.state.FinishOperationWithResult(operation.ID,
		domain.OperationStateSucceeded, "provider_succeeded", "", raw)
	if err == nil {
		return finished
	}
	return operation
}

func (server *Server) configuration(ctx context.Context, payload []byte) (any, *nodeproto.Error) {
	switch server.state.Identity().Profile {
	case domain.NodeProfilePVE:
		return server.pveConfiguration(ctx, payload)
	case domain.NodeProfileNativeQEMU:
		return server.nativeConfiguration(ctx, payload)
	default:
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "configuration read is unavailable"}
	}
}

func (server *Server) pveConfiguration(ctx context.Context, payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.PVEConfigurationGetRequest](payload, 64<<10)
	if err != nil || request.Validate() != nil {
		return nil, invalidPayload()
	}
	driver, ok := server.driver.(pveConfigurationReader)
	if !ok || server.state.Identity().Profile != domain.NodeProfilePVE {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "PVE configuration read is unavailable"}
	}
	snapshot, err := driver.Configuration(ctx, request)
	if err != nil {
		switch {
		case errors.Is(err, provider.ErrInvalidTarget):
			return nil, invalidPayload()
		default:
			return nil, &nodeproto.Error{Code: "provider_unavailable", Message: "PVE configuration is unavailable", Retryable: true}
		}
	}
	if snapshot.Validate() != nil {
		return nil, internalFailure()
	}
	return snapshot, nil
}

func (server *Server) nativeConfiguration(ctx context.Context, payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.NativeConfigurationGetRequest](payload, 2<<20)
	if err != nil || request.Validate() != nil {
		return nil, invalidPayload()
	}
	driver, ok := server.driver.(nativeConfigurationReader)
	if !ok {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "Native configuration read is unavailable"}
	}
	snapshot, err := driver.Configuration(ctx, request)
	if err != nil {
		switch {
		case errors.Is(err, provider.ErrOwnershipConflict):
			return nil, &nodeproto.Error{Code: "ownership_conflict", Message: "Native ownership marker conflicts"}
		case errors.Is(err, provider.ErrInvalidTarget):
			return nil, invalidPayload()
		case errors.Is(err, provider.ErrCapabilityMissing):
			return nil, &nodeproto.Error{Code: "capability_missing", Message: "Native configuration is outside the supported profile"}
		default:
			return nil, &nodeproto.Error{Code: "provider_unavailable", Message: "Native configuration is unavailable", Retryable: true}
		}
	}
	if snapshot.Validate() != nil {
		return nil, internalFailure()
	}
	return snapshot, nil
}

func (server *Server) serverAddresses(ctx context.Context, payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.ServerAddressesRequest](payload, 64<<10)
	if err != nil || request.Validate() != nil {
		return nil, invalidPayload()
	}
	driver, ok := server.driver.(serverAddressReader)
	if !ok {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "guest address observation is unavailable"}
	}
	response, err := driver.ServerAddresses(ctx, request)
	if err != nil {
		switch {
		case errors.Is(err, provider.ErrOwnershipConflict):
			return nil, &nodeproto.Error{Code: "ownership_conflict", Message: "QEMU ownership marker conflicts"}
		case errors.Is(err, provider.ErrInvalidTarget):
			return nil, invalidPayload()
		case errors.Is(err, provider.ErrCapabilityMissing):
			return nil, &nodeproto.Error{Code: "capability_missing", Message: "QEMU Guest Agent address observation is unavailable"}
		default:
			return nil, &nodeproto.Error{Code: "provider_unavailable", Message: "QEMU Guest Agent address observation failed", Retryable: true}
		}
	}
	if response.Validate() != nil {
		return nil, internalFailure()
	}
	return response, nil
}

func (server *Server) nextPVEVMID(ctx context.Context, payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.PVEVMIDNextRequest](payload, 64<<10)
	if err != nil || request.Validate() != nil {
		return nil, invalidPayload()
	}
	driver, ok := server.driver.(pveAllocator)
	if !ok || server.state.Identity().Profile != domain.NodeProfilePVE {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "PVE VMID allocation is unavailable"}
	}
	vmid, err := driver.NextVMID(ctx, request.Purpose, request.ExcludedVMIDs)
	if err != nil {
		switch {
		case errors.Is(err, provider.ErrCapacity):
			return nil, &nodeproto.Error{Code: "capacity_exceeded", Message: "PVE VMID range is exhausted"}
		case errors.Is(err, provider.ErrInvalidTarget):
			return nil, invalidPayload()
		default:
			return nil, &nodeproto.Error{Code: "provider_unavailable", Message: "PVE allocator is unavailable", Retryable: true}
		}
	}
	response := nodeproto.PVEVMIDNextResponse{VMID: vmid}
	if response.Validate(request.Purpose) != nil {
		return nil, internalFailure()
	}
	return response, nil
}

func (server *Server) locatePVEBackend(ctx context.Context, payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.PVEBackendLocateRequest](payload, 64<<10)
	if err != nil || request.Validate() != nil {
		return nil, invalidPayload()
	}
	driver, ok := server.driver.(pveLocator)
	if !ok || server.state.Identity().Profile != domain.NodeProfilePVE {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "PVE backend lookup is unavailable"}
	}
	located, err := driver.LocateBackend(ctx, request)
	if err != nil {
		return nil, &nodeproto.Error{Code: "provider_unavailable", Message: "PVE backend lookup failed", Retryable: true}
	}
	if located.Validate() != nil || located.Request != request {
		return nil, internalFailure()
	}
	return located, nil
}

func (server *Server) inspectPVEBackend(ctx context.Context, payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.PVEBackendLocateRequest](payload, 64<<10)
	if err != nil || request.Validate() != nil {
		return nil, invalidPayload()
	}
	driver, ok := server.driver.(pveImporter)
	if !ok || server.state.Identity().Profile != domain.NodeProfilePVE {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "PVE backend inspection is unavailable"}
	}
	inspection, err := driver.InspectBackend(ctx, request)
	if err != nil {
		switch {
		case errors.Is(err, provider.ErrInvalidTarget):
			return nil, invalidPayload()
		case errors.Is(err, provider.ErrCapabilityMissing):
			return nil, &nodeproto.Error{Code: "capability_missing", Message: "PVE backend configuration is outside the supported import profile"}
		default:
			return nil, &nodeproto.Error{Code: "provider_unavailable", Message: "PVE backend inspection failed", Retryable: true}
		}
	}
	if inspection.Validate() != nil || inspection.Request != request {
		return nil, internalFailure()
	}
	return inspection, nil
}

func (server *Server) importBackend(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	if server.state.Identity().Profile == domain.NodeProfileNativeQEMU {
		return server.importNative(ctx, frame)
	}
	return server.importPVE(ctx, frame)
}

func (server *Server) importPVE(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.PVEImportRequest](frame.Payload, 1<<20)
	if err != nil || request.Validate() != nil || frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	digest, err := nodeproto.PVEImportInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch", Message: "Operation input digest does not match typed input"}
	}
	driver, ok := server.driver.(pveImporter)
	if !ok || server.state.Identity().Profile != domain.NodeProfilePVE {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "PVE backend import is unavailable"}
	}
	operation, reused, failure := server.beginProviderOperation(frame, request.Operation, request.Target)
	if failure != nil {
		return nil, failure
	}
	if reused {
		return operationStatus(operation), nil
	}
	result, importErr := driver.ImportBackend(ctx, request)
	if importErr != nil {
		state, phase, code := domain.OperationStateUncertain, "provider_write_uncertain", "provider_import_uncertain"
		switch {
		case errors.Is(importErr, provider.ErrConfigChanged):
			state, phase, code = domain.OperationStateFailed, "provider_rejected", "config_changed"
		case errors.Is(importErr, provider.ErrOwnershipConflict):
			state, phase, code = domain.OperationStateFailed, "provider_rejected", "ownership_conflict"
		case errors.Is(importErr, provider.ErrInvalidTarget):
			state, phase, code = domain.OperationStateFailed, "provider_rejected", "provider_target_invalid"
		case errors.Is(importErr, provider.ErrCapabilityMissing):
			state, phase, code = domain.OperationStateFailed, "provider_rejected", "capability_missing"
		case errors.Is(importErr, provider.ErrProviderUnavailable):
			state, phase, code = domain.OperationStateFailed, "provider_rejected", "provider_unavailable"
		}
		operation, err = server.state.FinishOperation(operation.ID, state, phase, code)
		if err != nil {
			return nil, internalFailure()
		}
		return operationStatus(operation), nil
	}
	if result.Validate() != nil ||
		result.Inspection.Request.GuestType != request.Target.PVE.GuestType || result.Inspection.Request.VMID != request.Target.PVE.VMID {
		operation, err = server.state.FinishOperation(operation.ID, domain.OperationStateUncertain,
			"provider_result_invalid", "provider_import_uncertain")
		if err != nil {
			return nil, internalFailure()
		}
		return operationStatus(operation), nil
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return nil, internalFailure()
	}
	operation, err = server.state.FinishOperationWithResult(operation.ID, domain.OperationStateSucceeded,
		"provider_succeeded", "", raw)
	if err != nil {
		return nil, internalFailure()
	}
	return operationStatus(operation), nil
}

func (server *Server) importNative(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.NativeImportRequest](frame.Payload, 1<<20)
	if err != nil || request.Validate() != nil || frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	digest, err := nodeproto.NativeImportInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch", Message: "Operation input digest does not match typed input"}
	}
	driver, ok := server.driver.(nativeImporter)
	if !ok {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "Native backend import is unavailable"}
	}
	operation, reused, failure := server.beginProviderOperation(frame, request.Operation, request.Target)
	if failure != nil {
		return nil, failure
	}
	if reused {
		return operationStatus(operation), nil
	}
	result, importErr := driver.ImportBackend(ctx, request)
	if importErr != nil {
		state, phase, code := domain.OperationStateUncertain, "provider_write_uncertain", "provider_import_uncertain"
		vfRejection := domain.VirtFusionImportErrorCode(importErr)
		switch {
		case errors.Is(importErr, provider.ErrWriteUncertain):
			// A read-back conflict after claiming metadata is not a rejection.
		case vfRejection != "":
			state, phase, code = domain.OperationStateFailed, "provider_rejected", vfRejection
		case errors.Is(importErr, provider.ErrConfigChanged):
			state, phase, code = domain.OperationStateFailed, "provider_rejected", "config_changed"
		case errors.Is(importErr, provider.ErrOwnershipConflict):
			state, phase, code = domain.OperationStateFailed, "provider_rejected", "ownership_conflict"
		case errors.Is(importErr, provider.ErrInvalidTarget):
			state, phase, code = domain.OperationStateFailed, "provider_rejected", "provider_target_invalid"
		case errors.Is(importErr, provider.ErrCapabilityMissing):
			state, phase, code = domain.OperationStateFailed, "provider_rejected", "capability_missing"
		case errors.Is(importErr, provider.ErrProviderUnavailable):
			state, phase, code = domain.OperationStateFailed, "provider_rejected", "provider_unavailable"
		}
		operation, err = server.state.FinishOperation(operation.ID, state, phase, code)
		if err != nil {
			return nil, internalFailure()
		}
		return operationStatus(operation), nil
	}
	expected := domain.OwnershipMarker{ServerID: request.Target.ServerID,
		Generation: request.Operation.BindingGeneration, IncarnationID: request.Target.IncarnationID}
	if result.Validate() != nil || result.Observation.Marker == nil || *result.Observation.Marker != expected ||
		result.Observation.DomainUUID != request.Target.Native.DomainUUID ||
		result.PreviousConfigurationDigest != request.ExpectedDigest {
		operation, err = server.state.FinishOperation(operation.ID, domain.OperationStateUncertain,
			"provider_result_invalid", "provider_import_uncertain")
		if err != nil {
			return nil, internalFailure()
		}
		return operationStatus(operation), nil
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return nil, internalFailure()
	}
	operation, err = server.state.FinishOperationWithResult(operation.ID, domain.OperationStateSucceeded,
		"provider_succeeded", "", raw)
	if err != nil {
		return nil, internalFailure()
	}
	return operationStatus(operation), nil
}

func (server *Server) passwordReset(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	defer clear(frame.Payload)
	request, err := nodeproto.DecodePayload[nodeproto.PasswordResetRequest](frame.Payload, 64<<10)
	if err != nil || request.Validate() != nil || frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	defer clear(request.Password)
	digest, err := nodeproto.PasswordResetInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch", Message: "Operation input digest does not match typed input"}
	}
	driver, ok := server.driver.(passwordResetDriver)
	if !ok {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "password reset is unavailable"}
	}
	backend, err := backendResource(request.Target)
	if err != nil {
		return nil, invalidPayload()
	}
	journalRequest := request
	journalRequest.Password = nil
	intent, err := json.Marshal(journalRequest)
	if err != nil {
		return nil, internalFailure()
	}
	operation, reused, err := server.state.BeginOperation(nodestate.Operation{
		ID: request.Operation.OperationID, InputDigest: request.Operation.InputDigest,
		Method: frame.Header.Method, BindingGeneration: request.Operation.BindingGeneration,
		Intent: intent, Resources: []nodestate.Resource{
			{Kind: domain.ResourceKindServer, ID: string(request.Target.ServerID), Generation: request.Operation.BindingGeneration},
			backend,
		},
	})
	if err != nil {
		if errors.Is(err, nodestate.ErrConflict) {
			return nil, &nodeproto.Error{Code: "operation_conflict", Message: "Operation identity or local resource lock conflicts"}
		}
		return nil, internalFailure()
	}
	if reused {
		return operationStatus(operation), nil
	}
	runtime, done, started := server.beginOperationWork(operation.ID)
	if !started {
		operation, err = server.state.FinishOperation(operation.ID, domain.OperationStateFailed,
			"provider_rejected", "provider_busy")
		if err != nil {
			return nil, internalFailure()
		}
		return operationStatus(operation), nil
	}
	defer done()
	operation, err = server.state.BeginProviderDispatch(operation.ID, "intent_durable", "password_applying", "password_reset_unconfirmed")
	if err != nil {
		return nil, internalFailure()
	}
	workContext, cancel := context.WithTimeout(runtime, 4*time.Minute)
	defer cancel()
	result, resetErr := driver.ResetPassword(workContext, request)
	if resetErr == nil {
		resetErr = result.Validate()
	}
	if resetErr != nil {
		state, phase, code := domain.OperationStateFailed, "application_unconfirmed", "password_reset_unconfirmed"
		switch {
		case errors.Is(resetErr, provider.ErrCapabilityMissing):
			state, phase, code = domain.OperationStateFailed, "provider_rejected", "capability_missing"
		case errors.Is(resetErr, provider.ErrInvalidTarget):
			state, phase, code = domain.OperationStateFailed, "provider_rejected", "provider_target_invalid"
		case errors.Is(resetErr, provider.ErrOwnershipConflict):
			state, phase, code = domain.OperationStateFailed, "provider_rejected", "ownership_conflict"
		case errors.Is(resetErr, provider.ErrConfigChanged):
			state, phase, code = domain.OperationStateFailed, "provider_rejected", "config_changed"
		case errors.Is(resetErr, provider.ErrProviderUnavailable):
			state, phase, code = domain.OperationStateFailed, "provider_rejected", "provider_unavailable"
		}
		operation, err = server.state.FinishOperation(operation.ID, state, phase, code)
		if err != nil {
			return nil, internalFailure()
		}
		return operationStatus(operation), nil
	}
	phase := "provider_succeeded"
	if result.Application == "next_boot" {
		phase = "pending_reboot"
	}
	rawResult, err := json.Marshal(result)
	if err != nil {
		return nil, internalFailure()
	}
	operation, err = server.state.FinishOperationWithResult(operation.ID, domain.OperationStateSucceeded,
		phase, "", rawResult)
	if err != nil {
		return nil, internalFailure()
	}
	return operationStatus(operation), nil
}

func (server *Server) beginProviderOperation(frame nodeproto.Frame, meta nodeproto.OperationMeta,
	target nodeproto.ServerTarget, extra ...nodestate.Resource) (nodestate.Operation, bool, *nodeproto.Error) {
	if queuedProviderOperation(frame.Header.Method) {
		return server.beginProviderOperationWithInput(frame, meta, target, extra, frame.Payload)
	}
	return server.beginProviderOperationWithInput(frame, meta, target, extra, nil)
}

func (server *Server) beginProviderOperationWithInput(frame nodeproto.Frame, meta nodeproto.OperationMeta,
	target nodeproto.ServerTarget, extra []nodestate.Resource, payload []byte) (nodestate.Operation, bool, *nodeproto.Error) {
	backend, err := backendResource(target)
	if err != nil {
		return nodestate.Operation{}, false, invalidPayload()
	}
	resources := []nodestate.Resource{
		{Kind: domain.ResourceKindServer, ID: string(target.ServerID), Generation: meta.BindingGeneration},
		backend,
	}
	resources = append(resources, extra...)
	operation, reused, err := server.state.BeginOperationWithInput(nodestate.Operation{
		ID: meta.OperationID, InputDigest: meta.InputDigest, Method: frame.Header.Method,
		BindingGeneration: meta.BindingGeneration, Intent: frame.Payload,
		Resources: resources,
	}, payload)
	if err != nil {
		if errors.Is(err, nodestate.ErrConflict) {
			return nodestate.Operation{}, false, &nodeproto.Error{Code: "operation_conflict", Message: "Operation identity or local resource lock conflicts"}
		}
		return nodestate.Operation{}, false, internalFailure()
	}
	return operation, reused, nil
}

func clearNodeProviderArtifacts(set nodeproto.NativeProviderArtifactSet) {
	for index := range set.Artifacts {
		clear(set.Artifacts[index].Data)
	}
}

func (server *Server) migratePVE(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.PVEMigrateRequest](frame.Payload, 1<<20)
	if err != nil || request.Validate() != nil || frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	digest, err := nodeproto.PVEMigrateInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch", Message: "Operation input digest does not match typed input"}
	}
	driver, ok := server.driver.(pveMigrateDriver)
	if !ok || server.state.Identity().Profile != domain.NodeProfilePVE {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "PVE migration is unavailable"}
	}
	backend, err := backendResource(request.CurrentTarget)
	if err != nil {
		return nil, invalidPayload()
	}
	operation, _, err := server.state.BeginOperationWithInput(nodestate.Operation{
		ID: request.Operation.OperationID, InputDigest: request.Operation.InputDigest,
		Method: frame.Header.Method, BindingGeneration: request.Operation.BindingGeneration,
		Intent: frame.Payload, Resources: []nodestate.Resource{
			{Kind: domain.ResourceKindServer, ID: string(request.CurrentTarget.ServerID), Generation: request.CurrentGeneration},
			backend,
		},
	}, frame.Payload)
	if err != nil {
		if errors.Is(err, nodestate.ErrConflict) {
			return nil, &nodeproto.Error{Code: "operation_conflict", Message: "Operation identity or local resource lock conflicts"}
		}
		return nil, internalFailure()
	}
	return server.queueProviderWork(operation, func(ctx context.Context, operation nodestate.Operation) (any, *nodeproto.Error) {
		operation, err = server.state.BeginProviderDispatch(operation.ID, "intent_durable", "provider_write_started", "provider_write_uncertain")
		if err != nil {
			return nil, internalFailure()
		}
		if request.Mode != domain.PVEMigrationOffline {
			server.collector.Checkpoint()
		}
		task, dispatchErr := driver.StartMigrate(ctx, request)
		if dispatchErr != nil {
			operation, failure := server.finishDispatchError(operation, dispatchErr, "provider_migration_uncertain")
			if failure != nil {
				return nil, failure
			}
			return operationStatus(operation), nil
		}
		operation, failure := server.acceptProviderTask(operation, task)
		if failure != nil {
			return nil, failure
		}
		if task.Complete {
			operation = server.finishPVEMigrate(ctx, operation, request, task, driver)
		}
		return operationStatus(operation), nil
	})
}

func (server *Server) finishPVEMigrate(parent context.Context, operation nodestate.Operation, request nodeproto.PVEMigrateRequest,
	task nodeproto.ProviderTask, driver pveMigrateDriver) nodestate.Operation {
	if !task.Succeeded {
		finished, err := server.state.FinishOperation(operation.ID, domain.OperationStateUncertain,
			"provider_migration_uncertain", "provider_migration_uncertain")
		if err == nil {
			return finished
		}
		return operation
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	result, err := driver.FinalizeMigrate(ctx, request)
	if err != nil || result.Validate() != nil {
		finished, finishErr := server.state.FinishOperation(operation.ID, domain.OperationStateUncertain,
			"migration_finalize_uncertain", "provider_migration_uncertain")
		if finishErr == nil {
			return finished
		}
		return operation
	}
	if request.Mode != domain.PVEMigrationOffline {
		server.collector.Checkpoint()
		if handoff, ok := server.collector.QuotaHandoff(request.CurrentTarget.ServerID,
			request.CurrentGeneration, time.Now().UTC()); ok {
			result.QuotaHandoff = handoff
		}
	}
	if result.Validate() != nil {
		finished, finishErr := server.state.FinishOperation(operation.ID, domain.OperationStateUncertain,
			"meter_handoff_invalid", "provider_migration_uncertain")
		if finishErr == nil {
			return finished
		}
		return operation
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return operation
	}
	finished, err := server.state.FinishOperationWithResult(operation.ID,
		domain.OperationStateSucceeded, "provider_succeeded", "", raw)
	if err == nil {
		return finished
	}
	return operation
}

func (server *Server) rebindPVE(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.PVERebindRequest](frame.Payload, 1<<20)
	if err != nil || request.Validate() != nil || frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	digest, err := nodeproto.PVERebindInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch", Message: "Operation input digest does not match typed input"}
	}
	driver, ok := server.driver.(pveRebindDriver)
	if !ok || server.state.Identity().Profile != domain.NodeProfilePVE {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "PVE rebinding is unavailable"}
	}
	operation, reused, failure := server.beginProviderOperation(frame, request.Operation, request.Target)
	if failure != nil {
		return nil, failure
	}
	if reused {
		return operationStatus(operation), nil
	}
	result, rebindErr := driver.Rebind(ctx, request)
	if rebindErr != nil {
		state, phase, code := domain.OperationStateUncertain, "provider_write_uncertain", "provider_rebind_uncertain"
		switch {
		case errors.Is(rebindErr, provider.ErrConfigChanged):
			state, phase, code = domain.OperationStateFailed, "provider_rejected", "config_changed"
		case errors.Is(rebindErr, provider.ErrProviderBusy):
			state, phase, code = domain.OperationStateFailed, "provider_rejected", "provider_busy"
		case errors.Is(rebindErr, provider.ErrOwnershipConflict):
			state, phase, code = domain.OperationStateFailed, "provider_rejected", "ownership_conflict"
		case errors.Is(rebindErr, provider.ErrInvalidTarget):
			state, phase, code = domain.OperationStateFailed, "provider_rejected", "provider_target_invalid"
		case errors.Is(rebindErr, provider.ErrCapabilityMissing):
			state, phase, code = domain.OperationStateFailed, "provider_rejected", "capability_missing"
		case errors.Is(rebindErr, provider.ErrProviderUnavailable):
			state, phase, code = domain.OperationStateFailed, "provider_rejected", "provider_unavailable"
		}
		operation, err = server.state.FinishOperation(operation.ID, state, phase, code)
		if err != nil {
			return nil, internalFailure()
		}
		return operationStatus(operation), nil
	}
	if !result.Matches(request) {
		operation, err = server.state.FinishOperation(operation.ID, domain.OperationStateUncertain,
			"provider_result_invalid", "provider_rebind_uncertain")
		if err != nil {
			return nil, internalFailure()
		}
		return operationStatus(operation), nil
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return nil, internalFailure()
	}
	operation, err = server.state.FinishOperationWithResult(operation.ID, domain.OperationStateSucceeded,
		"provider_succeeded", "", raw)
	if err != nil {
		return nil, internalFailure()
	}
	return operationStatus(operation), nil
}

func validProviderTaskReference(reference string) bool {
	return reference != "" && len(reference) <= 512 && !strings.ContainsAny(reference, "\x00\r\n")
}

func clearInitialCredential(credential *nodeproto.InitialCredential) {
	if credential == nil {
		return
	}
	clear(credential.Password)
	credential.Password = nil
}

func (server *Server) finishDispatchError(operation nodestate.Operation, dispatchErr error, uncertainCode string) (nodestate.Operation, *nodeproto.Error) {
	state := domain.OperationStateUncertain
	phase := "provider_acceptance_unknown"
	code := uncertainCode
	vfCode := domain.VirtFusionImportErrorCode(dispatchErr)
	if !errors.Is(dispatchErr, provider.ErrWriteUncertain) && (errors.Is(dispatchErr, provider.ErrCapabilityMissing) || errors.Is(dispatchErr, provider.ErrInvalidTarget) ||
		errors.Is(dispatchErr, provider.ErrOwnershipConflict) || errors.Is(dispatchErr, provider.ErrProviderUnavailable) ||
		errors.Is(dispatchErr, provider.ErrProviderBusy) || errors.Is(dispatchErr, provider.ErrSourceUnavailable) ||
		errors.Is(dispatchErr, provider.ErrContentInvalid) || errors.Is(dispatchErr, provider.ErrConfigChanged) || vfCode != "") {
		state = domain.OperationStateFailed
		phase = "provider_rejected"
		switch {
		case vfCode != "":
			code = vfCode
		case errors.Is(dispatchErr, provider.ErrCapabilityMissing):
			code = "capability_missing"
		case errors.Is(dispatchErr, provider.ErrProviderUnavailable):
			code = "provider_unavailable"
		case errors.Is(dispatchErr, provider.ErrProviderBusy):
			code = "provider_busy"
		case errors.Is(dispatchErr, provider.ErrOwnershipConflict):
			code = "ownership_conflict"
		case errors.Is(dispatchErr, provider.ErrSourceNotFound):
			phase, code = "source_rejected", "image_source_not_found"
		case errors.Is(dispatchErr, provider.ErrSourceUnavailable):
			phase, code = "source_rejected", "source_unavailable"
		case errors.Is(dispatchErr, provider.ErrContentInvalid):
			phase, code = "content_rejected", "content_invalid"
		case errors.Is(dispatchErr, provider.ErrConfigChanged):
			code = "config_changed"
		default:
			code = "provider_target_invalid"
		}
	}
	finished, err := server.state.FinishOperation(operation.ID, state, phase, code)
	if err != nil {
		return operation, internalFailure()
	}
	return finished, nil
}

func (server *Server) acceptProviderTask(operation nodestate.Operation, task nodeproto.ProviderTask) (nodestate.Operation, *nodeproto.Error) {
	if task.Reference == "" || len(task.Reference) > 512 || strings.ContainsAny(task.Reference, "\x00\r\n") {
		finished, err := server.state.FinishOperation(operation.ID, domain.OperationStateUncertain,
			"provider_acceptance_invalid", "provider_task_identity_invalid")
		if err != nil {
			return operation, internalFailure()
		}
		return finished, nil
	}
	var accepted nodestate.Operation
	var err error
	if operation.Phase == "provider_dispatching" || operation.Phase == "provider_write_started" {
		accepted, err = server.state.RecordProviderAcceptanceAfterDispatch(operation.ID, operation.Phase, task.Reference, "provider_accepted")
	} else {
		accepted, err = server.state.RecordProviderAcceptance(operation.ID, task.Reference)
	}
	if err != nil {
		return operation, internalFailure()
	}
	return accepted, nil
}

func (server *Server) rescue(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	defer clear(frame.Payload)
	request, err := nodeproto.DecodePayload[nodeproto.NativeRescueRequest](frame.Payload, 1<<20)
	if err != nil || request.Validate() != nil ||
		frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	defer clearInitialCredential(request.InitialCredential)
	digest, err := nodeproto.NativeRescueInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch", Message: "Operation input digest does not match typed input"}
	}
	driver, ok := server.driver.(nativeRescueDriver)
	if !ok || server.state.Identity().Profile != domain.NodeProfileNativeQEMU {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "Native rescue is unavailable"}
	}
	intent, err := json.Marshal(request.DurableIntent())
	if err != nil {
		return nil, internalFailure()
	}
	durableFrame := frame
	durableFrame.Payload = intent
	operation, reused, failure := server.beginProviderOperation(durableFrame,
		request.Operation, request.Target, nodestate.Resource{
			Kind: domain.ResourceKindRescueSession, ID: request.SessionID,
			Generation: request.Operation.BindingGeneration,
		}, nicPolicyResource())
	if failure != nil {
		return nil, failure
	}
	if reused {
		return operationStatus(operation), nil
	}
	var result nodeproto.NativeRescueResult
	if request.Action == nodeproto.RescueEnter {
		result, err = driver.EnterRescue(ctx, request)
	} else {
		result, err = driver.ExitRescue(ctx, request)
	}
	if err != nil {
		result, state, reconcileErr := driver.ReconcileRescue(ctx, request)
		switch state {
		case domain.OperationStateSucceeded:
			if reconcileErr == nil && result.Matches(request) {
				return server.finishRescue(operation, result)
			}
		case domain.OperationStateFailed:
			if reconcileErr == nil {
				finished, finishErr := server.state.FinishOperation(operation.ID,
					domain.OperationStateFailed, "provider_not_applied", "confirmed_not_executed")
				if finishErr != nil {
					return nil, internalFailure()
				}
				return operationStatus(finished), nil
			}
		}
		finished, finishErr := server.state.FinishOperation(operation.ID,
			domain.OperationStateUncertain, "rescue_reconcile_pending", "provider_rescue_uncertain")
		if finishErr != nil {
			return nil, internalFailure()
		}
		return operationStatus(finished), nil
	}
	if !result.Matches(request) {
		finished, finishErr := server.state.FinishOperation(operation.ID,
			domain.OperationStateUncertain, "rescue_result_invalid", "provider_rescue_uncertain")
		if finishErr != nil {
			return nil, internalFailure()
		}
		return operationStatus(finished), nil
	}
	return server.finishRescue(operation, result)
}

func (server *Server) finishRescue(operation nodestate.Operation,
	result nodeproto.NativeRescueResult) (any, *nodeproto.Error) {
	raw, err := json.Marshal(result)
	if err != nil {
		return nil, internalFailure()
	}
	finished, err := server.state.FinishOperationWithResult(operation.ID,
		domain.OperationStateSucceeded, "provider_succeeded", "", raw)
	if err != nil {
		return nil, internalFailure()
	}
	return operationStatus(finished), nil
}

func methodCapability(method nodeproto.Method) (domain.Capability, bool) {
	switch method {
	case nodeproto.MethodScheduleSync, nodeproto.MethodScheduleReceipts:
		return domain.CapabilityLocalSchedules, true
	case nodeproto.MethodInventoryGet, nodeproto.MethodProviderProbe, nodeproto.MethodNativeStorageProbe:
		return domain.CapabilityInventoryRead, true
	case nodeproto.MethodNativeStorageQualify:
		return domain.CapabilityStorageWrite, true
	case nodeproto.MethodNativeProviderArtifactGet:
		return domain.CapabilityServerImport, true
	case nodeproto.MethodNativeProviderArtifactRelease:
		return domain.CapabilityServerMigrate, true
	case nodeproto.MethodMetricsGet:
		return domain.CapabilityMetricsRead, true
	case nodeproto.MethodServerConfigGet:
		return domain.CapabilityServerConfigure, true
	case nodeproto.MethodServerAddressesGet:
		return domain.CapabilityServerAddressRead, true
	case nodeproto.MethodHostNetworkApply, nodeproto.MethodNICPolicyApply, nodeproto.MethodNICFirewallStatus:
		return domain.CapabilityNetworkWrite, true
	case nodeproto.MethodPVEVMIDNext, nodeproto.MethodServerProvision:
		return domain.CapabilityServerProvision, true
	case nodeproto.MethodPVEBackendLocate, nodeproto.MethodPVEBackendInspect:
		return domain.CapabilityInventoryRead, true
	case nodeproto.MethodServerImport:
		return domain.CapabilityServerImport, true
	case nodeproto.MethodServerStart:
		return domain.CapabilityServerStart, true
	case nodeproto.MethodServerSuspend:
		return domain.CapabilityServerSuspend, true
	case nodeproto.MethodServerUnsuspend:
		return domain.CapabilityServerUnsuspend, true
	case nodeproto.MethodServerShutdown:
		return domain.CapabilityServerShutdown, true
	case nodeproto.MethodServerPowerOff:
		return domain.CapabilityServerPowerOff, true
	case nodeproto.MethodServerReboot:
		return domain.CapabilityServerReboot, true
	case nodeproto.MethodServerConfigure:
		return domain.CapabilityServerConfigure, true
	case nodeproto.MethodServerNormalize:
		return domain.CapabilityServerConfigure, true
	case nodeproto.MethodServerReinstall:
		return domain.CapabilityServerReinstall, true
	case nodeproto.MethodServerRescue:
		return domain.CapabilityServerRescue, true
	case nodeproto.MethodServerDestroy:
		return domain.CapabilityServerDestroy, true
	case nodeproto.MethodPVEGuestLockGet, nodeproto.MethodPVEGuestUnlock:
		return domain.CapabilityServerUnlock, true
	case nodeproto.MethodServerMigrate:
		return domain.CapabilityServerMigrate, true
	case nodeproto.MethodNativeMigrationPreflight, nodeproto.MethodNativeMigrationSourcePrepare,
		nodeproto.MethodNativeMigrationDestinationPrepare,
		nodeproto.MethodNativeMigrationDestinationActivate, nodeproto.MethodNativeMigrationObserve,
		nodeproto.MethodNativeMigrationCleanup:
		return domain.CapabilityServerMigrate, true
	case nodeproto.MethodCrossMigrationSourcePrepare, nodeproto.MethodCrossMigrationDestinationPrepare,
		nodeproto.MethodCrossMigrationDestinationActivate, nodeproto.MethodCrossMigrationObserve,
		nodeproto.MethodCrossMigrationCleanup:
		return domain.CapabilityServerMigrate, true
	case nodeproto.MethodLiveMigrationTunnelPrepare, nodeproto.MethodLiveMigrationTunnelAuthorize,
		nodeproto.MethodLiveMigrationArtifactStage, nodeproto.MethodLiveMigrationSourceBegin,
		nodeproto.MethodLiveMigrationDestinationPrepare, nodeproto.MethodLiveMigrationSourcePerform,
		nodeproto.MethodLiveMigrationDestinationFinish, nodeproto.MethodLiveMigrationSourceConfirm,
		nodeproto.MethodLiveMigrationDestinationResume,
		nodeproto.MethodLiveMigrationEndpointObserve, nodeproto.MethodLiveMigrationEndpointRecover,
		nodeproto.MethodLiveMigrationEndpointCleanup:
		return domain.CapabilityServerMigrate, true
	case nodeproto.MethodServerRebind:
		return domain.CapabilityServerConfigure, true
	case nodeproto.MethodServerPasswordReset:
		return domain.CapabilityServerPasswordReset, true
	case nodeproto.MethodServerVolumeGrow:
		return domain.CapabilityStorageWrite, true
	case nodeproto.MethodServerVolumeChange:
		return domain.CapabilityStorageWrite, true
	case nodeproto.MethodServerNICChange:
		return domain.CapabilityNetworkWrite, true
	case nodeproto.MethodServerMediaMount, nodeproto.MethodServerMediaEject:
		return domain.CapabilityMediaWrite, true
	case nodeproto.MethodBackupCreate, nodeproto.MethodBackupVerify:
		return domain.CapabilityBackupCreate, true
	case nodeproto.MethodBackupDelete:
		return domain.CapabilityBackupDelete, true
	case nodeproto.MethodBackupRestore:
		return domain.CapabilityBackupRestore, true
	case nodeproto.MethodImageImport:
		return domain.CapabilityImageImport, true
	case nodeproto.MethodImageDelete:
		return domain.CapabilityImageDelete, true
	case nodeproto.MethodDataTransferPrepare, nodeproto.MethodDataTransferAuthorize,
		nodeproto.MethodDataTransferRun, nodeproto.MethodDataTransferStatus,
		nodeproto.MethodDataTransferSourceComplete, nodeproto.MethodDataTransferDestroy:
		return domain.CapabilityDataTransferServe, true
	case nodeproto.MethodMeterSourceEnsure, nodeproto.MethodMeterSourceList,
		nodeproto.MethodMeterSourceAcknowledge,
		nodeproto.MethodMeterBoundaryPlan, nodeproto.MethodMeterSourceStop, nodeproto.MethodMeterHistoryList,
		nodeproto.MethodMeterQuotaRetire,
		nodeproto.MethodMeterPull, nodeproto.MethodMeterAcknowledge,
		nodeproto.MethodMeterIntegrityRecover:
		return domain.CapabilityMeterRead, true
	case nodeproto.MethodConsoleOpen, nodeproto.MethodConsoleCredentials:
		return domain.CapabilityServerConsole, true
	default:
		return "", false
	}
}

func (server *Server) providerProbe(ctx context.Context, payload []byte) (any, *nodeproto.Error) {
	if _, err := nodeproto.DecodePayload[nodeproto.EmptyRequest](payload, 64<<10); err != nil {
		return nil, invalidPayload()
	}
	probe, err := server.driver.ProviderProbe(ctx)
	if err != nil {
		server.logger.Error("Provider probe failed", "error", err)
		return nil, &nodeproto.Error{Code: "provider_unavailable", Message: "Provider probe is unavailable",
			Retryable: true, Details: diagnosticDetails(err)}
	}
	identity := server.state.Identity()
	if err := probe.ValidateFor(identity.Profile, identity.Capabilities); err != nil {
		server.logger.Error("Provider probe violates the signed Node release contract",
			"release_profile", identity.Profile,
			"release_capabilities", identity.Capabilities,
			"probe_profile", probe.Profile,
			"probe_capabilities", probe.Capabilities,
			"error", err)
		return nil, &nodeproto.Error{
			Code: "release_contract_invalid", Message: "Provider capabilities exceed the signed Node release",
		}
	}
	return probe, nil
}

func diagnosticDetails(err error) map[string]string {
	diagnostic := strings.ReplaceAll(strings.ToValidUTF8(err.Error(), ""), "\x00", "")
	diagnostic = strings.Join(strings.Fields(diagnostic), " ")
	diagnostic = strings.ToValidUTF8(diagnostic[:min(len(diagnostic), 256)], "")
	if diagnostic == "" {
		return nil
	}
	return map[string]string{"diagnostic": diagnostic}
}

func (server *Server) inventory(ctx context.Context, payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.InventoryRequest](payload, 64<<10)
	if err != nil {
		return nil, invalidPayload()
	}
	identity := server.state.Identity()
	if request.IncludePVEConfiguration && identity.Profile != domain.NodeProfilePVE ||
		request.NativeStatusOnly && (identity.Profile != domain.NodeProfileNativeQEMU || request.IncludeNetwork || len(request.NativeLocations) != 0) {
		return nil, invalidPayload()
	}
	inventory, err := server.driver.Inventory(ctx, request)
	if err != nil {
		return nil, &nodeproto.Error{Code: "provider_unavailable", Message: "Provider inventory is unavailable", Retryable: true}
	}
	if request.IncludeNetwork && server.networkConfiguration != nil {
		configuration, err := server.networkConfiguration.Snapshot()
		if err != nil {
			server.logger.Warn("read persistent network configuration", "error", err)
			configuration = domain.NetworkConfiguration{Interfaces: []domain.InterfaceConfiguration{}, Problem: "network_configuration_unreadable"}
		}
		inventory.NetworkConfiguration = &configuration
	}
	if inventory.Profile != identity.Profile || inventory.Validate() != nil ||
		(inventory.NativeStatus != nil) != request.NativeStatusOnly ||
		inventory.PVE != nil && inventory.PVE.ConfigurationIncluded != request.IncludePVEConfiguration {
		return nil, internalFailure()
	}
	return inventory, nil
}

func (server *Server) probeNativeStorage(ctx context.Context, payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.NativeStorageProbeRequest](payload, 64<<10)
	if err != nil || request.Validate() != nil || server.state.Identity().Profile != domain.NodeProfileNativeQEMU {
		return nil, invalidPayload()
	}
	driver, ok := server.driver.(nativeStorageProber)
	if !ok {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "Native StorageLocation probing is unavailable"}
	}
	response, err := driver.ProbeStorageLocation(ctx, request)
	if err != nil {
		if errors.Is(err, provider.ErrInvalidTarget) {
			return nil, invalidPayload()
		}
		return nil, &nodeproto.Error{Code: "provider_unavailable", Message: "Native StorageLocation probe failed", Retryable: true}
	}
	if response.Validate() != nil {
		return nil, internalFailure()
	}
	return response, nil
}

func (server *Server) qualifyNativeStorage(ctx context.Context, payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.NativeStorageQualificationRequest](payload, 64<<10)
	if err != nil || request.Validate() != nil || server.state.Identity().Profile != domain.NodeProfileNativeQEMU {
		return nil, invalidPayload()
	}
	driver, ok := server.driver.(nativeStorageQualifier)
	if !ok {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "Native StorageLocation qualification is unavailable"}
	}
	response, err := driver.QualifyStorageLocation(ctx, request)
	if err != nil {
		if errors.Is(err, provider.ErrInvalidTarget) {
			return nil, invalidPayload()
		}
		return nil, &nodeproto.Error{Code: "provider_unavailable", Message: "Native StorageLocation qualification failed", Retryable: true}
	}
	if response.Validate() != nil {
		return nil, internalFailure()
	}
	return response, nil
}

func (server *Server) nativeProviderArtifact(ctx context.Context, payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.NativeProviderArtifactRequest](payload, 64<<10)
	if err != nil || request.Validate() != nil || server.state.Identity().Profile != domain.NodeProfileNativeQEMU {
		return nil, invalidPayload()
	}
	driver, ok := server.driver.(nativeProviderArtifactReader)
	if !ok {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "Native Provider artifact read is unavailable"}
	}
	artifacts, err := driver.ProviderArtifacts(ctx, request)
	if err != nil {
		if errors.Is(err, provider.ErrProviderBusy) {
			return nil, &nodeproto.Error{Code: "provider_busy", Message: "Native takeover requires a stopped guest"}
		}
		if code := domain.VirtFusionImportErrorCode(err); code != "" {
			return nil, &nodeproto.Error{Code: code, Message: "VirtFusion network policy verification failed"}
		}
		switch {
		case errors.Is(err, provider.ErrConfigChanged):
			return nil, &nodeproto.Error{Code: "config_changed", Message: "Native configuration changed"}
		case errors.Is(err, provider.ErrOwnershipConflict):
			return nil, &nodeproto.Error{Code: "ownership_conflict", Message: "Native ownership marker conflicts"}
		case errors.Is(err, provider.ErrInvalidTarget):
			return nil, invalidPayload()
		case errors.Is(err, provider.ErrCapabilityMissing):
			return nil, &nodeproto.Error{Code: "capability_missing", Message: "Native Provider dependency read is unavailable"}
		default:
			return nil, &nodeproto.Error{Code: "provider_unavailable", Message: "Native Provider artifact is unavailable", Retryable: true}
		}
	}
	if artifacts.Validate() != nil {
		return nil, internalFailure()
	}
	return artifacts, nil
}

func (server *Server) releaseNativeProviderArtifact(payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.NativeProviderArtifactReleaseRequest](payload, 64<<10)
	if err != nil || request.Validate() != nil || server.state.Identity().Profile != domain.NodeProfileNativeQEMU {
		return nil, invalidPayload()
	}
	artifacts, err := server.state.ProviderArtifacts(request.OperationID)
	if errors.Is(err, os.ErrNotExist) {
		return struct{}{}, nil
	}
	if err != nil {
		return nil, internalFailure()
	}
	defer clearNodeProviderArtifacts(artifacts)
	if artifacts.Digest != request.ArtifactSetDigest {
		return nil, &nodeproto.Error{Code: "config_changed", Message: "Native Provider artifact identity changed"}
	}
	if err := server.state.DeleteProviderArtifacts(request.OperationID); err != nil {
		return nil, internalFailure()
	}
	return struct{}{}, nil
}

func (server *Server) metrics(ctx context.Context, payload []byte) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.MetricsRequest](payload, 64<<10)
	if err != nil {
		return nil, invalidPayload()
	}
	metrics, err := server.driver.Metrics(ctx, request)
	if err != nil {
		if errors.Is(err, provider.ErrCapabilityMissing) {
			return nil, &nodeproto.Error{Code: "capability_missing", Message: "Provider metrics are unavailable"}
		}
		return nil, &nodeproto.Error{Code: "provider_unavailable", Message: "Provider metrics are unavailable", Retryable: true}
	}
	identity := server.state.Identity()
	if metrics.Profile != identity.Profile || metrics.Validate() != nil {
		return nil, internalFailure()
	}
	return metrics, nil
}

func (server *Server) operation(frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.OperationGetRequest](frame.Payload, 64<<10)
	if err != nil || request.OperationID == "" ||
		frame.Header.OperationID != "" && frame.Header.OperationID != string(request.OperationID) {
		return nil, invalidPayload()
	}
	operation, exists := server.state.Operation(request.OperationID)
	if !exists {
		return nil, &nodeproto.Error{Code: "operation_not_found", Message: "Node Operation does not exist"}
	}
	return server.operationStatus(operation), nil
}

func (server *Server) cancelOperation(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.OperationCancelRequest](frame.Payload, 64<<10)
	if err != nil || request.Validate() != nil || frame.Header.OperationID != string(request.OperationID) {
		return nil, invalidPayload()
	}
	operation, dispatch, err := server.state.RequestOperationCancel(
		request.OperationID, request.InputDigest, request.ProviderTaskRef,
		replayableQueuedOperation,
	)
	if err != nil {
		switch {
		case errors.Is(err, os.ErrNotExist):
			return nil, &nodeproto.Error{Code: "operation_not_found", Message: "Node Operation does not exist"}
		case errors.Is(err, nodestate.ErrConflict):
			return nil, &nodeproto.Error{Code: "operation_conflict", Message: "Operation is not cancellable or its identity changed"}
		default:
			return nil, internalFailure()
		}
	}
	if !dispatch {
		return operationStatus(operation), nil
	}
	if err := server.driver.CancelTask(ctx, operation.ProviderTaskRef); err != nil {
		operation, persistErr := server.state.FinishOperation(operation.ID, domain.OperationStateUncertain,
			"provider_cancel_uncertain", "provider_cancel_uncertain")
		if persistErr != nil {
			return nil, internalFailure()
		}
		return operationStatus(operation), nil
	}
	operation, err = server.state.RecordCancellationAccepted(operation.ID)
	if err != nil {
		return nil, internalFailure()
	}
	return operationStatus(operation), nil
}

func (server *Server) lifecycle(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.LifecycleRequest](frame.Payload, 8<<20)
	if err != nil || request.Operation.Validate() != nil || request.Target.Validate() != nil ||
		frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	digest, err := nodeproto.LifecycleInputDigest(frame.Header.Method, request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch", Message: "Operation input digest does not match typed input"}
	}
	backend, err := backendResource(request.Target)
	if err != nil {
		return nil, invalidPayload()
	}
	var effectivePolicies []domain.EffectiveNICPolicy
	if request.NativePolicy != nil {
		identity := server.state.Identity()
		_, policyOK := server.driver.(nicPolicyDriver)
		_, lifecycleOK := server.driver.(nativePolicyLifecycleDriver)
		if !policyOK || !lifecycleOK || identity.Profile != domain.NodeProfileNativeQEMU ||
			request.NativePolicy.InstallationID != identity.InstallationID {
			return nil, &nodeproto.Error{Code: "capability_missing", Message: "Native lifecycle policy is unavailable"}
		}
		effectivePolicies, err = request.NativePolicy.Compile()
		if err != nil {
			return nil, invalidPayload()
		}
	}
	resources := []nodestate.Resource{
		{Kind: domain.ResourceKindServer, ID: string(request.Target.ServerID), Generation: request.Operation.BindingGeneration},
		backend,
	}
	if request.NativePolicy != nil {
		resources = append(resources, nicPolicyResource())
	}
	operation, _, err := server.state.BeginOperation(nodestate.Operation{
		ID: request.Operation.OperationID, InputDigest: request.Operation.InputDigest,
		Method: frame.Header.Method, BindingGeneration: request.Operation.BindingGeneration,
		Intent: frame.Payload, Resources: resources,
	})
	if err != nil {
		if errors.Is(err, nodestate.ErrConflict) {
			return nil, &nodeproto.Error{Code: "operation_conflict", Message: "Operation identity or local resource lock conflicts"}
		}
		return nil, internalFailure()
	}
	server.startOperationWork(operation, func(ctx context.Context, operation nodestate.Operation) {
		if operation.State != domain.OperationStateQueued {
			server.pollOperation(ctx, operation)
			return
		}
		current, release, claimed := server.beginOperationCall(operation.ID)
		if !claimed {
			return
		}
		defer release()
		if request.MigrationRollbackID != "" {
			sourceID, err := server.state.MigrationRollbackSource(request)
			if err != nil {
				return
			}
			if _, busy := server.operationCalls.LoadOrStore(sourceID, struct{}{}); busy {
				return
			}
			defer server.operationCalls.Delete(sourceID)
		}
		if dataOperation(current.Method) {
			var admitted bool
			current, admitted = server.beginDataDispatch(current)
			if !admitted {
				return
			}
		} else {
			var err error
			current, err = server.state.BeginProviderDispatch(current.ID, "intent_durable", "provider_dispatching", "provider_dispatch_uncertain")
			if err != nil {
				return
			}
		}
		if current.Method != nodeproto.MethodServerShutdown && !dataOperation(current.Method) {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, 2*time.Minute)
			defer cancel()
		}
		if _, failure := server.executeLifecycle(ctx, current.Method, request, current, effectivePolicies); failure != nil {
			server.recordReconcileError(current, "lifecycle_result_unavailable", fmt.Errorf("%s: %s", failure.Code, failure.Message))
		}
	}, nil)
	if current, exists := server.state.Operation(operation.ID); exists {
		operation = current
	}
	return server.operationStatus(operation), nil
}

func (server *Server) executeLifecycle(ctx context.Context, method nodeproto.Method,
	request nodeproto.LifecycleRequest, operation nodestate.Operation, effectivePolicies []domain.EffectiveNICPolicy) (any, *nodeproto.Error) {
	var err error
	if request.NativePolicy != nil {
		policyDriver := server.driver.(nicPolicyDriver)
		if _, err := server.applyNICPolicySnapshot(ctx, *request.NativePolicy, effectivePolicies, policyDriver); err != nil {
			state, phase, code := domain.OperationStateUncertain, "nic_policy_apply_uncertain", "nic_policy_uncertain"
			if errors.Is(err, errNICPolicyStale) {
				state, phase, code = domain.OperationStateFailed, "nic_policy_stale", "config_changed"
			} else if errors.Is(err, errNICPolicyClock) {
				state, phase, code = domain.OperationStateFailed, "nic_policy_rejected", "clock_unsynchronized"
			}
			operation, err = server.state.FinishOperation(operation.ID, state, phase, code)
			if err != nil {
				return nil, internalFailure()
			}
			return operationStatus(operation), nil
		}
	}

	var task nodeproto.ProviderTask
	var dispatchErr error
	// Preserve the latest counter observation without ending the source: a
	// shutdown request can leave the guest running or have an unknown result.
	server.collector.Checkpoint()
	if request.NativePolicy != nil {
		driver := server.driver.(nativePolicyLifecycleDriver)
		task, dispatchErr = driver.StartLifecycleWithPolicy(ctx, method,
			request.Target, request.Operation.BindingGeneration, effectivePolicies)
	} else if method == nodeproto.MethodServerDestroy && request.Target.Native != nil {
		driver, ok := server.driver.(nativeDestroyDriver)
		if !ok {
			operation, err = server.state.FinishOperation(operation.ID, domain.OperationStateFailed,
				"destroy_not_started", "capability_missing")
			if err != nil {
				return nil, internalFailure()
			}
			return operationStatus(operation), nil
		}
		task, dispatchErr = driver.StartDestroy(ctx, request.Target,
			request.Operation.BindingGeneration, request.NativeDestroyVolumes)
	} else if request.ForceStop && method == nodeproto.MethodServerSuspend {
		driver, ok := server.driver.(interface {
			SuspendAndStop(context.Context, nodeproto.ServerTarget, uint64) (nodeproto.ProviderTask, error)
		})
		if !ok {
			dispatchErr = provider.ErrCapabilityMissing
		} else {
			task, dispatchErr = driver.SuspendAndStop(ctx, request.Target, request.Operation.BindingGeneration)
		}
	} else if request.ForceStop {
		driver, ok := server.driver.(forcedShutdownDriver)
		if !ok {
			dispatchErr = provider.ErrCapabilityMissing
		} else {
			task, dispatchErr = driver.ShutdownAndStop(ctx, request.Target, request.Operation.BindingGeneration)
		}
	} else {
		task, dispatchErr = server.driver.StartLifecycle(ctx, method, request.Target,
			request.Operation.BindingGeneration)
	}
	server.collector.Checkpoint()
	if dispatchErr != nil {
		state := domain.OperationStateUncertain
		phase := "provider_acceptance_unknown"
		code := "provider_dispatch_uncertain"
		if !errors.Is(dispatchErr, provider.ErrWriteUncertain) && (errors.Is(dispatchErr, provider.ErrCapabilityMissing) ||
			errors.Is(dispatchErr, provider.ErrInvalidTarget) || errors.Is(dispatchErr, provider.ErrProviderUnavailable)) {
			state = domain.OperationStateFailed
			phase = "provider_rejected"
			if method == nodeproto.MethodServerDestroy && request.Target.Native != nil {
				phase = "destroy_not_started"
			}
			if errors.Is(dispatchErr, provider.ErrCapabilityMissing) {
				code = "capability_missing"
			} else if errors.Is(dispatchErr, provider.ErrProviderUnavailable) {
				code = "provider_unavailable"
			} else {
				code = "provider_target_invalid"
			}
		}
		operation, err = server.state.FinishOperation(operation.ID, state, phase, code)
		if err != nil {
			return nil, internalFailure()
		}
		return operationStatus(operation), nil
	}
	if (!task.Complete && task.Reference == "") || len(task.Reference) > 512 || strings.ContainsAny(task.Reference, "\x00\r\n") {
		operation, err = server.state.FinishOperation(operation.ID, domain.OperationStateUncertain, "provider_acceptance_invalid", "provider_task_identity_invalid")
		if err != nil {
			return nil, internalFailure()
		}
		return operationStatus(operation), nil
	}
	if task.Reference != "" {
		operation, err = server.state.RecordProviderAcceptanceAfterDispatch(operation.ID,
			"provider_dispatching", task.Reference, "provider_accepted")
		if err != nil {
			return nil, internalFailure()
		}
	}
	if task.Complete {
		state := domain.OperationStateSucceeded
		phase := "provider_succeeded"
		code := ""
		if !task.Succeeded {
			state = domain.OperationStateFailed
			phase = "provider_failed"
			code = "provider_task_failed"
		}
		operation, err = server.state.FinishOperation(operation.ID, state, phase, code)
		if err != nil {
			return nil, internalFailure()
		}
	}
	return operationStatus(operation), nil
}

func backendResource(target nodeproto.ServerTarget) (nodestate.Resource, error) {
	if target.PVE != nil {
		return nodestate.Resource{
			Kind: domain.ResourceKindBackend,
			ID:   fmt.Sprintf("pve_%s_%d", target.PVE.GuestType, target.PVE.VMID),
		}, nil
	}
	if target.Native != nil {
		return nodestate.Resource{Kind: domain.ResourceKindBackend, ID: "native_" + strings.ReplaceAll(target.Native.DomainUUID, "-", "_")}, nil
	}
	return nodestate.Resource{}, fmt.Errorf("backend target is absent")
}

func operationStatus(operation nodestate.Operation) nodeproto.OperationStatus {
	return nodeproto.OperationStatus{
		RetainedVolume: operation.RetainedVolume,
		Deletion:       operation.Deletion,
		OperationID:    operation.ID, InputDigest: operation.InputDigest, State: operation.State,
		Phase: operation.Phase, ProviderTaskRef: operation.ProviderTaskRef,
		ErrorCode: operation.ErrorCode, Result: operation.Result, UpdatedAt: operation.UpdatedAt,
	}
}

func responseHeader(request nodeproto.Frame) nodeproto.Header {
	return nodeproto.Header{
		Protocol: request.Header.Protocol, Kind: nodeproto.FrameUnaryResponse,
		RequestID: request.Header.RequestID, OperationID: request.Header.OperationID,
		Method: request.Header.Method, Deadline: request.Header.Deadline,
	}
}

func errorResponse(request nodeproto.Frame, code, message string, retryable bool) nodeproto.Frame {
	return responseWithError(request, &nodeproto.Error{Code: code, Message: message, Retryable: retryable})
}

func responseWithError(request nodeproto.Frame, failure *nodeproto.Error) nodeproto.Frame {
	header := responseHeader(request)
	header.Error = failure
	return nodeproto.Frame{Header: header}
}

func invalidPayload() *nodeproto.Error {
	return &nodeproto.Error{Code: "invalid_request", Message: "typed request payload is invalid"}
}

func internalFailure() *nodeproto.Error {
	return &nodeproto.Error{Code: "internal_error", Message: "Node could not persist or encode the requested state", Retryable: true}
}
