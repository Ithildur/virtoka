package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	nodestate "github.com/Ithildur/virtoka/internal/node/state"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

const maximumConcurrentPolls = 8

func (server *Server) reconcile(ctx context.Context) {
	server.reconcileOnce(ctx)
	ticker := time.NewTicker(server.config.PollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			server.reconcileOnce(ctx)
		}
	}
}

func (server *Server) reconcileOnce(ctx context.Context) {
	server.releaseCompletedWork()
	defer func() {
		if server.config.StatePath == "" {
			return
		}
		if err := server.sweepOperationWorkspaces(); err != nil && ctx.Err() == nil && server.logger != nil {
			server.logger.Error("Node operation workspace sweep failed", "error", err)
		}
	}()
	if driver, ok := server.driver.(nativeRescueDriver); ok &&
		server.state.Identity().Profile == domain.NodeProfileNativeQEMU {
		expireContext, cancel := context.WithTimeout(ctx, 30*time.Second)
		if err := driver.ExpireRescues(expireContext, time.Now().UTC()); err != nil && ctx.Err() == nil {
			server.logger.Error("Node rescue expiry reconciliation failed", "error", err)
		}
		cancel()
	}
	semaphore := make(chan struct{}, maximumConcurrentPolls)
	var workers sync.WaitGroup
	defer workers.Wait()
	operations := server.state.ActiveOperations()
	for i, operation := range operations {
		if operation.ID == server.dataCursor {
			operations = append(operations[i+1:], operations[:i+1]...)
			break
		}
	}
	for _, operation := range operations {
		server.workMu.Lock()
		_, owned := server.work[operation.ID]
		server.workMu.Unlock()
		if owned {
			if server.advanceOperationWork(operation) {
				server.dataCursor = operation.ID
			}
			continue
		}
		if server.restoreOperationWork(ctx, operation) {
			continue
		}
		if operation.Method == nodeproto.MethodServerPasswordReset {
			if operation.State != domain.OperationStateQueued && !server.operationRunning(operation.ID) {
				if _, err := server.state.FinishOperation(operation.ID, domain.OperationStateFailed,
					"application_unconfirmed", "password_reset_unconfirmed"); err != nil {
					server.recordReconcileError(operation, "password_reset_reconcile_failed", err)
				}
			}
			continue
		}
		if operation.State != domain.OperationStateRunning &&
			operation.State != domain.OperationStateCancelRequested &&
			operation.State != domain.OperationStateUncertain {
			continue
		}
		if operation.ProviderTaskRef == "" && operation.Method != nodeproto.MethodServerVolumeGrow &&
			operation.Method != nodeproto.MethodServerProvision &&
			operation.Method != nodeproto.MethodServerVolumeChange && operation.Method != nodeproto.MethodServerNICChange &&
			operation.Method != nodeproto.MethodServerConfigure && operation.Method != nodeproto.MethodServerNormalize &&
			operation.Method != nodeproto.MethodServerMediaMount && operation.Method != nodeproto.MethodServerMediaEject &&
			operation.Method != nodeproto.MethodBackupCreate && operation.Method != nodeproto.MethodBackupDelete &&
			operation.Method != nodeproto.MethodBackupRestore && operation.Method != nodeproto.MethodServerReinstall &&
			operation.Method != nodeproto.MethodImageImport && operation.Method != nodeproto.MethodImageDelete &&
			operation.Method != nodeproto.MethodHostNetworkApply && operation.Method != nodeproto.MethodNICPolicyApply &&
			operation.Method != nodeproto.MethodServerRebind && operation.Method != nodeproto.MethodServerRescue &&
			!migrationJournalMethod(operation.Method) && !lifecycleMethod(operation.Method) && operation.Method != nodeproto.MethodPVEGuestUnlock {
			continue
		}
		if dataOperation(operation.Method) {
			if server.startOperationWork(operation, server.pollOperation, nil) {
				server.dataCursor = operation.ID
			}
			continue
		}
		select {
		case semaphore <- struct{}{}:
		case <-ctx.Done():
			return
		}
		workers.Go(func() {
			defer func() { <-semaphore }()
			pollContext, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			server.pollOperation(pollContext, operation)
		})
	}
}

func (server *Server) pollOperation(pollContext context.Context, operation nodestate.Operation) {
	// These synchronous calls expose their durable dispatch or task reference
	// before returning. Read-back must not race their remaining Provider writes.
	if operation.Method == nodeproto.MethodHostNetworkApply || operation.Method == nodeproto.MethodServerConfigure || operation.Method == nodeproto.MethodServerReinstall || operation.Method == nodeproto.MethodServerMigrate ||
		operation.Method == nodeproto.MethodServerProvision || operation.Method == nodeproto.MethodServerVolumeChange ||
		operation.Method == nodeproto.MethodServerVolumeGrow || operation.Method == nodeproto.MethodServerNICChange ||
		operation.Method == nodeproto.MethodServerMediaMount || operation.Method == nodeproto.MethodServerMediaEject || nativeMigrationMethod(operation.Method) {
		current, done, claimed := server.beginOperationCall(operation.ID)
		if !claimed {
			return
		}
		defer done()
		operation = current
	}
	if operation.Method == nodeproto.MethodServerReinstall && server.state.Identity().Profile == domain.NodeProfilePVE &&
		(operation.Phase == "reinstall_delete_dispatching" || operation.Phase == "reinstall_replace_dispatching") {
		// The saved task still belongs to the previous completed step. Resolve
		// the pending dispatch before interpreting that old task's result.
		server.reconcileUnacceptedReinstall(pollContext, operation)
		return
	}
	if operation.Method == nodeproto.MethodServerReinstall && operation.Phase == "reinstall_start_dispatching" {
		server.reconcileReinstall(pollContext, operation, nodeproto.ProviderTask{})
		return
	}
	if operation.State == domain.OperationStateUncertain && server.deletionRecovery(operation) {
		server.reconcileDeletion(pollContext, operation)
		return
	}

	if operation.Method == nodeproto.MethodServerNormalize {
		if !server.operationRunning(operation.ID) {
			server.reconcileNativeNormalization(pollContext, operation)
		}
		return
	}
	if operation.Method == nodeproto.MethodImageImport &&
		(operation.ProviderTaskRef == "" || server.state.Identity().Profile == domain.NodeProfileNativeQEMU) {
		server.reconcileImageImport(pollContext, operation)
		return
	}
	if operation.Method == nodeproto.MethodImageDelete && (operation.ProviderTaskRef == "" ||
		server.state.Identity().Profile == domain.NodeProfileNativeQEMU ||
		operation.ProviderTaskRef == "pve-media-delete:"+string(operation.ID)) {
		server.reconcileImageDelete(pollContext, operation)
		return
	}
	if operation.Method == nodeproto.MethodServerVolumeGrow && server.state.Identity().Profile == domain.NodeProfileNativeQEMU {
		server.reconcileResourceMutation(pollContext, operation)
		return
	}
	if operation.ProviderTaskRef == "" {
		if operation.Method == nodeproto.MethodPVEGuestUnlock {
			server.reconcilePVEUnlock(pollContext, operation)
			return
		}
		if lifecycleMethod(operation.Method) {
			server.reconcileLifecycle(pollContext, operation)
			return
		}
		if operation.Method == nodeproto.MethodServerProvision {
			server.recoverProvision(pollContext, operation)
			return
		}
		if operation.Method == nodeproto.MethodServerReinstall {
			server.reconcileUnacceptedReinstall(pollContext, operation)
			return
		}
		if operation.Method == nodeproto.MethodServerRescue {
			server.reconcileNativeRescue(pollContext, operation)
			return
		}
		if operation.Method == nodeproto.MethodServerConfigure {
			if server.state.Identity().Profile == domain.NodeProfilePVE {
				server.reconcilePVEConfigure(pollContext, operation)
			} else {
				server.reconcileNativeConfigure(pollContext, operation)
			}
			return
		}
		if migrationJournalMethod(operation.Method) {
			if crossMigrationMethod(operation.Method) {
				server.reconcileCrossMigration(pollContext, operation)
			} else {
				server.reconcileNativeMigration(pollContext, operation)
			}
			return
		}
		if operation.Method == nodeproto.MethodServerRebind {
			server.reconcilePVERebind(pollContext, operation)
			return
		}
		if operation.Method == nodeproto.MethodHostNetworkApply {
			server.reconcileNetworkConfiguration(operation)
			return
		}
		if operation.Method == nodeproto.MethodNICPolicyApply {
			server.reconcileNICPolicies(pollContext, operation)
			return
		}
		if operation.Method == nodeproto.MethodBackupCreate {
			server.reconcileBackup(pollContext, operation)
			return
		}
		if operation.Method == nodeproto.MethodBackupDelete {
			server.reconcileBackupDelete(pollContext, operation)
			return
		}
		if operation.Method == nodeproto.MethodBackupRestore {
			server.reconcileRestore(pollContext, operation)
			return
		}
		server.reconcileResourceMutation(pollContext, operation)
		return
	}
	if operation.Method == nodeproto.MethodServerMigrate {
		server.collector.Checkpoint()
	}
	taskContext, cancel := context.WithTimeout(pollContext, 30*time.Second)
	task, err := server.driver.TaskStatus(taskContext, operation.ProviderTaskRef)
	cancel()
	if err != nil {
		server.recordReconcileError(operation, "provider_task_unavailable", err)
		if operation.Method == nodeproto.MethodServerReinstall && operation.Phase == "reinstall_start_accepted" {
			server.reconcileReinstall(pollContext, operation, nodeproto.ProviderTask{})
		}
		if operation.Method == nodeproto.MethodBackupCreate {
			server.reconcileBackup(pollContext, operation)
		}
		if operation.Method == nodeproto.MethodBackupDelete {
			server.reconcileBackupDelete(pollContext, operation)
		}
		if operation.Method == nodeproto.MethodBackupRestore {
			server.reconcileRestore(pollContext, operation)
		}
		return
	}
	if !task.Complete {
		return
	}
	if operation.Method == nodeproto.MethodServerProvision {
		server.reconcileProvision(pollContext, operation, task)
		return
	}
	if operation.Method == nodeproto.MethodServerReinstall {
		server.reconcileReinstall(pollContext, operation, task)
		return
	}
	if operation.Method == nodeproto.MethodServerMigrate {
		server.reconcilePVEMigrate(pollContext, operation, task)
		return
	}
	if operation.Method == nodeproto.MethodBackupCreate {
		request, decodeErr := nodeproto.DecodePayload[nodeproto.BackupCreateRequest](operation.Intent, 3<<20)
		driver, ok := server.driver.(backupCreateDriver)
		if decodeErr != nil || request.ValidateIntent() != nil || !ok {
			server.persistOperationOutcome(operation, domain.OperationStateUncertain,
				"backup_reconcile_unavailable", "provider_backup_uncertain")
			return
		}
		if request.Repository.NeedsSecrets() {
			return
		}
		if task.Succeeded {
			server.finishBackup(pollContext, operation, request, task, driver)
		} else {
			server.reconcileBackup(pollContext, operation)
		}
		return
	}
	if operation.Method == nodeproto.MethodBackupDelete {
		request, decodeErr := nodeproto.DecodePayload[nodeproto.BackupDeleteRequest](operation.Intent, 1<<20)
		driver, ok := server.driver.(backupDeleteDriver)
		if decodeErr != nil || request.ValidateIntent() != nil || !ok {
			server.persistOperationOutcome(operation, domain.OperationStateUncertain,
				"backup_delete_reconcile_unavailable", "backup_delete_uncertain")
			return
		}
		if request.Repository.NeedsSecrets() {
			return
		}
		server.finishBackupDelete(pollContext, operation, request, task, driver)
		return
	}
	if operation.Method == nodeproto.MethodBackupRestore {
		request, decodeErr := nodeproto.DecodePayload[nodeproto.BackupRestoreRequest](operation.Intent, 3<<20)
		driver, ok := server.driver.(backupRestoreDriver)
		if decodeErr != nil || request.ValidateIntent() != nil || !ok {
			server.persistOperationOutcome(operation, domain.OperationStateUncertain,
				"restore_reconcile_unavailable", "provider_restore_uncertain")
			return
		}
		if task.Succeeded || operation.Phase == "restore_start_accepted" ||
			operation.Phase == "restore_start_failed" || operation.Phase == "restore_start_dispatching" {
			server.finishRestore(pollContext, operation, request, task, driver)
		} else {
			server.reconcileRestore(pollContext, operation)
		}
		return
	}
	if operation.Method == nodeproto.MethodImageImport {
		request, decodeErr := nodeproto.DecodePayload[nodeproto.ImageImportRequest](operation.Intent, 1<<20)
		driver, ok := server.driver.(pveImageImporter)
		if decodeErr != nil || request.ValidateIntent() != nil || !ok {
			server.persistOperationOutcome(operation, domain.OperationStateUncertain,
				"image_reconcile_unavailable", "image_import_uncertain")
			return
		}
		if task.Succeeded {
			server.finishPVEImageImport(pollContext, operation, request, task, driver)
		} else if failed, ok := server.driver.(failedImageImportDriver); ok {
			result, state, reconcileErr := failed.ReconcileFailedImageImport(pollContext, request)
			server.recordImageImportReconciliation(operation, request, result, state, reconcileErr)
		} else {
			server.reconcileImageImport(pollContext, operation)
		}
		return
	}
	if operation.Method == nodeproto.MethodImageDelete {
		request, decodeErr := nodeproto.DecodePayload[nodeproto.ImageDeleteRequest](operation.Intent, 1<<20)
		driver, ok := server.driver.(imageDeleteDriver)
		if decodeErr != nil || request.Validate() != nil || !ok {
			server.persistOperationOutcome(operation, domain.OperationStateUncertain,
				"image_delete_reconcile_unavailable", "image_delete_uncertain")
			return
		}
		server.finishImageDelete(pollContext, operation, request, task, driver)
		return
	}
	if operation.Method == nodeproto.MethodServerVolumeGrow {
		request, decodeErr := nodeproto.DecodePayload[nodeproto.ServerVolumeGrowRequest](operation.Intent, 1<<20)
		driver, ok := server.driver.(pveVolumeGrower)
		if decodeErr != nil || request.Validate() != nil || !ok {
			server.persistOperationOutcome(operation, domain.OperationStateUncertain,
				"volume_growth_reconcile_unavailable", "volume_growth_uncertain")
			return
		}
		server.finishVolumeGrow(pollContext, operation, request, task, driver)
		return
	}
	finished, err := server.state.FinishProviderTask(operation.ID, operation.ProviderTaskRef, task.Succeeded)
	if err == nil {
		err = server.refreshQuotaPolicy(finished)
	}
	server.logOperationPersistenceError(operation, finished.State, finished.Phase, err)
}

func (server *Server) reconcileNativeRescue(ctx context.Context, operation nodestate.Operation) {
	request, err := nodeproto.DecodePayload[nodeproto.NativeRescueRequest](operation.Intent, 1<<20)
	driver, ok := server.driver.(nativeRescueDriver)
	digest, digestErr := nodeproto.NativeRescueInputDigest(request)
	if err != nil || digestErr != nil || request.ValidateIntent() != nil || !ok ||
		server.state.Identity().Profile != domain.NodeProfileNativeQEMU ||
		request.Operation.OperationID != operation.ID || digest != operation.InputDigest {
		server.persistOperationOutcome(operation, domain.OperationStateUncertain,
			"rescue_reconcile_unavailable", "provider_rescue_uncertain")
		return
	}
	result, state, reconcileErr := driver.ReconcileRescue(ctx, request)
	if reconcileErr != nil {
		server.recordReconcileError(operation, "provider_rescue_uncertain", reconcileErr)
		return
	}
	switch state {
	case domain.OperationStateSucceeded:
		if !result.Matches(request) {
			server.recordReconcileError(operation, "provider_rescue_uncertain", fmt.Errorf("Provider rescue result does not match intent"))
			return
		}
		raw, marshalErr := json.Marshal(result)
		if marshalErr == nil {
			server.persistReconciledResult(operation, domain.OperationStateSucceeded,
				"provider_succeeded", "", raw)
		}
	case domain.OperationStateFailed:
		server.persistOperationOutcome(operation, domain.OperationStateFailed,
			"provider_not_applied", "confirmed_not_executed")
	case domain.OperationStateUncertain:
		return
	}
}

func (server *Server) reconcileNativeNormalization(ctx context.Context, operation nodestate.Operation) {
	if server.state.Identity().Profile != domain.NodeProfileNativeQEMU {
		return
	}
	request, err := nodeproto.DecodePayload[nodeproto.NativeNormalizationRequest](operation.Intent,
		nodeproto.MaximumServerNormalizePayload)
	driver, ok := server.driver.(nativeNormalizationDriver)
	digest, digestErr := nodeproto.NativeNormalizationInputDigest(request)
	if err != nil || digestErr != nil || !ok ||
		request.Operation.OperationID != operation.ID || digest != operation.InputDigest {
		server.persistOperationOutcome(operation, domain.OperationStateUncertain,
			"normalization_reconcile_unavailable", "provider_configuration_uncertain")
		return
	}
	server.startNativeNormalizationReconcile(operation, request, driver)
}

func (server *Server) startNativeNormalizationReconcile(operation nodestate.Operation,
	request nodeproto.NativeNormalizationRequest, driver nativeNormalizationDriver) {
	runtime, done, ok := server.beginOperationWork(operation.ID)
	if !ok {
		return
	}
	go func() {
		defer done()
		ctx, cancel := context.WithTimeout(runtime, 24*time.Hour)
		defer cancel()
		result, state, reconcileErr := driver.ReconcileNormalize(ctx, request)
		if errors.Is(reconcileErr, provider.ErrOwnershipConflict) {
			server.persistOperationOutcome(operation, domain.OperationStateFailed,
				"provider_rejected", "ownership_conflict")
			return
		}
		if reconcileErr != nil {
			server.recordReconcileError(operation, "provider_configuration_uncertain", reconcileErr)
			return
		}
		switch state {
		case domain.OperationStateSucceeded:
			server.completeNativeNormalization(ctx, operation, request, result)
		case domain.OperationStateFailed:
			server.persistOperationOutcome(operation, domain.OperationStateFailed,
				"provider_not_applied", "confirmed_not_executed")
		case domain.OperationStateUncertain:
			return
		}
	}()
}

func (server *Server) reconcileNativeConfigure(ctx context.Context, operation nodestate.Operation) {
	if server.state.Identity().Profile != domain.NodeProfileNativeQEMU {
		return
	}
	request, err := nodeproto.DecodePayload[nodeproto.NativeConfigureRequest](operation.Intent, 3<<20)
	driver, ok := server.driver.(nativeConfigureDriver)
	digest, digestErr := nodeproto.NativeConfigureInputDigest(request)
	if err != nil || digestErr != nil || request.Validate() != nil || !ok ||
		request.Operation.OperationID != operation.ID || digest != operation.InputDigest {
		server.persistOperationOutcome(operation, domain.OperationStateUncertain,
			"configuration_reconcile_unavailable", "provider_configuration_uncertain")
		return
	}
	result, state, reconcileErr := driver.ReconcileConfigure(ctx, request)
	if errors.Is(reconcileErr, provider.ErrOwnershipConflict) {
		server.persistOperationOutcome(operation, domain.OperationStateFailed,
			"provider_rejected", "ownership_conflict")
		return
	}
	if reconcileErr != nil {
		server.recordReconcileError(operation, "provider_configuration_uncertain", reconcileErr)
		return
	}
	switch state {
	case domain.OperationStateSucceeded:
		if err := result.Validate(); err != nil {
			server.recordReconcileError(operation, "provider_configuration_uncertain", err)
			return
		}
		raw, marshalErr := json.Marshal(result)
		if marshalErr == nil {
			server.persistReconciledResult(operation, domain.OperationStateSucceeded,
				"provider_succeeded", "", raw)
		}
	case domain.OperationStateFailed:
		server.persistOperationOutcome(operation, domain.OperationStateFailed,
			"provider_not_applied", "confirmed_not_executed")
	case domain.OperationStateUncertain:
		// A mixed or externally changed definition cannot be repaired from the
		// journal. Keep the resource locked for Manager-side drift resolution.
		return
	}
}

// persistOperationOutcome records an observed terminal or uncertain outcome.
// A failed write stays active for reconciliation; the state store separately
// reports durable I/O failures to the Daemon fail-stop path.
func (server *Server) persistOperationOutcome(operation nodestate.Operation, state domain.OperationState,
	phase, errorCode string) {
	finished, err := server.state.FinishOperation(operation.ID, state, phase, errorCode)
	if err == nil {
		err = server.refreshQuotaPolicy(finished)
	}
	server.logOperationPersistenceError(operation, state, phase, err)
}

func (server *Server) persistReconciledResult(operation nodestate.Operation, state domain.OperationState,
	phase, errorCode string, result json.RawMessage) {
	finished, err := server.state.FinishOperationWithResult(operation.ID, state, phase, errorCode, result)
	if err == nil {
		err = server.refreshQuotaPolicy(finished)
	}
	server.logOperationPersistenceError(operation, state, phase, err)
}

func (server *Server) logOperationPersistenceError(operation nodestate.Operation, state domain.OperationState,
	phase string, err error) {
	if err == nil {
		return
	}
	if current, exists := server.state.Operation(operation.ID); exists && current.State.Terminal() {
		return
	}
	server.logger.Error("Node operation outcome persistence failed",
		"operation_id", operation.ID,
		"method", operation.Method,
		"target_state", state,
		"phase", phase,
		"error", err,
	)
}

func (server *Server) reconcilePVERebind(ctx context.Context, operation nodestate.Operation) {
	request, err := nodeproto.DecodePayload[nodeproto.PVERebindRequest](operation.Intent, 1<<20)
	driver, ok := server.driver.(pveRebindDriver)
	digest, digestErr := nodeproto.PVERebindInputDigest(request)
	if err != nil || digestErr != nil || request.Validate() != nil || !ok ||
		request.Operation.OperationID != operation.ID || digest != operation.InputDigest {
		server.persistOperationOutcome(operation, domain.OperationStateUncertain,
			"rebind_reconcile_unavailable", "provider_rebind_uncertain")
		return
	}
	result, state, reconcileErr := driver.ReconcileRebind(ctx, request)
	switch state {
	case domain.OperationStateSucceeded:
		if reconcileErr != nil || !result.Matches(request) {
			return
		}
		raw, marshalErr := json.Marshal(result)
		if marshalErr == nil {
			server.persistReconciledResult(operation, domain.OperationStateSucceeded,
				"provider_succeeded", "", raw)
		}
	case domain.OperationStateFailed:
		if reconcileErr == nil {
			server.persistOperationOutcome(operation, domain.OperationStateFailed,
				"provider_not_applied", "confirmed_not_executed")
		}
	case domain.OperationStateUncertain:
		return
	}
}

func (server *Server) reconcileImageDelete(ctx context.Context, operation nodestate.Operation) {
	request, err := nodeproto.DecodePayload[nodeproto.ImageDeleteRequest](operation.Intent, 1<<20)
	driver, ok := server.driver.(imageDeleteDriver)
	if err != nil || request.Validate() != nil || !ok {
		server.persistOperationOutcome(operation, domain.OperationStateUncertain,
			"image_delete_reconcile_unavailable", "image_delete_uncertain")
		return
	}
	result, state, reconcileErr := driver.ReconcileImageDelete(ctx, request)
	if reconcileErr == nil && state == domain.OperationStateFailed {
		server.persistOperationOutcome(operation, domain.OperationStateFailed, "image_delete_incomplete", "image_delete_incomplete")
		return
	}
	if state != domain.OperationStateSucceeded || reconcileErr != nil || result.Validate() != nil ||
		result.CopyID != request.CopyID {
		return
	}
	server.storeImageDeleteResult(operation, result)
}

func (server *Server) reconcileImageImport(ctx context.Context, operation nodestate.Operation) {
	request, err := nodeproto.DecodePayload[nodeproto.ImageImportRequest](operation.Intent, 1<<20)
	driver, ok := server.driver.(imageImportReconciler)
	if err != nil || request.ValidateIntent() != nil || !ok {
		server.persistOperationOutcome(operation, domain.OperationStateUncertain,
			"image_reconcile_unavailable", "image_import_uncertain")
		return
	}
	result, state, reconcileErr := driver.ReconcileImageImport(ctx, request)
	server.recordImageImportReconciliation(operation, request, result, state, reconcileErr)
}

func (server *Server) recordImageImportReconciliation(operation nodestate.Operation,
	request nodeproto.ImageImportRequest, result nodeproto.ImageImportResult,
	state domain.OperationState, reconcileErr error) {
	switch state {
	case domain.OperationStateSucceeded:
		server.storeImageImportResult(operation, request, result, reconcileErr, "image_reconcile_invalid")
	case domain.OperationStateFailed:
		if reconcileErr == nil {
			server.persistOperationOutcome(operation, domain.OperationStateFailed,
				"image_not_applied", "image_not_applied")
		}
	case domain.OperationStateUncertain:
		return
	default:
		server.persistOperationOutcome(operation, domain.OperationStateUncertain,
			"image_reconcile_invalid", "image_import_uncertain")
	}
}

func (server *Server) reconcileBackup(ctx context.Context, operation nodestate.Operation) {
	driver, ok := server.driver.(backupCreateDriver)
	request, decodeErr := nodeproto.DecodePayload[nodeproto.BackupCreateRequest](operation.Intent, 3<<20)
	digest, digestErr := nodeproto.BackupCreateInputDigest(request)
	if !ok || decodeErr != nil || digestErr != nil || request.ValidateIntent() != nil ||
		request.Operation.OperationID != operation.ID || digest != operation.InputDigest {
		return
	}
	if request.Repository.NeedsSecrets() {
		return
	}
	reconcile, err := driver.ReconcileBackup(ctx, request)
	if err != nil {
		if errors.Is(err, provider.ErrBackupPublish) {
			server.failBackupPublication(operation, err)
			return
		}
		server.recordReconcileError(operation, "backup_reconcile_unavailable", err)
		return
	}
	if reconcile.State == domain.OperationStateUncertain {
		return
	}
	if reconcile.State == domain.OperationStateSucceeded {
		result := reconcile.Result
		if result.Validate() != nil || !request.MatchesLineage(result) ||
			!request.AcceptsConsistency(result.Consistency) {
			return
		}
		raw, marshalErr := json.Marshal(result)
		if marshalErr != nil {
			return
		}
		server.persistReconciledResult(operation, domain.OperationStateSucceeded,
			"provider_succeeded", "", raw)
		return
	}
	if reconcile.State == domain.OperationStateFailed {
		server.persistOperationOutcome(operation, domain.OperationStateFailed,
			"provider_rejected", backupCreateFailureCode(reconcile))
	}
}

func (server *Server) reconcileBackupDelete(ctx context.Context, operation nodestate.Operation) {
	driver, ok := server.driver.(backupDeleteDriver)
	request, decodeErr := nodeproto.DecodePayload[nodeproto.BackupDeleteRequest](operation.Intent, 1<<20)
	digest, digestErr := nodeproto.BackupDeleteInputDigest(request)
	if !ok || decodeErr != nil || digestErr != nil || request.ValidateIntent() != nil ||
		request.Operation.OperationID != operation.ID || digest != operation.InputDigest {
		return
	}
	if request.Repository.NeedsSecrets() {
		return
	}
	result, state, err := driver.ReconcileBackupDelete(ctx, request)
	if err != nil || state == domain.OperationStateUncertain {
		return
	}
	if state == domain.OperationStateSucceeded {
		if result.Validate() != nil || result.BackupID != request.BackupID {
			return
		}
		raw, marshalErr := json.Marshal(result)
		if marshalErr != nil {
			return
		}
		server.persistReconciledResult(operation, domain.OperationStateSucceeded,
			"provider_succeeded", "", raw)
		return
	}
	if state == domain.OperationStateFailed {
		server.persistOperationOutcome(operation, domain.OperationStateFailed,
			"provider_rejected", "backup_not_deleted")
	}
}

func (server *Server) reconcileRestore(ctx context.Context, operation nodestate.Operation) {
	driver, ok := server.driver.(backupRestoreDriver)
	request, decodeErr := nodeproto.DecodePayload[nodeproto.BackupRestoreRequest](operation.Intent, 3<<20)
	digest, digestErr := nodeproto.BackupRestoreInputDigest(request)
	if !ok || decodeErr != nil || digestErr != nil || request.ValidateIntent() != nil ||
		request.Operation.OperationID != operation.ID || digest != operation.InputDigest {
		return
	}
	result, state, err := driver.ReconcileRestore(ctx, request)
	if err != nil || state == domain.OperationStateUncertain {
		return
	}
	if state == domain.OperationStateSucceeded {
		if result.Validate() != nil || !result.Matches(request) {
			return
		}
		raw, marshalErr := json.Marshal(result)
		if marshalErr != nil {
			return
		}
		server.persistReconciledResult(operation, domain.OperationStateSucceeded,
			"provider_succeeded", "", raw)
		return
	}
	if state == domain.OperationStateFailed {
		server.persistOperationOutcome(operation, domain.OperationStateFailed,
			"restore_incomplete", "restore_incomplete")
	}
}

func (server *Server) reconcileResourceMutation(ctx context.Context, operation nodestate.Operation) {
	var result any
	state := domain.OperationStateUncertain
	var err error
	switch operation.Method {
	case nodeproto.MethodServerVolumeChange:
		driver, ok := server.driver.(runtimeResourceDriver)
		request, decodeErr := nodeproto.DecodePayload[nodeproto.ServerVolumeChangeRequest](operation.Intent, 1<<20)
		digest, digestErr := nodeproto.ServerVolumeChangeInputDigest(request)
		if !ok || decodeErr != nil || digestErr != nil || request.Validate() != nil ||
			request.Operation.OperationID != operation.ID || digest != operation.InputDigest {
			err = fmt.Errorf("stored Server Volume change intent is invalid")
			break
		}
		var typed nodeproto.ServerVolumeChangeResult
		typed, state, err = driver.ReconcileVolumeChange(ctx, request)
		if err == nil && state == domain.OperationStateSucceeded {
			nativeFactExpected := server.state.Identity().Profile == domain.NodeProfileNativeQEMU &&
				request.Change != domain.VolumeDelete
			if typed.Validate() != nil || (typed.NativeObject != nil) != nativeFactExpected {
				err = fmt.Errorf("Server Volume change readback is invalid")
			}
		}
		result = typed
	case nodeproto.MethodServerNICChange:
		driver, ok := server.driver.(runtimeResourceDriver)
		request, decodeErr := nodeproto.DecodePayload[nodeproto.ServerNICChangeRequest](operation.Intent, 1<<20)
		digest, digestErr := nodeproto.ServerNICChangeInputDigest(request)
		if !ok || decodeErr != nil || digestErr != nil || request.Validate() != nil ||
			request.Operation.OperationID != operation.ID || digest != operation.InputDigest {
			err = fmt.Errorf("stored Server NIC change intent is invalid")
			break
		}
		var typed nodeproto.ServerNICChangeResult
		if request.Target.PVE != nil {
			server.policyMu.Lock()
			request = server.effectivePVEChange(request)
		}
		typed, state, err = driver.ReconcileNICChange(ctx, request)
		if request.Target.PVE != nil {
			server.policyMu.Unlock()
		}
		if err == nil && state == domain.OperationStateSucceeded {
			if typed.Validate() != nil || !nicChangeResultMatches(request, typed) {
				err = fmt.Errorf("Server NIC change readback is invalid")
			}
		}
		if err == nil && state != domain.OperationStateUncertain && request.Target.Native != nil {
			transition, policyErr := server.nativeNICChangePolicy(request)
			if policyErr != nil {
				err = policyErr
			} else if state == domain.OperationStateSucceeded {
				_, policyErr = server.applyNICPolicySnapshot(ctx, *request.NativePolicy,
					transition.after, transition.driver)
				err = policyErr
			} else {
				_, policyErr = server.applyNICPolicySnapshot(ctx, *request.NativePolicyBefore,
					transition.before, transition.driver)
				err = policyErr
			}
		}
		result = typed
	case nodeproto.MethodServerVolumeGrow:
		driver, ok := server.driver.(volumeGrowReconciler)
		if !ok {
			err = fmt.Errorf("Volume growth reconciliation is unavailable")
			break
		}
		request, decodeErr := nodeproto.DecodePayload[nodeproto.ServerVolumeGrowRequest](operation.Intent, 1<<20)
		digest, digestErr := nodeproto.ServerVolumeGrowInputDigest(request)
		if decodeErr != nil || digestErr != nil || request.Validate() != nil ||
			request.Operation.OperationID != operation.ID || digest != operation.InputDigest {
			err = fmt.Errorf("stored Server Volume growth intent is invalid")
			break
		}
		var typed nodeproto.ServerVolumeGrowResult
		typed, state, err = driver.ReconcileVolumeGrow(ctx, request)
		// Old capacity alone does not prove a lost asynchronous submit ended.
		// Inspect workers first, then re-read capacity after the stopped boundary.
		if request.Target.PVE != nil && state == domain.OperationStateFailed {
			state = domain.OperationStateUncertain
			if observer, ok := server.driver.(lifecycleObserver); ok {
				observation, observeErr := observer.ObserveLifecycle(ctx, nodeproto.LifecycleRequest{
					Operation: request.Operation, Target: request.Target})
				if observeErr == nil && observation.Exists && !observation.Active &&
					observation.Lock == "" && !observation.Pending {
					typed, state, err = driver.ReconcileVolumeGrow(ctx, request)
				}
			}
		}
		if err == nil && state == domain.OperationStateSucceeded &&
			!volumeGrowResultMatches(request, typed, server.state.Identity().Profile) {
			err = fmt.Errorf("Server Volume growth readback is invalid")
		}
		result = typed
	case nodeproto.MethodServerMediaMount:
		if server.state.Identity().Profile == domain.NodeProfilePVE {
			driver, ok := server.driver.(pveMediaDriver)
			if !ok {
				err = fmt.Errorf("PVE media reconciliation is unavailable")
				break
			}
			request, decodeErr := nodeproto.DecodePayload[nodeproto.PVEMediaMountRequest](operation.Intent, 1<<20)
			digest, digestErr := nodeproto.PVEMediaMountInputDigest(request)
			if decodeErr != nil || digestErr != nil || request.Validate() != nil ||
				request.Operation.OperationID != operation.ID || digest != operation.InputDigest {
				err = fmt.Errorf("stored PVE media mount intent is invalid")
				break
			}
			var typed nodeproto.PVEMediaResult
			typed, state, err = driver.ReconcileMediaMount(ctx, request)
			result = typed
		} else {
			driver, ok := server.driver.(nativeResourceDriver)
			if !ok {
				err = fmt.Errorf("Native media reconciliation is unavailable")
				break
			}
			request, decodeErr := nodeproto.DecodePayload[nodeproto.NativeMediaMountRequest](operation.Intent, 1<<20)
			digest, digestErr := nodeproto.NativeMediaMountInputDigest(request)
			if decodeErr != nil || digestErr != nil || request.Validate() != nil ||
				request.Operation.OperationID != operation.ID || digest != operation.InputDigest {
				err = fmt.Errorf("stored Native media mount intent is invalid")
				break
			}
			var typed nodeproto.NativeMediaResult
			typed, state, err = driver.ReconcileMediaMount(ctx, request)
			result = typed
		}
	case nodeproto.MethodServerMediaEject:
		if server.state.Identity().Profile == domain.NodeProfilePVE {
			driver, ok := server.driver.(pveMediaDriver)
			if !ok {
				err = fmt.Errorf("PVE media reconciliation is unavailable")
				break
			}
			request, decodeErr := nodeproto.DecodePayload[nodeproto.PVEMediaEjectRequest](operation.Intent, 1<<20)
			digest, digestErr := nodeproto.PVEMediaEjectInputDigest(request)
			if decodeErr != nil || digestErr != nil || request.Validate() != nil ||
				request.Operation.OperationID != operation.ID || digest != operation.InputDigest {
				err = fmt.Errorf("stored PVE media eject intent is invalid")
				break
			}
			var typed nodeproto.PVEMediaResult
			typed, state, err = driver.ReconcileMediaEject(ctx, request)
			result = typed
		} else {
			driver, ok := server.driver.(nativeResourceDriver)
			if !ok {
				err = fmt.Errorf("Native media reconciliation is unavailable")
				break
			}
			request, decodeErr := nodeproto.DecodePayload[nodeproto.NativeMediaEjectRequest](operation.Intent, 1<<20)
			digest, digestErr := nodeproto.NativeMediaEjectInputDigest(request)
			if decodeErr != nil || digestErr != nil || request.Validate() != nil ||
				request.Operation.OperationID != operation.ID || digest != operation.InputDigest {
				err = fmt.Errorf("stored Native media eject intent is invalid")
				break
			}
			var typed nodeproto.NativeMediaResult
			typed, state, err = driver.ReconcileMediaEject(ctx, request)
			result = typed
		}
	}
	if err != nil || state == domain.OperationStateUncertain {
		server.persistOperationOutcome(operation, domain.OperationStateUncertain,
			"provider_reconcile_uncertain", "provider_write_uncertain")
		return
	}
	if state == domain.OperationStateFailed {
		server.persistOperationOutcome(operation, domain.OperationStateFailed,
			"provider_not_applied", "confirmed_not_executed")
		return
	}
	raw, marshalErr := json.Marshal(result)
	if marshalErr != nil {
		server.persistOperationOutcome(operation, domain.OperationStateUncertain,
			"provider_result_invalid", "provider_write_uncertain")
		return
	}
	server.persistReconciledResult(operation, domain.OperationStateSucceeded,
		"provider_succeeded", "", raw)
}

func (server *Server) reconcilePVEMigrate(ctx context.Context, operation nodestate.Operation, task nodeproto.ProviderTask) {
	driver, ok := server.driver.(pveMigrateDriver)
	request, err := nodeproto.DecodePayload[nodeproto.PVEMigrateRequest](operation.Intent, 1<<20)
	digest, digestErr := nodeproto.PVEMigrateInputDigest(request)
	if !ok || err != nil || digestErr != nil || request.Validate() != nil ||
		request.Operation.OperationID != operation.ID || digest != operation.InputDigest {
		server.persistOperationOutcome(operation, domain.OperationStateUncertain,
			"stored_intent_invalid", "provider_migration_uncertain")
		return
	}
	server.finishPVEMigrate(ctx, operation, request, task, driver)
}

func (server *Server) reconcileReinstall(ctx context.Context, operation nodestate.Operation, task nodeproto.ProviderTask) {
	request, err := nodeproto.DecodePayload[nodeproto.ServerReinstallRequest](operation.Intent, 1<<20)
	digest, digestErr := nodeproto.ServerReinstallInputDigest(request)
	if err != nil || digestErr != nil || request.ValidateIntent() != nil ||
		request.Operation.OperationID != operation.ID || digest != operation.InputDigest {
		server.persistOperationOutcome(operation, domain.OperationStateUncertain,
			"stored_intent_invalid", "provider_reinstall_uncertain")
		return
	}
	if request.PVE != nil && (operation.Phase == "reinstall_start_dispatching" || operation.Phase == "reinstall_start_accepted") {
		server.reconcilePVEReinstallStart(ctx, operation, request, task)
		return
	}
	credential := reinstallInitialCredential(&request)
	if !server.restoreInitialCredential(operation.ID, credential) {
		return
	}
	defer clearInitialCredential(credential)
	if request.Validate() != nil {
		server.persistOperationOutcome(operation, domain.OperationStateUncertain,
			"stored_intent_invalid", "provider_reinstall_uncertain")
		return
	}
	server.advanceReinstall(ctx, operation, request, task)
}

func (server *Server) reconcileUnacceptedReinstall(ctx context.Context, operation nodestate.Operation) {
	request, err := nodeproto.DecodePayload[nodeproto.ServerReinstallRequest](operation.Intent, 1<<20)
	digest, digestErr := nodeproto.ServerReinstallInputDigest(request)
	if err != nil || digestErr != nil || request.ValidateIntent() != nil ||
		request.Operation.OperationID != operation.ID || digest != operation.InputDigest {
		server.persistOperationOutcome(operation, domain.OperationStateUncertain,
			"stored_intent_invalid", "provider_reinstall_uncertain")
		return
	}
	credential := reinstallInitialCredential(&request)
	if !server.restoreInitialCredential(operation.ID, credential) {
		return
	}
	defer clearInitialCredential(credential)
	if request.Validate() != nil {
		server.persistOperationOutcome(operation, domain.OperationStateUncertain,
			"stored_intent_invalid", "provider_reinstall_uncertain")
		return
	}
	server.resumeUnacceptedReinstall(ctx, operation, request)
}

func (server *Server) reconcileProvision(ctx context.Context, operation nodestate.Operation, task nodeproto.ProviderTask) {
	switch server.state.Identity().Profile {
	case domain.NodeProfilePVE:
		driver, ok := server.driver.(pveProvisionDriver)
		request, err := nodeproto.DecodePayload[nodeproto.PVEProvisionRequest](operation.Intent, 1<<20)
		if !ok || err != nil || request.ValidateIntent() != nil || request.Operation.OperationID != operation.ID ||
			request.Operation.InputDigest != operation.InputDigest {
			server.persistOperationOutcome(operation, domain.OperationStateUncertain,
				"stored_intent_invalid", "provider_provision_uncertain")
			return
		}
		if !server.restoreInitialCredential(operation.ID, request.InitialCredential) {
			server.recordReconcileError(operation, "credential_required", fmt.Errorf("provision credential is not available on Node"))
			return
		}
		defer clearInitialCredential(request.InitialCredential)
		if request.Validate() != nil {
			server.persistOperationOutcome(operation, domain.OperationStateUncertain,
				"stored_intent_invalid", "provider_provision_uncertain")
			return
		}
		server.finishProvision(ctx, operation, request, task, driver)
	case domain.NodeProfileNativeQEMU:
		driver, ok := server.driver.(nativeProvisionDriver)
		request, err := nodeproto.DecodePayload[nodeproto.NativeProvisionRequest](operation.Intent, 1<<20)
		if !ok || err != nil || request.ValidateIntent() != nil || request.Operation.OperationID != operation.ID ||
			request.Operation.InputDigest != operation.InputDigest {
			server.persistOperationOutcome(operation, domain.OperationStateUncertain,
				"stored_intent_invalid", "provider_provision_uncertain")
			return
		}
		server.finishNativeProvision(ctx, operation, request, task, driver)
	default:
		server.persistOperationOutcome(operation, domain.OperationStateUncertain,
			"provider_finalize_unavailable", "provider_provision_uncertain")
	}
}
