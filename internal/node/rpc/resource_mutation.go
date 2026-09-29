package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/node/provider"
	nodestate "github.com/Ithildur/virtoka/internal/node/state"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

func (server *Server) growVolume(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.ServerVolumeGrowRequest](frame.Payload, 1<<20)
	if err != nil || request.Validate() != nil || frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	digest, err := nodeproto.ServerVolumeGrowInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch", Message: "Operation input digest does not match typed input"}
	}
	native, nativeOK := server.driver.(nativeVolumeGrower)
	pve, pveOK := server.driver.(pveVolumeGrower)
	profile := server.state.Identity().Profile
	if request.Target.Native != nil && (!nativeOK || profile != domain.NodeProfileNativeQEMU) ||
		request.Target.Native == nil && (!pveOK || profile != domain.NodeProfilePVE) {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "Volume growth is unavailable"}
	}
	operation, _, failure := server.beginProviderOperation(frame, request.Operation, request.Target)
	if failure != nil {
		return nil, failure
	}
	return server.queueProviderWork(operation, func(ctx context.Context, operation nodestate.Operation) (any, *nodeproto.Error) {
		operation, err = server.state.BeginProviderDispatch(operation.ID, "intent_durable", "provider_write_started", "provider_write_uncertain")
		if err != nil {
			return nil, internalFailure()
		}
		if request.Target.Native != nil {
			result, growErr := native.GrowVolume(ctx, request)
			if growErr == nil && !volumeGrowResultMatches(request, result, profile) {
				growErr = fmt.Errorf("Native Volume growth result differs from the request")
			}
			if growErr != nil {
				finished, failure := server.finishDispatchError(operation, growErr, "volume_growth_uncertain")
				return operationStatus(finished), failure
			}
			return operationStatus(server.storeVolumeGrowResult(operation, result)), nil
		}
		task, dispatchErr := pve.StartVolumeGrow(ctx, request)
		if dispatchErr != nil {
			operation, failure = server.finishDispatchError(operation, dispatchErr, "volume_growth_uncertain")
			if failure != nil {
				return nil, failure
			}
			return operationStatus(operation), nil
		}
		operation, failure = server.acceptProviderTask(operation, task)
		if failure != nil {
			return nil, failure
		}
		if task.Complete {
			operation = server.finishVolumeGrow(ctx, operation, request, task, pve)
		}
		return operationStatus(operation), nil
	})
}

func (server *Server) finishVolumeGrow(parent context.Context, operation nodestate.Operation,
	request nodeproto.ServerVolumeGrowRequest, task nodeproto.ProviderTask,
	driver pveVolumeGrower) nodestate.Operation {
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	if !task.Succeeded {
		result, state, err := driver.ReconcileVolumeGrow(ctx, request)
		if err == nil && state == domain.OperationStateSucceeded &&
			volumeGrowResultMatches(request, result, server.state.Identity().Profile) {
			return server.storeVolumeGrowResult(operation, result)
		}
		if err == nil && state == domain.OperationStateFailed {
			finished, finishErr := server.state.FinishOperation(operation.ID,
				domain.OperationStateFailed, "provider_failed", "provider_task_failed")
			if finishErr == nil {
				return finished
			}
			return operation
		}
		finished, finishErr := server.state.FinishOperation(operation.ID,
			domain.OperationStateUncertain, "volume_growth_uncertain", "volume_growth_uncertain")
		if finishErr == nil {
			return finished
		}
		return operation
	}
	result, err := driver.FinalizeVolumeGrow(ctx, request)
	if err != nil || !volumeGrowResultMatches(request, result, server.state.Identity().Profile) {
		finished, finishErr := server.state.FinishOperation(operation.ID,
			domain.OperationStateUncertain, "volume_growth_finalize_uncertain", "volume_growth_uncertain")
		if finishErr == nil {
			return finished
		}
		return operation
	}
	return server.storeVolumeGrowResult(operation, result)
}

func volumeGrowResultMatches(request nodeproto.ServerVolumeGrowRequest,
	result nodeproto.ServerVolumeGrowResult, profile domain.NodeProfile) bool {
	nativeFactExpected := profile == domain.NodeProfileNativeQEMU
	return result.Validate() == nil && result.VolumeID == request.VolumeID &&
		result.ObjectID == request.ObjectID && result.SizeBytes == request.RequestedSize &&
		(result.NativeObject != nil) == nativeFactExpected
}

func (server *Server) storeVolumeGrowResult(operation nodestate.Operation,
	result nodeproto.ServerVolumeGrowResult) nodestate.Operation {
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

func (server *Server) changeVolume(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.ServerVolumeChangeRequest](frame.Payload, 1<<20)
	if err != nil || request.Validate() != nil || frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	digest, err := nodeproto.ServerVolumeChangeInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch", Message: "Operation input digest does not match typed input"}
	}
	driver, ok := server.driver.(runtimeResourceDriver)
	if !ok {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "runtime Volume changes are unavailable"}
	}
	operation, _, failure := server.beginProviderOperation(frame, request.Operation, request.Target)
	if failure != nil {
		return nil, failure
	}
	return server.queueProviderWork(operation, func(ctx context.Context, operation nodestate.Operation) (any, *nodeproto.Error) {
		operation, err = server.state.BeginProviderDispatch(operation.ID, "intent_durable", "provider_write_started", "provider_write_uncertain")
		if err != nil {
			return nil, internalFailure()
		}
		result, mutationErr := driver.ChangeVolume(ctx, request)
		nativeFactExpected := server.state.Identity().Profile == domain.NodeProfileNativeQEMU &&
			request.Change != domain.VolumeDelete
		if mutationErr == nil && (result.Validate() != nil || (result.NativeObject != nil) != nativeFactExpected) {
			mutationErr = fmt.Errorf("runtime Volume readback is invalid")
		}
		return server.finishResourceMutation(operation, result, mutationErr, "volume_change_uncertain")
	})
}

func (server *Server) changeNIC(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.ServerNICChangeRequest](frame.Payload, 1<<20)
	if err != nil || request.Validate() != nil || frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	digest, err := nodeproto.ServerNICChangeInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch", Message: "Operation input digest does not match typed input"}
	}
	driver, ok := server.driver.(runtimeResourceDriver)
	if !ok {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "runtime NIC changes are unavailable"}
	}
	transition, policyErr := server.nativeNICChangePolicy(request)
	if policyErr != nil {
		if errors.Is(policyErr, provider.ErrCapabilityMissing) {
			return nil, &nodeproto.Error{Code: "capability_missing", Message: "Native NIC policy is unavailable"}
		}
		return nil, invalidPayload()
	}
	var extra []nodestate.Resource
	if transition != nil {
		extra = []nodestate.Resource{nicPolicyResource()}
	}
	operation, _, failure := server.beginProviderOperation(frame,
		request.Operation, request.Target, extra...)
	if failure != nil {
		return nil, failure
	}
	return server.queueProviderWork(operation, func(ctx context.Context, operation nodestate.Operation) (any, *nodeproto.Error) {
		operation, err = server.state.BeginProviderDispatch(operation.ID, "intent_durable", "provider_write_started", "provider_write_uncertain")
		if err != nil {
			return nil, internalFailure()
		}
		if transition != nil {
			server.policyMu.Lock()
			defer server.policyMu.Unlock()
			if applyErr := server.applyNICPolicyKernelLocked(ctx, *request.NativePolicy,
				transition.after, transition.driver); applyErr != nil {
				// Local generation and clock checks reject before any policy write.
				if !errors.Is(applyErr, errNICPolicyStale) && !errors.Is(applyErr, errNICPolicyClock) {
					if rollbackErr := server.restoreNICPolicyLocked(ctx, request, transition); rollbackErr != nil {
						applyErr = errors.Join(provider.ErrWriteUncertain, applyErr,
							fmt.Errorf("restore NIC policy: %w", rollbackErr))
					}
				}
				return server.finishResourceMutation(operation, nodeproto.ServerNICChangeResult{},
					applyErr, "nic_policy_uncertain")
			}
		}
		if request.Target.PVE != nil {
			server.policyMu.Lock()
			defer server.policyMu.Unlock()
			request = server.effectivePVEChange(request)
		}
		result, mutationErr := driver.ChangeNIC(ctx, request)
		if mutationErr == nil && (result.Validate() != nil || !nicChangeResultMatches(request, result)) {
			mutationErr = fmt.Errorf("runtime NIC readback is invalid")
		}
		if transition != nil {
			if mutationErr != nil && providerMutationRejected(mutationErr) {
				if rollbackErr := server.restoreNICPolicyLocked(ctx, request,
					transition); rollbackErr != nil {
					mutationErr = errors.Join(provider.ErrWriteUncertain, mutationErr,
						fmt.Errorf("restore NIC policy: %w", rollbackErr))
				}
			} else {
				if _, commitErr := server.state.CommitNICPolicies(request.NativePolicy.Generation,
					transition.after); commitErr != nil {
					return nil, internalFailure()
				}
			}
		}
		return server.finishResourceMutation(operation, result, mutationErr, "nic_change_uncertain")
	})
}

type nativeNICPolicyTransition struct {
	before []domain.EffectiveNICPolicy
	after  []domain.EffectiveNICPolicy
	driver nicPolicyDriver
}

func (server *Server) nativeNICChangePolicy(request nodeproto.ServerNICChangeRequest) (
	*nativeNICPolicyTransition, error) {
	if request.Target.Native == nil {
		return nil, nil
	}
	identity := server.state.Identity()
	driver, ok := server.driver.(nicPolicyDriver)
	if !ok || identity.Profile != domain.NodeProfileNativeQEMU || request.NativePolicyBefore == nil ||
		request.NativePolicy == nil ||
		request.NativePolicy.InstallationID != identity.InstallationID ||
		request.NativePolicyBefore.InstallationID != identity.InstallationID {
		return nil, provider.ErrCapabilityMissing
	}
	before, err := request.NativePolicyBefore.Compile()
	if err != nil {
		return nil, provider.ErrInvalidTarget
	}
	after, err := request.NativePolicy.Compile()
	if err != nil {
		return nil, provider.ErrInvalidTarget
	}
	return &nativeNICPolicyTransition{before: before, after: after, driver: driver}, nil
}

func (server *Server) restoreNICPolicyLocked(ctx context.Context, request nodeproto.ServerNICChangeRequest,
	transition *nativeNICPolicyTransition) error {
	if err := server.applyNICPolicyKernelLocked(ctx, *request.NativePolicyBefore,
		transition.before, transition.driver); err != nil {
		return err
	}
	_, err := server.state.CommitNICPolicies(request.NativePolicyBefore.Generation, transition.before)
	return err
}

func providerMutationRejected(err error) bool {
	return !errors.Is(err, provider.ErrWriteUncertain) && (errors.Is(err, provider.ErrCapabilityMissing) || errors.Is(err, provider.ErrInvalidTarget) ||
		errors.Is(err, provider.ErrOwnershipConflict) || errors.Is(err, provider.ErrConfigChanged) ||
		errors.Is(err, provider.ErrProviderBusy) || errors.Is(err, provider.ErrProviderUnavailable))
}

func nicChangeResultMatches(request nodeproto.ServerNICChangeRequest,
	result nodeproto.ServerNICChangeResult) bool {
	identity := request.After
	if identity == nil {
		identity = request.Before
	}
	return identity != nil && result.NICID == identity.NICID && result.Change == request.Change
}

func (server *Server) mountMedia(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	if server.state.Identity().Profile == domain.NodeProfilePVE {
		return server.mountPVEMedia(ctx, frame)
	}
	return server.mountNativeMedia(ctx, frame)
}

func (server *Server) ejectMedia(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	if server.state.Identity().Profile == domain.NodeProfilePVE {
		return server.ejectPVEMedia(ctx, frame)
	}
	return server.ejectNativeMedia(ctx, frame)
}

func (server *Server) mountNativeMedia(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.NativeMediaMountRequest](frame.Payload, 1<<20)
	if err != nil || request.Validate() != nil || frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	digest, err := nodeproto.NativeMediaMountInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch", Message: "Operation input digest does not match typed input"}
	}
	driver, ok := server.driver.(nativeResourceDriver)
	if !ok || server.state.Identity().Profile != domain.NodeProfileNativeQEMU {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "Native media mount is unavailable"}
	}
	return server.queueMediaChange(frame, request.Operation, request.Target, "media_mount_uncertain", func(ctx context.Context) (any, error) {
		return driver.MountMedia(ctx, request)
	})
}

func (server *Server) mountPVEMedia(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.PVEMediaMountRequest](frame.Payload, 1<<20)
	if err != nil || request.Validate() != nil || frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	digest, err := nodeproto.PVEMediaMountInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch", Message: "Operation input digest does not match typed input"}
	}
	driver, ok := server.driver.(pveMediaDriver)
	if !ok {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "PVE media mount is unavailable"}
	}
	return server.queueMediaChange(frame, request.Operation, request.Target, "media_mount_uncertain", func(ctx context.Context) (any, error) {
		return driver.MountMedia(ctx, request)
	})
}

func (server *Server) ejectNativeMedia(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.NativeMediaEjectRequest](frame.Payload, 1<<20)
	if err != nil || request.Validate() != nil || frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	digest, err := nodeproto.NativeMediaEjectInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch", Message: "Operation input digest does not match typed input"}
	}
	driver, ok := server.driver.(nativeResourceDriver)
	if !ok || server.state.Identity().Profile != domain.NodeProfileNativeQEMU {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "Native media eject is unavailable"}
	}
	return server.queueMediaChange(frame, request.Operation, request.Target, "media_eject_uncertain", func(ctx context.Context) (any, error) {
		return driver.EjectMedia(ctx, request)
	})
}

func (server *Server) ejectPVEMedia(ctx context.Context, frame nodeproto.Frame) (any, *nodeproto.Error) {
	request, err := nodeproto.DecodePayload[nodeproto.PVEMediaEjectRequest](frame.Payload, 1<<20)
	if err != nil || request.Validate() != nil || frame.Header.OperationID != string(request.Operation.OperationID) {
		return nil, invalidPayload()
	}
	digest, err := nodeproto.PVEMediaEjectInputDigest(request)
	if err != nil || digest != request.Operation.InputDigest {
		return nil, &nodeproto.Error{Code: "input_digest_mismatch", Message: "Operation input digest does not match typed input"}
	}
	driver, ok := server.driver.(pveMediaDriver)
	if !ok {
		return nil, &nodeproto.Error{Code: "capability_missing", Message: "PVE media eject is unavailable"}
	}
	return server.queueMediaChange(frame, request.Operation, request.Target, "media_eject_uncertain", func(ctx context.Context) (any, error) {
		return driver.EjectMedia(ctx, request)
	})
}

func (server *Server) queueMediaChange(frame nodeproto.Frame, meta nodeproto.OperationMeta, target nodeproto.ServerTarget,
	uncertainCode string, apply func(context.Context) (any, error)) (any, *nodeproto.Error) {
	operation, _, failure := server.beginProviderOperation(frame, meta, target)
	if failure != nil {
		return nil, failure
	}
	return server.queueProviderWork(operation, func(ctx context.Context, queued nodestate.Operation) (any, *nodeproto.Error) {
		dispatch, err := server.state.BeginProviderDispatch(queued.ID, "intent_durable", "provider_write_started", "provider_write_uncertain")
		if err != nil {
			return nil, internalFailure()
		}
		result, err := apply(ctx)
		return server.finishResourceMutation(dispatch, result, err, uncertainCode)
	})
}

func (server *Server) finishResourceMutation(operation nodestate.Operation, result any,
	mutationErr error, uncertainCode string) (any, *nodeproto.Error) {
	if mutationErr != nil {
		state, phase, code := domain.OperationStateUncertain, "provider_write_uncertain", uncertainCode
		switch {
		case errors.Is(mutationErr, provider.ErrWriteUncertain):
			// Post-write and rollback failures take precedence over rejection codes.
		case errors.Is(mutationErr, errNICPolicyStale):
			state, phase, code = domain.OperationStateFailed, "provider_rejected", "config_changed"
		case errors.Is(mutationErr, errNICPolicyClock):
			state, phase, code = domain.OperationStateFailed, "provider_rejected", "clock_unsynchronized"
		case errors.Is(mutationErr, provider.ErrCapabilityMissing):
			state, phase, code = domain.OperationStateFailed, "provider_rejected", "capability_missing"
		case errors.Is(mutationErr, provider.ErrInvalidTarget):
			state, phase, code = domain.OperationStateFailed, "provider_rejected", "provider_target_invalid"
		case errors.Is(mutationErr, provider.ErrOwnershipConflict):
			state, phase, code = domain.OperationStateFailed, "provider_rejected", "ownership_conflict"
		case errors.Is(mutationErr, provider.ErrConfigChanged):
			state, phase, code = domain.OperationStateFailed, "provider_rejected", "config_changed"
		case errors.Is(mutationErr, provider.ErrProviderBusy):
			state, phase, code = domain.OperationStateFailed, "provider_rejected", "provider_busy"
		case errors.Is(mutationErr, provider.ErrProviderUnavailable):
			state, phase, code = domain.OperationStateFailed, "provider_rejected", "provider_unavailable"
		}
		finished, err := server.state.FinishOperation(operation.ID, state, phase, code)
		if err != nil {
			return nil, internalFailure()
		}
		return operationStatus(finished), nil
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return nil, internalFailure()
	}
	finished, err := server.state.FinishOperationWithResult(operation.ID, domain.OperationStateSucceeded,
		"provider_succeeded", "", raw)
	if err != nil {
		return nil, internalFailure()
	}
	return operationStatus(finished), nil
}
