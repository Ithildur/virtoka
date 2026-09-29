package store

import (
	"context"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// BackupRepositoryReplaySecrets opens the pinned repository revision only for
// an accepted backup that still needs Node progress. The original dispatch
// secret limits first delivery; its expiry does not revoke accepted work.
func (s *Platform) BackupRepositoryReplaySecrets(ctx context.Context,
	operationID domain.OperationID) (nodeproto.BackupRepositorySecrets, error) {
	var secrets nodeproto.BackupRepositorySecrets
	err := s.Write(ctx, func(tx *PlatformTx) error {
		operation, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		delivery, err := getOperationDispatch(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		if operation.State.Terminal() || delivery.State != OperationDispatchAcknowledged ||
			delivery.NodeState.Terminal() {
			return fmt.Errorf("%w: Backup has no accepted work awaiting credentials", ErrConflict)
		}
		var repository nodeproto.BackupRepositoryTarget
		switch delivery.Method {
		case nodeproto.MethodBackupCreate:
			request, err := nodeproto.DecodePayload[nodeproto.BackupCreateRequest](delivery.Payload, 3<<20)
			if err != nil || request.ValidateIntent() != nil || operation.Type != domain.OperationTypeBackupCreate {
				return fmt.Errorf("%w: stored Backup create intent is invalid", ErrConflict)
			}
			repository = request.Repository
		case nodeproto.MethodBackupVerify:
			request, err := nodeproto.DecodePayload[nodeproto.BackupVerifyRequest](delivery.Payload, 1<<20)
			if err != nil || request.ValidateIntent() != nil || operation.Type != domain.OperationTypeBackupVerify {
				return fmt.Errorf("%w: stored Backup verify intent is invalid", ErrConflict)
			}
			repository = request.Repository
		case nodeproto.MethodBackupDelete:
			request, err := nodeproto.DecodePayload[nodeproto.BackupDeleteRequest](delivery.Payload, 1<<20)
			if err != nil || request.ValidateIntent() != nil || operation.Type != domain.OperationTypeBackupDelete {
				return fmt.Errorf("%w: stored Backup delete intent is invalid", ErrConflict)
			}
			repository = request.Repository
		case nodeproto.MethodBackupRestore:
			request, err := nodeproto.DecodePayload[nodeproto.BackupRestoreRequest](delivery.Payload, 3<<20)
			if err != nil || request.ValidateIntent() != nil || operation.Type != domain.OperationTypeBackupRestore {
				return fmt.Errorf("%w: stored Backup restore intent is invalid", ErrConflict)
			}
			repository = request.Repository
		default:
			return fmt.Errorf("%w: Operation does not resume Backup credentials", ErrConflict)
		}
		host, err := tx.GetHost(ctx, delivery.HostID)
		if err != nil {
			return err
		}
		if host.InstallationID != delivery.InstallationID || host.Lifecycle != domain.HostLifecycleEnrolled {
			return fmt.Errorf("%w: Backup Node installation changed", ErrConflict)
		}
		secrets, _, err = tx.backupRepositorySecrets(ctx, repository.RepositoryRevisionID)
		return err
	})
	if err != nil {
		secrets.Clear()
	}
	return secrets, err
}
