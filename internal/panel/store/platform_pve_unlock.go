package store

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// CreatePVEUnlockIntent records a configuration-lock repair independently of the
// blocked business operation. It never releases that operation's resources.
func (s *Platform) CreatePVEUnlockIntent(ctx context.Context, serverID domain.ServerID, input domain.OperationCreate) (domain.Operation, bool, error) {
	var operation domain.Operation
	var reused bool
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var selected domain.UnlockServerIntent
		if json.Unmarshal(input.Input, &selected) != nil || selected.BindingGeneration == 0 ||
			!validPVERevision(selected.ExpectedRevision) || selected.ExpectedLock == "" || len(selected.ExpectedLock) > 64 ||
			strings.TrimSpace(selected.Reason) == "" || len(selected.Reason) > 1024 {
			return fmt.Errorf("%w: current PVE configuration lock and a reason are required", ErrInvalid)
		}
		binding, err := tx.CurrentBinding(ctx, serverID)
		if err != nil {
			return err
		}
		if binding.PVE == nil || binding.Generation != selected.BindingGeneration {
			return ErrConflict
		}
		host, err := tx.GetHost(ctx, binding.HostID)
		if err != nil {
			return err
		}
		if host.Maintenance || host.Lifecycle != domain.HostLifecycleEnrolled || !host.Capabilities.Has(domain.CapabilityServerUnlock) {
			return ErrConflict
		}
		resource := domain.ResourceRef{Kind: domain.ResourceKindBackend,
			ID: fmt.Sprintf("pve-lock:%s:%d:%s:%d", binding.ProviderID, binding.HostID, binding.PVE.GuestType, binding.PVE.VMID)}
		input.Type = domain.OperationTypeServerUnlock
		input.BindingGeneration = binding.Generation
		input.Resources = []domain.ResourceRef{{Kind: domain.ResourceKindServer, ID: string(serverID)},
			{Kind: domain.ResourceKindProvider, ID: string(binding.ProviderID)},
			{Kind: domain.ResourceKindHost, ID: strconv.FormatInt(int64(binding.HostID), 10)}, resource}
		input.Locks = []domain.OperationLock{{Resource: resource, Generation: binding.Generation}}
		operation, reused, err = tx.CreateOperation(ctx, input)
		return err
	})
	return operation, reused, err
}

// PreparePVEUnlockDispatch fixes the Node installation and the existing Binding.
func (s *Platform) PreparePVEUnlockDispatch(ctx context.Context, id domain.OperationID) (OperationDispatch, error) {
	var dispatch OperationDispatch
	rejected := false
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		if dispatch, err = getOperationDispatch(ctx, tx.rw, id); err == nil {
			return nil
		} else if !errors.Is(err, ErrNotFound) {
			return err
		}
		operation, err := tx.GetOperation(ctx, id)
		if err != nil {
			return err
		}
		if operation.Type != domain.OperationTypeServerUnlock || operation.State != domain.OperationStateQueued {
			return ErrConflict
		}
		serverID, err := singleServerResource(operation.Resources)
		if err != nil {
			return err
		}
		binding, err := tx.CurrentBinding(ctx, serverID)
		if err != nil {
			return err
		}
		if binding.PVE == nil || binding.Generation != operation.BindingGeneration {
			_, err := tx.FinishOperation(ctx, id, operation.State, OperationFinish{
				State: domain.OperationStateFailed, Phase: "configuration_rejected", ErrorCode: "config_changed",
			})
			rejected = err == nil
			return err
		}
		host, err := tx.GetHost(ctx, binding.HostID)
		if err != nil {
			return err
		}
		if host.Maintenance || host.Lifecycle != domain.HostLifecycleEnrolled || !host.Capabilities.Has(domain.CapabilityServerUnlock) {
			return ErrConflict
		}
		var selected domain.UnlockServerIntent
		if err := json.Unmarshal(operation.Input, &selected); err != nil {
			return err
		}
		request := nodeproto.PVEGuestUnlockRequest{Operation: nodeproto.OperationMeta{OperationID: id, BindingGeneration: binding.Generation},
			Target:           nodeproto.ServerTarget{ServerID: serverID, IncarnationID: binding.IncarnationID, PVE: binding.PVE},
			ExpectedRevision: selected.ExpectedRevision, ExpectedLock: selected.ExpectedLock}
		request.Operation.InputDigest, err = nodeproto.PVEGuestUnlockInputDigest(request)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(request)
		if err != nil {
			return err
		}
		_, err = tx.rw.ExecContext(ctx, `INSERT INTO operation_dispatches
			(operation_id, host_id, installation_id, protocol, method, payload_json, input_digest, state, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, 'prepared', ?)`, id, host.ID, host.InstallationID, nodeproto.ProtocolBusinessV1,
			nodeproto.MethodPVEGuestUnlock, string(raw), request.Operation.InputDigest, databaseTime(tx.now))
		if err != nil {
			return dbError(err)
		}
		dispatch, err = getOperationDispatch(ctx, tx.rw, id)
		return err
	})
	if err == nil && rejected {
		return dispatch, ErrConflict
	}
	return dispatch, err
}

// CompletePVEUnlock commits the Node's confirmed configuration-lock removal.
func (s *Platform) CompletePVEUnlock(ctx context.Context, id domain.OperationID) (domain.Operation, error) {
	var completed domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		operation, err := tx.GetOperation(ctx, id)
		if err != nil {
			return err
		}
		if operation.Type != domain.OperationTypeServerUnlock {
			return ErrConflict
		}
		if operation.State.Terminal() {
			completed = operation
			return nil
		}
		dispatch, err := getOperationDispatch(ctx, tx.rw, id)
		if err != nil {
			return err
		}
		if dispatch.State != OperationDispatchAcknowledged || dispatch.NodeState != domain.OperationStateSucceeded {
			return ErrConflict
		}
		completed, err = tx.FinishOperation(ctx, id, operation.State, OperationFinish{State: domain.OperationStateSucceeded, Phase: "pve_unlocked"})
		return err
	})
	return completed, err
}
