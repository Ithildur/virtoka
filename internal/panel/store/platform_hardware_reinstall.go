package store

import (
	"context"
	"errors"
	"time"

	"github.com/Ithildur/virtoka/internal/credential"
	"github.com/Ithildur/virtoka/internal/domain"
)

// createHardwareReinstall prepares replacement resources only after the saved
// hardware has become committed. The final child owns the reinstall credential.
func (tx *PlatformTx) createHardwareReinstall(ctx context.Context, parent domain.Operation, binding domain.ServerBinding) (domain.Operation, error) {
	var password []byte
	secret, err := readOperationSecret(ctx, tx.rw, parent.ID, domain.SecretDirectionInput, domain.OperationSecretInitialCredential)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return domain.Operation{}, err
	}
	if err == nil {
		password, err = tx.keyring.Open(credential.Envelope{CipherVersion: secret.CipherVersion,
			KeyVersion: secret.KeyVersion, Ciphertext: secret.Ciphertext}, "operation-secret", operationSecretAAD(secret))
		if err != nil {
			return domain.Operation{}, err
		}
		defer clear(password)
	}
	create := tx.hardwareStepCreate(parent, binding, domain.OperationTypeServerReinstall, "reinstall", parent.Input)
	create.BindingGeneration = parent.BindingGeneration
	result, err := tx.createReinstallIntent(ctx, create, tx.now.Add(-2*time.Minute), ReinstallOptions{Password: password})
	if err != nil {
		return domain.Operation{}, err
	}
	if err := tx.eraseHardwareReinstallPassword(ctx, parent); err != nil {
		return domain.Operation{}, err
	}
	return result.Operation, nil
}

func (tx *PlatformTx) eraseHardwareReinstallPassword(ctx context.Context, parent domain.Operation) error {
	err := tx.discardInputOperationSecret(ctx, parent, domain.OperationSecretInitialCredential)
	if errors.Is(err, ErrNotFound) {
		return nil // SSH-key reinstall has no password input.
	}
	return err
}
