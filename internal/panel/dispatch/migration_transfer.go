package dispatch

import (
	"context"
	"errors"
	"fmt"
	"net"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/nodeclient"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

type migrationRoute struct {
	source, destination domain.HostID
	address             string
	crossProvider       bool
}

func (dispatcher *Dispatcher) advanceMigrationTransfer(ctx context.Context,
	route migrationRoute, transfer domain.DataTransfer,
	sourceObject, destinationObject nodeproto.DataTransferObject) error {
	ref := nodeproto.DataTransferRef{TransferID: transfer.ID, OperationID: transfer.OperationID}
	if transfer.State == domain.DataTransferStateSucceeded {
		var sourceStatus nodeproto.DataTransferStatus
		if err := dispatcher.node.Call(ctx, route.source, nodeproto.ProtocolBusinessV1,
			nodeproto.MethodDataTransferStatus, transfer.OperationID, ref, &sourceStatus); err != nil {
			if remote, ok := errors.AsType[*nodeclient.RemoteError](err); ok && remote.Code == "not_found" {
				return dispatcher.commitMigrationTransfer(ctx, route, transfer)
			}
			return err
		}
		return dispatcher.completeMigrationTransfer(ctx, route, transfer, ref, sourceStatus)
	}
	if transfer.State == domain.DataTransferStateAuthorized {
		var err error
		transfer, err = dispatcher.store.StartMigrationTransfer(ctx, transfer.ID)
		if err != nil {
			return err
		}
	}
	starting := transfer.State == domain.DataTransferStatePending
	if starting {
		if err := dispatcher.prepareMigrationTransfer(ctx, route, transfer, ref, sourceObject, destinationObject); err != nil {
			return err
		}
	}

	sourceStatus, destinationStatus, err := dispatcher.migrationTransferStatus(ctx, route, ref)
	if err != nil {
		return err
	}
	current, err := dispatcher.store.UpdateMigrationTransfer(ctx, transfer.ID, destinationStatus)
	if err != nil {
		return err
	}
	if destinationStatus.State == domain.DataTransferStateSucceeded &&
		current.State == domain.DataTransferStateSucceeded {
		return dispatcher.completeMigrationTransfer(ctx, route, transfer, ref, sourceStatus)
	}
	if transferTerminalFailure(sourceStatus.State) || transferTerminalFailure(destinationStatus.State) {
		code := "native_data_transfer_failed"
		if route.crossProvider {
			code = "cross_provider_data_transfer_failed"
		}
		return dispatcher.transferUncertain(ctx, route, transfer.OperationID, transferFailureCode(sourceStatus, code))
	}
	if starting {
		return nil
	}
	return dispatcher.resumeAuthorizedMigrationTransfer(ctx, route.source, ref, sourceStatus)
}

func (dispatcher *Dispatcher) prepareMigrationTransfer(ctx context.Context, route migrationRoute,
	transfer domain.DataTransfer, ref nodeproto.DataTransferRef, sourceObject, destinationObject nodeproto.DataTransferObject) error {
	identity := nodeproto.DataTransferIdentity{TransferID: transfer.ID, OperationID: transfer.OperationID,
		SourceHostID: route.source, DestinationHostID: route.destination,
		Manifest: transfer.Manifest, ExpiresAt: transfer.ExpiresAt}
	destinationPrepare := migrationTransferPrepare(identity, nodeproto.DataTransferDestination,
		destinationObject)
	var destination nodeproto.DataTransferPrepareResponse
	if err := dispatcher.node.Call(ctx, route.destination, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodDataTransferPrepare, transfer.OperationID,
		destinationPrepare, &destination); err != nil {
		return err
	}
	sourcePrepare := migrationTransferPrepare(identity, nodeproto.DataTransferSource, sourceObject)
	var source nodeproto.DataTransferPrepareResponse
	if err := dispatcher.node.Call(ctx, route.source, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodDataTransferPrepare, transfer.OperationID, sourcePrepare, &source); err != nil {
		return err
	}
	if destination.Validate() != nil || source.Validate() != nil ||
		destination.TransferID != transfer.ID || source.TransferID != transfer.ID {
		return fmt.Errorf("migration DataTransfer endpoint preparation is invalid")
	}
	authorization, err := nodeproto.DataTransferAuthorizationDigest(identity,
		source.Fingerprint, destination.Fingerprint)
	if err != nil {
		return err
	}
	var destinationStatus nodeproto.DataTransferStatus
	if err := dispatcher.node.Call(ctx, route.destination, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodDataTransferAuthorize, transfer.OperationID,
		nodeproto.DataTransferAuthorizeRequest{Identity: identity,
			Role: nodeproto.DataTransferDestination, PeerFingerprint: source.Fingerprint,
			AuthorizationDigest: authorization}, &destinationStatus); err != nil {
		return err
	}
	var sourceStatus nodeproto.DataTransferStatus
	if err := dispatcher.node.Call(ctx, route.source, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodDataTransferAuthorize, transfer.OperationID,
		nodeproto.DataTransferAuthorizeRequest{Identity: identity, Role: nodeproto.DataTransferSource,
			PeerFingerprint: destination.Fingerprint, AuthorizationDigest: authorization,
			PeerAddress: net.JoinHostPort(route.address,
				fmt.Sprint(destination.ListenerPort))}, &sourceStatus); err != nil {
		return err
	}
	if err := dispatcher.store.AuthorizeMigrationTransfer(ctx, transfer.ID,
		source.Fingerprint, destination.Fingerprint, authorization); err != nil {
		return err
	}
	if _, err := dispatcher.store.StartMigrationTransfer(ctx, transfer.ID); err != nil {
		return err
	}
	return dispatcher.resumeAuthorizedMigrationTransfer(ctx, route.source, ref, sourceStatus)
}

func migrationTransferPrepare(identity nodeproto.DataTransferIdentity, role nodeproto.DataTransferRole,
	object nodeproto.DataTransferObject) nodeproto.DataTransferPrepareRequest {
	request := nodeproto.DataTransferPrepareRequest{Identity: identity, Role: role}
	if object.PVE != nil {
		value := *object.PVE
		request.PVE = &value
	} else if object.Native != nil {
		request.Native = *object.Native
	}
	return request
}

// resumeAuthorizedMigrationTransfer completes the explicit source-side Run
// after a persisted authorized/transferring transfer lost its response.
func (dispatcher *Dispatcher) resumeAuthorizedMigrationTransfer(ctx context.Context,
	hostID domain.HostID, ref nodeproto.DataTransferRef,
	status nodeproto.DataTransferStatus) error {
	if status.State != domain.DataTransferStateAuthorized && status.State != domain.DataTransferStateUncertain {
		return nil
	}
	return dispatcher.node.Call(ctx, hostID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodDataTransferRun, ref.OperationID, ref, &status)
}

// The source persists its final offset before sending the last frame. Read the
// destination first so its success cannot be paired with a stale source offset.
func (dispatcher *Dispatcher) migrationTransferStatus(ctx context.Context, route migrationRoute,
	ref nodeproto.DataTransferRef) (source, destination nodeproto.DataTransferStatus, err error) {
	err = dispatcher.node.Call(ctx, route.destination, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodDataTransferStatus, ref.OperationID, ref, &destination)
	if err == nil {
		err = dispatcher.node.Call(ctx, route.source, nodeproto.ProtocolBusinessV1,
			nodeproto.MethodDataTransferStatus, ref.OperationID, ref, &source)
	}
	return source, destination, err
}

func (dispatcher *Dispatcher) completeMigrationTransfer(ctx context.Context,
	route migrationRoute, transfer domain.DataTransfer, ref nodeproto.DataTransferRef,
	sourceStatus nodeproto.DataTransferStatus) error {
	if sourceStatus.State != domain.DataTransferStateSucceeded {
		if sourceStatus.CommittedOffset != transfer.Manifest.SizeBytes {
			code := "native_data_source_incomplete"
			if route.crossProvider {
				code = "cross_provider_data_source_incomplete"
			}
			return dispatcher.transferUncertain(ctx, route, transfer.OperationID, code)
		}
		if err := dispatcher.node.Call(ctx, route.source, nodeproto.ProtocolBusinessV1,
			nodeproto.MethodDataTransferSourceComplete, transfer.OperationID,
			ref, &sourceStatus); err != nil {
			return err
		}
	}
	if sourceStatus.State != domain.DataTransferStateSucceeded {
		return fmt.Errorf("source DataTransfer completion response is invalid")
	}
	return dispatcher.commitMigrationTransfer(ctx, route, transfer)
}

func (dispatcher *Dispatcher) commitMigrationTransfer(ctx context.Context, route migrationRoute, transfer domain.DataTransfer) error {
	if route.crossProvider {
		return dispatcher.store.CompleteCrossMigrationTransfer(ctx, transfer.OperationID, transfer.ID)
	}
	return dispatcher.store.CompleteNativeMigrationTransfer(ctx, transfer.OperationID, transfer.ID)
}

func (dispatcher *Dispatcher) transferUncertain(ctx context.Context, route migrationRoute, id domain.OperationID, code string) error {
	mark := dispatcher.store.MarkNativeMigrationUncertain
	if route.crossProvider {
		mark = dispatcher.store.MarkCrossMigrationUncertain
	}
	_, err := mark(ctx, id, nodeproto.NativeMigrationDestinationStaged, code)
	return errors.Join(store.ErrOperationUncertain, err)
}

func transferTerminalFailure(state domain.DataTransferState) bool {
	return state == domain.DataTransferStateFailed || state == domain.DataTransferStateExpired
}

func transferFailureCode(source nodeproto.DataTransferStatus, fallback string) string {
	if source.State == domain.DataTransferStateFailed {
		switch source.ErrorCode {
		case nodeproto.DataTransferSourceUnreadable, nodeproto.DataTransferSourceTruncated:
			return source.ErrorCode
		}
	}
	return fallback
}
