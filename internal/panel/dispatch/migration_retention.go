package dispatch

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

func (dispatcher *Dispatcher) runMigrationFinish(ctx context.Context,
	operation domain.Operation) (domain.Operation, error) {
	if operation.State == domain.OperationStateUncertain && operation.Phase != "source_cleanup_confirmed" {
		return operation, store.ErrOperationUncertain
	}
	if operation.State == domain.OperationStateQueued {
		var err error
		operation, err = dispatcher.store.StartMigrationFinish(ctx, operation.ID)
		if err != nil {
			return operation, err
		}
	}
	retention, err := dispatcher.store.MigrationRetentionForCleanup(ctx, operation.ID)
	if err != nil {
		return operation, err
	}
	var method nodeproto.Method
	var request any
	switch retention.Kind {
	case domain.MigrationRetentionNative:
		request, err = dispatcher.store.NativeMigrationRetentionCleanupRequest(ctx, operation.ID)
		if err != nil {
			return operation, err
		}
		method = nodeproto.MethodNativeMigrationCleanup
	case domain.MigrationRetentionCross:
		request, err = dispatcher.store.CrossMigrationRetentionCleanupRequest(ctx, operation.ID)
		if err != nil {
			return operation, err
		}
		method = nodeproto.MethodCrossMigrationCleanup
	case domain.MigrationRetentionHybrid:
		request, err = dispatcher.store.LiveMigrationRetentionCleanupRequest(ctx, operation.ID)
		if err != nil {
			return operation, err
		}
		method = nodeproto.MethodLiveMigrationEndpointCleanup
	default:
		return operation, fmt.Errorf("stored migration retention kind is invalid")
	}
	if operation.DispatchCount > 1 {
		switch value := request.(type) {
		case nodeproto.NativeMigrationCleanupRequest:
			value.RetryToken = operation.DispatchCount
			request = value
		case nodeproto.CrossMigrationCleanupRequest:
			value.RetryToken = operation.DispatchCount
			request = value
		case nodeproto.LiveMigrationEndpointCleanupRequest:
			value.RetryToken = operation.DispatchCount
			request = value
		}
	}
	status, err := dispatcher.callNativeMigrationChild(ctx, retention.SourceHostID,
		method, operation.ID, request)
	if err != nil {
		return dispatcher.store.FailMigrationFinish(ctx, operation.ID, true,
			"migration_source_cleanup_unresolved")
	}
	if status.State == domain.OperationStateRunning {
		return dispatcher.store.GetOperation(ctx, operation.ID)
	}
	if status.State != domain.OperationStateSucceeded {
		code := status.ErrorCode
		if code == "" {
			code = "migration_source_cleanup_failed"
		}
		return dispatcher.store.FailMigrationFinish(ctx, operation.ID,
			status.State == domain.OperationStateUncertain, code)
	}
	return dispatcher.completeMigrationFinish(ctx, operation, retention, status.Result)
}

func (dispatcher *Dispatcher) completeMigrationFinish(ctx context.Context,
	operation domain.Operation, retention domain.MigrationRetention,
	raw json.RawMessage) (domain.Operation, error) {
	switch retention.Kind {
	case domain.MigrationRetentionNative:
		var result nodeproto.NativeMigrationEndpointResult
		if json.Unmarshal(raw, &result) != nil || result.Validate() != nil || !result.Removed {
			return dispatcher.store.FailMigrationFinish(ctx, operation.ID, true,
				"migration_source_cleanup_result_invalid")
		}
		return dispatcher.store.CompleteNativeMigrationRetention(ctx, operation.ID, result)
	case domain.MigrationRetentionCross:
		var result nodeproto.CrossMigrationEndpointResult
		if json.Unmarshal(raw, &result) != nil || result.Validate() != nil || !result.Removed {
			return dispatcher.store.FailMigrationFinish(ctx, operation.ID, true,
				"migration_source_cleanup_result_invalid")
		}
		return dispatcher.store.CompleteCrossMigrationRetention(ctx, operation.ID, result)
	case domain.MigrationRetentionHybrid:
		var result nodeproto.LiveMigrationEndpointResult
		if json.Unmarshal(raw, &result) != nil || result.Validate() != nil || !result.Removed {
			return dispatcher.store.FailMigrationFinish(ctx, operation.ID, true,
				"migration_source_cleanup_result_invalid")
		}
		return dispatcher.store.CompleteLiveMigrationRetention(ctx, operation.ID, result)
	default:
		return operation, fmt.Errorf("stored migration retention kind is invalid")
	}
}
