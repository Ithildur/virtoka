package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	nodestate "github.com/Ithildur/virtoka/internal/node/state"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

func (server *Server) restoreBackup(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	defer clear(frame.Payload)
	request, err := nodeproto.DecodePayload[nodeproto.BackupRestoreRequest](frame.Payload, 3<<20)
	if err != nil || request.Validate() != nil || frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	transferred := false
	defer func() {
		if !transferred {
			request.Repository.Secrets.Clear()
		}
	}()
	digest, err := nodeproto.BackupRestoreInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch", Message: "Operation input digest does not match typed input"}
	}
	profile := server.state.Identity().Profile
	if profile == domain.NodeProfilePVE && request.CurrentTarget.PVE == nil ||
		profile == domain.NodeProfileNativeQEMU && request.CurrentTarget.Native == nil {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "Restore request does not match the fixed Node profile"}
	}
	driver, ok := server.driver.(backupRestoreDriver)
	if !ok {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "Backup restore is unavailable"}
	}
	var extra []nodestate.Resource
	if request.NativePolicy != nil {
		identity := server.state.Identity()
		_, policyOK := server.driver.(nicPolicyDriver)
		_, lifecycleOK := server.driver.(nativePolicyLifecycleDriver)
		if !policyOK || !lifecycleOK || identity.Profile != domain.NodeProfileNativeQEMU ||
			request.NativePolicy.InstallationID != identity.InstallationID {
			return nil, &nodeproto.Error{Code: "capability_missing", Message: "Native restore NIC policy is unavailable"}
		}
		if _, err := request.NativePolicy.Compile(); err != nil {
			return nil, invalidPayload()
		}
		extra = []nodestate.Resource{nicPolicyResource()}
	}
	protected := frame.Payload
	durable := request
	durable.Repository.ClearSecrets()
	intent, err := json.Marshal(durable)
	if err != nil {
		return nil, internalFailure()
	}
	frame.Payload = intent
	operation, _, failure := server.beginProviderOperationWithInput(frame,
		request.Operation, request.CurrentTarget, extra, protected)
	if failure != nil {
		return nil, failure
	}
	transferred = true
	server.startOperationWork(operation, func(ctx context.Context, operation nodestate.Operation) {
		if operation.State != domain.OperationStateQueued {
			if operation.ProviderTaskRef != "" {
				task, err := server.driver.TaskStatus(ctx, operation.ProviderTaskRef)
				if err != nil || !task.Complete {
					return
				}
				server.finishRestore(ctx, operation, request, task, driver)
			} else {
				server.reconcileRestoreOperation(ctx, operation, request, driver)
			}
			return
		}
		operation, start := server.beginDataDispatch(operation)
		if !start {
			return
		}
		task, err := driver.StartRestore(ctx, request)
		if err != nil {
			server.finishDispatchError(operation, err, "provider_restore_uncertain")
			return
		}
		operation, failure := server.acceptProviderTask(operation, task)
		if failure == nil && task.Complete {
			server.finishRestore(ctx, operation, request, task, driver)
		}
	}, request.Repository.Secrets.Clear)
	return operationStatus(operation), nil
}

func (server *Server) finishRestore(ctx context.Context, operation nodestate.Operation, request nodeproto.BackupRestoreRequest,
	task nodeproto.ProviderTask, driver backupRestoreDriver) nodestate.Operation {
	if operation.Phase == "restore_policy_uncertain" {
		return server.observeRestoreCompletion(ctx, operation, request, driver)
	}
	if !task.Succeeded {
		if operation.Phase == "restore_start_accepted" {
			finished, err := server.state.FinishOperation(operation.ID, domain.OperationStateUncertain,
				"restore_start_failed", "restore_start_failed")
			if err == nil {
				return server.observeRestoreCompletion(ctx, finished, request, driver)
			}
			return operation
		}
		if operation.Phase == "restore_start_failed" || operation.Phase == "restore_start_dispatching" {
			return server.observeRestoreCompletion(ctx, operation, request, driver)
		}
		return server.reconcileRestoreOperation(ctx, operation, request, driver)
	}
	if operation.Phase == "restore_start_dispatching" || operation.Phase == "restore_start_failed" {
		// The start request may already have crossed the Provider boundary. Only
		// read-back may close this phase; never submit another start.
		return server.observeRestoreCompletion(ctx, operation, request, driver)
	}
	if operation.Phase != "restore_start_accepted" {
		if starter, ok := driver.(restoreTargetStarter); ok {
			startRequired, err := starter.PrepareRestoreTarget(ctx, request)
			if err != nil {
				finished, finishErr := server.state.FinishOperation(operation.ID, domain.OperationStateUncertain,
					"restore_prepare_uncertain", "provider_restore_uncertain")
				if finishErr == nil {
					return finished
				}
				return operation
			}
			if startRequired {
				if request.NativePolicy != nil {
					policies, compileErr := request.NativePolicy.Compile()
					policyDriver, ok := driver.(nicPolicyDriver)
					if compileErr != nil || !ok {
						finished, finishErr := server.state.FinishOperation(operation.ID,
							domain.OperationStateUncertain, "restore_policy_invalid", "nic_policy_uncertain")
						if finishErr == nil {
							return finished
						}
						return operation
					}
					if _, applyErr := server.applyNICPolicySnapshot(ctx, *request.NativePolicy,
						policies, policyDriver); applyErr != nil {
						// The restore has already written disks; policy rejection does
						// not establish the outcome of the whole restore.
						finished, finishErr := server.state.FinishOperation(operation.ID,
							domain.OperationStateUncertain, "restore_policy_uncertain", "nic_policy_uncertain")
						if finishErr == nil {
							return server.observeRestoreCompletion(ctx, finished, request, driver)
						}
						return operation
					}
				}
				return server.dispatchRestoreStart(ctx, operation, request, starter, driver)
			}
		}
	}
	return server.finalizeRestoreResult(ctx, operation, request, driver)
}

func (server *Server) dispatchRestoreStart(parent context.Context, operation nodestate.Operation,
	request nodeproto.BackupRestoreRequest, starter restoreTargetStarter,
	driver backupRestoreDriver) nodestate.Operation {
	dispatching, err := server.state.BeginProviderTaskDispatch(operation.ID, operation.ProviderTaskRef,
		operation.Phase, "restore_start_dispatching", "provider_restore_uncertain")
	if err != nil {
		if current, exists := server.state.Operation(operation.ID); exists {
			return current
		}
		return operation
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	next, dispatchErr := starter.StartRestoreTarget(ctx, request)
	cancel()
	if dispatchErr != nil || !validProviderTaskReference(next.Reference) {
		return dispatching
	}
	accepted, err := server.state.RecordProviderTaskAcceptance(operation.ID, operation.ProviderTaskRef,
		"restore_start_dispatching", next.Reference, "restore_start_accepted")
	if err != nil {
		if current, exists := server.state.Operation(operation.ID); exists {
			return current
		}
		return dispatching
	}
	if !next.Complete {
		return accepted
	}
	return server.finishRestore(parent, accepted, request, next, driver)
}

func (server *Server) finalizeRestoreResult(ctx context.Context, operation nodestate.Operation,
	request nodeproto.BackupRestoreRequest, driver backupRestoreDriver) nodestate.Operation {
	result, err := driver.FinalizeRestore(ctx, request)
	if err != nil || result.Validate() != nil || !result.Matches(request) {
		finished, finishErr := server.state.FinishOperation(operation.ID, domain.OperationStateUncertain,
			"restore_finalize_uncertain", "provider_restore_uncertain")
		if finishErr == nil {
			return finished
		}
		return operation
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return operation
	}
	finished, err := server.state.FinishOperationWithResult(operation.ID, domain.OperationStateSucceeded,
		"provider_succeeded", "", raw)
	if err == nil {
		return finished
	}
	return operation
}

func (server *Server) observeRestoreCompletion(ctx context.Context, operation nodestate.Operation,
	request nodeproto.BackupRestoreRequest, driver backupRestoreDriver) nodestate.Operation {
	result, state, err := driver.ReconcileRestore(ctx, request)
	if err == nil && state == domain.OperationStateFailed {
		finished, finishErr := server.state.FinishOperation(operation.ID, domain.OperationStateFailed,
			"restore_incomplete", "restore_incomplete")
		if finishErr == nil {
			return finished
		}
		return operation
	}
	if err != nil || state != domain.OperationStateSucceeded || result.Validate() != nil ||
		!result.Matches(request) {
		return operation
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return operation
	}
	finished, err := server.state.FinishOperationWithResult(operation.ID, domain.OperationStateSucceeded,
		"provider_succeeded", "", raw)
	if err == nil {
		return finished
	}
	return operation
}

func (server *Server) reconcileRestoreOperation(ctx context.Context, operation nodestate.Operation,
	request nodeproto.BackupRestoreRequest, driver backupRestoreDriver) nodestate.Operation {
	result, state, err := driver.ReconcileRestore(ctx, request)
	if err != nil || state == domain.OperationStateUncertain {
		finished, finishErr := server.state.FinishOperation(operation.ID, domain.OperationStateUncertain,
			"restore_reconcile_uncertain", "provider_restore_uncertain")
		if finishErr == nil {
			return finished
		}
		return operation
	}
	if state == domain.OperationStateFailed {
		finished, finishErr := server.state.FinishOperation(operation.ID, domain.OperationStateFailed,
			"restore_incomplete", "restore_incomplete")
		if finishErr == nil {
			return finished
		}
		return operation
	}
	if result.Validate() != nil || !result.Matches(request) {
		return operation
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return operation
	}
	finished, err := server.state.FinishOperationWithResult(operation.ID, domain.OperationStateSucceeded,
		"provider_succeeded", "", raw)
	if err == nil {
		return finished
	}
	return operation
}

func (server *Server) createBackup(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	defer clear(frame.Payload)
	request, err := nodeproto.DecodePayload[nodeproto.BackupCreateRequest](frame.Payload, 3<<20)
	if err != nil || request.Validate() != nil || frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	transferred := false
	defer func() {
		if !transferred {
			request.Repository.Secrets.Clear()
		}
	}()
	digest, err := nodeproto.BackupCreateInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch", Message: "Operation input digest does not match typed input"}
	}
	profile := server.state.Identity().Profile
	if profile == domain.NodeProfilePVE && request.Target.PVE == nil ||
		profile == domain.NodeProfileNativeQEMU && request.Target.Native == nil {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "Backup request does not match the fixed Node profile"}
	}
	driver, ok := server.driver.(backupCreateDriver)
	if !ok {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "Backup creation is unavailable"}
	}
	protected := frame.Payload
	durable := request
	durable.Repository.ClearSecrets()
	intent, err := json.Marshal(durable)
	if err != nil {
		return nil, internalFailure()
	}
	frame.Payload = intent
	operation, _, failure := server.beginProviderOperationWithInput(frame, request.Operation, request.Target, nil, protected)
	if failure != nil {
		return nil, failure
	}
	transferred = true
	server.startOperationWork(operation, func(ctx context.Context, operation nodestate.Operation) {
		if operation.State != domain.OperationStateQueued {
			server.resumeBackup(ctx, operation, request, driver)
			return
		}
		operation, start := server.beginDataDispatch(operation)
		if !start {
			return
		}
		task, err := driver.StartBackup(ctx, request)
		if err != nil {
			server.finishDispatchError(operation, err, "provider_backup_uncertain")
			return
		}
		operation, failure := server.acceptProviderTask(operation, task)
		if failure == nil && task.Complete {
			server.finishBackup(ctx, operation, request, task, driver)
		}
	}, request.Repository.Secrets.Clear)
	return operationStatus(operation), nil
}

func (server *Server) resumeBackup(ctx context.Context, operation nodestate.Operation,
	request nodeproto.BackupCreateRequest, driver backupCreateDriver) nodestate.Operation {
	if operation.ProviderTaskRef != "" {
		taskContext, cancel := context.WithTimeout(ctx, 30*time.Second)
		task, err := server.driver.TaskStatus(taskContext, operation.ProviderTaskRef)
		cancel()
		if err == nil {
			if !task.Complete {
				return operation
			}
			if task.Succeeded {
				return server.finishBackup(ctx, operation, request, task, driver)
			}
		}
	}
	reconcile, err := driver.ReconcileBackup(ctx, request)
	if err != nil {
		if errors.Is(err, provider.ErrBackupPublish) {
			return server.failBackupPublication(operation, err)
		}
		server.recordReconcileError(operation, "backup_reconcile_unavailable", err)
		return operation
	}
	if reconcile.State == domain.OperationStateUncertain {
		return operation
	}
	if reconcile.State == domain.OperationStateFailed {
		finished, finishErr := server.state.FinishOperation(operation.ID, domain.OperationStateFailed,
			"provider_rejected", backupCreateFailureCode(reconcile))
		if finishErr == nil {
			return finished
		}
		return operation
	}
	result := reconcile.Result
	if result.Validate() != nil || !request.MatchesLineage(result) ||
		!request.AcceptsConsistency(result.Consistency) {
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

func backupCreateFailureCode(reconcile provider.BackupCreateReconcile) string {
	if reconcile.GuestThawRecovered {
		return nodeproto.BackupCreateThawRecoveredError
	}
	return "backup_not_created"
}

func (server *Server) finishBackup(ctx context.Context, operation nodestate.Operation, request nodeproto.BackupCreateRequest,
	task nodeproto.ProviderTask, driver backupCreateDriver) nodestate.Operation {
	if !task.Succeeded {
		finished, err := server.state.FinishOperation(operation.ID, domain.OperationStateUncertain,
			"provider_backup_uncertain", "provider_backup_uncertain")
		if err == nil {
			return finished
		}
		return operation
	}
	result, err := driver.FinalizeBackup(ctx, request)
	if errors.Is(err, provider.ErrBackupPublish) {
		return server.failBackupPublication(operation, err)
	}
	if err != nil || result.Validate() != nil || !request.MatchesLineage(result) ||
		!request.AcceptsConsistency(result.Consistency) {
		finished, finishErr := server.state.FinishOperation(operation.ID, domain.OperationStateUncertain,
			"backup_finalize_uncertain", "provider_backup_uncertain")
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

func (server *Server) failBackupPublication(operation nodestate.Operation, cause error) nodestate.Operation {
	code := "backup_publish_failed"
	if errors.Is(cause, provider.ErrBackupCleanup) {
		code = "backup_publish_cleanup_failed"
	}
	if server.logger != nil {
		server.logger.Error("Backup publication failed", "operation_id", operation.ID, "error", cause)
	}
	finished, err := server.state.FinishOperation(operation.ID, domain.OperationStateFailed, "backup_publish_failed", code)
	if err != nil {
		server.recordReconcileError(operation, "backup_result_persist_failed", err)
		return operation
	}
	return finished
}

func (server *Server) verifyBackup(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	defer clear(frame.Payload)
	request, err := nodeproto.DecodePayload[nodeproto.BackupVerifyRequest](frame.Payload, 1<<20)
	if err != nil || request.Validate() != nil || frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	transferred := false
	defer func() {
		if !transferred {
			request.Repository.Secrets.Clear()
		}
	}()
	digest, err := nodeproto.BackupVerifyInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch", Message: "Operation input digest does not match typed input"}
	}
	driver, ok := server.driver.(backupVerifyDriver)
	if !ok || request.Profile != server.state.Identity().Profile {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "Backup verification is unavailable"}
	}
	protected := frame.Payload
	durable := request
	durable.Repository.ClearSecrets()
	intent, err := json.Marshal(durable)
	if err != nil {
		return nil, internalFailure()
	}
	operation, reused, err := server.state.BeginOperationWithInput(nodestate.Operation{
		ID: request.Operation.OperationID, InputDigest: request.Operation.InputDigest,
		Method: frame.Header.Method, BindingGeneration: request.Operation.BindingGeneration,
		Intent: intent, Resources: []nodestate.Resource{{Kind: domain.ResourceKindBackup,
			ID: string(request.BackupID), Generation: request.Operation.BindingGeneration}},
	}, protected)
	if err != nil {
		if errors.Is(err, nodestate.ErrConflict) {
			return nil, &nodeproto.Error{Code: "operation_conflict", Message: "Operation identity or local resource lock conflicts"}
		}
		return nil, internalFailure()
	}
	if reused && operation.State.Terminal() {
		return operationStatus(operation), nil
	}
	transferred = true
	server.startOperationWork(operation, func(ctx context.Context, operation nodestate.Operation) {
		if operation.State == domain.OperationStateQueued {
			var start bool
			operation, start = server.beginDataDispatch(operation)
			if !start {
				return
			}
		}
		result, err := driver.VerifyBackup(ctx, request)
		if err != nil {
			if server.logger != nil {
				server.logger.Warn("Backup verification failed", "operation_id", operation.ID, "error", err)
			}
			server.persistOperationOutcome(operation, domain.OperationStateFailed, "backup_verify_failed", "backup_verify_failed")
			return
		}
		if result.Validate() != nil || result.BackupID != request.BackupID {
			server.persistOperationOutcome(operation, domain.OperationStateFailed, "backup_verify_failed", "backup_verify_result_invalid")
			return
		}
		raw, err := json.Marshal(result)
		if err == nil {
			server.persistReconciledResult(operation, domain.OperationStateSucceeded, "provider_succeeded", "", raw)
		}
	}, request.Repository.Secrets.Clear)
	return operationStatus(operation), nil
}

func (server *Server) deleteBackup(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	defer clear(frame.Payload)
	request, err := nodeproto.DecodePayload[nodeproto.BackupDeleteRequest](frame.Payload, 1<<20)
	if err != nil || request.Validate() != nil || frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	transferred := false
	defer func() {
		if !transferred {
			request.Repository.Secrets.Clear()
		}
	}()
	digest, err := nodeproto.BackupDeleteInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch", Message: "Operation input digest does not match typed input"}
	}
	profile := server.state.Identity().Profile
	driver, ok := server.driver.(backupDeleteDriver)
	if !ok || request.Profile != profile {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "Backup deletion is unavailable"}
	}
	protected := frame.Payload
	durable := request
	durable.Repository.ClearSecrets()
	intent, err := json.Marshal(durable)
	if err != nil {
		return nil, internalFailure()
	}
	frame.Payload = intent
	operation, _, err := server.state.BeginOperationWithInput(nodestate.Operation{
		ID: request.Operation.OperationID, InputDigest: request.Operation.InputDigest,
		Method: frame.Header.Method, BindingGeneration: request.Operation.BindingGeneration,
		Intent: frame.Payload, Resources: []nodestate.Resource{{
			Kind: domain.ResourceKindBackup, ID: string(request.BackupID),
			Generation: request.Operation.BindingGeneration,
		}},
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
			server.resumeBackupDelete(ctx, operation, request, driver)
			return
		}
		operation, start := server.beginDataDispatch(operation)
		if !start {
			return
		}
		task, err := driver.StartBackupDelete(ctx, request)
		if err != nil {
			server.finishDispatchError(operation, err, "backup_delete_uncertain")
			return
		}
		operation, failure := server.acceptProviderTask(operation, task)
		if failure == nil && task.Complete {
			server.finishBackupDelete(ctx, operation, request, task, driver)
		}
	}, request.Repository.Secrets.Clear)
	return operationStatus(operation), nil
}

func (server *Server) resumeBackupDelete(ctx context.Context, operation nodestate.Operation,
	request nodeproto.BackupDeleteRequest, driver backupDeleteDriver) {
	if server.deletionRecovery(operation) {
		server.reconcileDeletion(ctx, operation)
		return
	}
	if operation.ProviderTaskRef != "" {
		taskContext, cancel := context.WithTimeout(ctx, 30*time.Second)
		task, err := server.driver.TaskStatus(taskContext, operation.ProviderTaskRef)
		cancel()
		if err == nil {
			if task.Complete {
				server.finishBackupDelete(ctx, operation, request, task, driver)
			}
			return
		}
	}
	result, state, err := driver.ReconcileBackupDelete(ctx, request)
	if err != nil {
		server.recordReconcileError(operation, "backup_delete_uncertain", err)
		return
	}
	if state == domain.OperationStateSucceeded && result.Validate() == nil && result.BackupID == request.BackupID {
		server.storeBackupDeleteResult(operation, result)
	} else if state == domain.OperationStateFailed {
		server.persistOperationOutcome(operation, state, "provider_rejected", "backup_not_deleted")
	}
}

func (server *Server) finishBackupDelete(ctx context.Context, operation nodestate.Operation,
	request nodeproto.BackupDeleteRequest, task nodeproto.ProviderTask,
	driver backupDeleteDriver) nodestate.Operation {
	if !task.Succeeded {
		result, state, err := driver.ReconcileBackupDelete(ctx, request)
		if err == nil && state == domain.OperationStateSucceeded && result.Validate() == nil &&
			result.BackupID == request.BackupID {
			return server.storeBackupDeleteResult(operation, result)
		}
		if err == nil && state == domain.OperationStateUncertain {
			finished, finishErr := server.state.FinishOperation(operation.ID, domain.OperationStateFailed,
				"provider_failed", "provider_task_failed")
			if finishErr == nil {
				return finished
			}
		}
		return operation
	}
	result, err := driver.FinalizeBackupDelete(ctx, request)
	if err != nil || result.Validate() != nil || result.BackupID != request.BackupID {
		finished, finishErr := server.state.FinishOperation(operation.ID, domain.OperationStateUncertain,
			"backup_delete_finalize_uncertain", "backup_delete_uncertain")
		if finishErr == nil {
			return finished
		}
		return operation
	}
	return server.storeBackupDeleteResult(operation, result)
}

func (server *Server) storeBackupDeleteResult(operation nodestate.Operation,
	result nodeproto.BackupDeleteResult) nodestate.Operation {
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
