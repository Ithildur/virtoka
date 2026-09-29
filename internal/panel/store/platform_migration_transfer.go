package store

import (
	"context"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// AuthorizeMigrationTransfer records peer fingerprints once for a pending transfer.
func (s *Platform) AuthorizeMigrationTransfer(ctx context.Context,
	id domain.DataTransferID, sourceFingerprint, destinationFingerprint, authorizationDigest string) error {
	return s.Write(ctx, func(tx *PlatformTx) error {
		current, err := tx.GetDataTransfer(ctx, id)
		if err != nil || current.State != domain.DataTransferStatePending {
			return err
		}
		return tx.authorizeDataTransfer(ctx, id, sourceFingerprint, destinationFingerprint, authorizationDigest)
	})
}

// StartMigrationTransfer resumes an existing transfer or starts an authorized one.
func (s *Platform) StartMigrationTransfer(ctx context.Context,
	id domain.DataTransferID) (domain.DataTransfer, error) {
	var transfer domain.DataTransfer
	err := s.Write(ctx, func(tx *PlatformTx) error {
		current, err := tx.GetDataTransfer(ctx, id)
		if err != nil {
			return err
		}
		if current.State == domain.DataTransferStateAuthorized {
			transfer, err = tx.StartDataTransfer(ctx, id)
		} else {
			transfer = current
		}
		return err
	})
	return transfer, err
}

// UpdateMigrationTransfer applies the destination’s committed offset and state.
func (s *Platform) UpdateMigrationTransfer(ctx context.Context,
	id domain.DataTransferID, status nodeproto.DataTransferStatus) (domain.DataTransfer, error) {
	var transfer domain.DataTransfer
	err := s.Write(ctx, func(tx *PlatformTx) error {
		current, err := tx.GetDataTransfer(ctx, id)
		if err != nil {
			return err
		}
		if status.CommittedOffset > current.CommittedOffset {
			current, err = tx.CommitDataTransferOffset(ctx, id, current.CommittedOffset,
				status.CommittedOffset)
			if err != nil {
				return err
			}
		}
		if status.State == domain.DataTransferStateSucceeded && current.State == domain.DataTransferStateTransferring {
			current, err = tx.SetDataTransferState(ctx, id, current.State, domain.DataTransferStateVerifying)
			if err == nil {
				current, err = tx.SetDataTransferState(ctx, id, current.State, domain.DataTransferStateSucceeded)
			}
		} else if status.State == domain.DataTransferStateSucceeded && current.State == domain.DataTransferStateUncertain {
			current, err = tx.SetDataTransferState(ctx, id, current.State, domain.DataTransferStateSucceeded)
		} else if (status.State == domain.DataTransferStateFailed || status.State == domain.DataTransferStateExpired) &&
			current.State != status.State {
			current, err = tx.SetDataTransferState(ctx, id, current.State, status.State)
		} else if status.State == domain.DataTransferStateUncertain && current.State == domain.DataTransferStateTransferring {
			current, err = tx.SetDataTransferState(ctx, id, current.State, status.State)
		}
		transfer = current
		return err
	})
	return transfer, err
}
