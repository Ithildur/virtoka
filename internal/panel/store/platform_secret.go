package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/credential"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// CreateOperationSecret encrypts one purpose-bound secret record.
func (tx *PlatformTx) CreateOperationSecret(ctx context.Context, operationID domain.OperationID, direction domain.SecretDirection, purpose domain.OperationSecretPurpose, plaintext []byte, expiresAt time.Time) (domain.OperationSecret, error) {
	return tx.createOperationSecret(ctx, operationID, direction, purpose, domain.OperationSecretUntilExpiry, plaintext, expiresAt)
}

// CreateRetainedOperationSecret encrypts the initial password until it is replaced.
func (tx *PlatformTx) CreateRetainedOperationSecret(ctx context.Context, operationID domain.OperationID,
	purpose domain.OperationSecretPurpose, plaintext []byte, expiresAt time.Time) (domain.OperationSecret, error) {
	return tx.createOperationSecret(ctx, operationID, domain.SecretDirectionOutput, purpose,
		domain.OperationSecretUntilReplaced, plaintext, expiresAt)
}

func (tx *PlatformTx) createOperationSecret(ctx context.Context, operationID domain.OperationID,
	direction domain.SecretDirection, purpose domain.OperationSecretPurpose,
	retention domain.OperationSecretRetention, plaintext []byte, expiresAt time.Time) (domain.OperationSecret, error) {
	if len(plaintext) == 0 || len(plaintext) > 64*1024 ||
		(expiresAt.IsZero() && purpose != domain.OperationSecretInitialCredential) ||
		(!expiresAt.IsZero() && !expiresAt.After(tx.now)) {
		return domain.OperationSecret{}, fmt.Errorf("%w: secret value or expiry is invalid", ErrInvalid)
	}
	if direction != domain.SecretDirectionInput && direction != domain.SecretDirectionOutput || !validSecretPurpose(purpose) ||
		purpose == domain.OperationSecretPasswordReset && direction != domain.SecretDirectionInput {
		return domain.OperationSecret{}, fmt.Errorf("%w: secret direction or purpose is invalid", ErrInvalid)
	}
	if retention != domain.OperationSecretUntilExpiry && retention != domain.OperationSecretUntilReplaced ||
		retention == domain.OperationSecretUntilReplaced &&
			(direction != domain.SecretDirectionOutput || purpose != domain.OperationSecretInitialCredential) {
		return domain.OperationSecret{}, fmt.Errorf("%w: secret retention is invalid", ErrInvalid)
	}
	operation, err := tx.GetOperation(ctx, operationID)
	if err != nil {
		return domain.OperationSecret{}, err
	}
	if operation.State.Terminal() {
		return domain.OperationSecret{}, fmt.Errorf("%w: terminal Operation cannot receive a secret", ErrConflict)
	}
	id, err := newID("secret")
	if err != nil {
		return domain.OperationSecret{}, err
	}
	var expiry any
	if !expiresAt.IsZero() {
		expiresAt = databaseTime(expiresAt)
		expiry = expiresAt
	}
	expires := canonicalTime(expiresAt)
	envelope, err := tx.keyring.Seal("operation-secret", []string{
		id, string(operationID), string(direction), string(purpose), expires,
	}, plaintext)
	if err != nil {
		return domain.OperationSecret{}, err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO operation_secrets (
		id, operation_id, direction, purpose, retention, state, cipher_version,
		key_version, ciphertext, created_at, expires_at
	) VALUES (?, ?, ?, ?, ?, 'created', ?, ?, ?, ?, ?)`,
		id, operationID, direction, purpose, retention, envelope.CipherVersion,
		envelope.KeyVersion, envelope.Ciphertext, databaseTime(tx.now), expiry)
	if err != nil {
		return domain.OperationSecret{}, dbError(err)
	}
	return domain.OperationSecret{
		ID: id, OperationID: operationID, Direction: direction, Purpose: purpose, Retention: retention,
		State: domain.OperationSecretStateCreated, CipherVersion: envelope.CipherVersion,
		KeyVersion: envelope.KeyVersion, Ciphertext: envelope.Ciphertext,
		CreatedAt: tx.now, ExpiresAt: expiresAt,
	}, nil
}

// InputOperationSecret opens an unconsumed input. A delivered secret remains
// available until expiry; initial credentials have no time limit. An accepted
// image import retains its source until the operation ends; expiry only limits
// its first delivery.
func (s *Platform) InputOperationSecret(ctx context.Context, operationID domain.OperationID, purpose domain.OperationSecretPurpose, now time.Time) ([]byte, error) {
	secret, err := s.readOperationSecret(ctx, operationID, domain.SecretDirectionInput, purpose)
	if err != nil {
		return nil, err
	}
	if secret.State == domain.OperationSecretStateExpired {
		return nil, ErrSecretExpired
	}
	if purpose != domain.OperationSecretInitialCredential && !now.UTC().Before(secret.ExpiresAt) {
		if purpose != domain.OperationSecretImageSource {
			return nil, ErrSecretExpired
		}
		var accepted bool
		if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM operation_dispatches dispatch
			JOIN operations operation ON operation.id = dispatch.operation_id
			JOIN hosts host ON host.id = dispatch.host_id
			WHERE dispatch.operation_id = ? AND dispatch.method = 'image.import'
			  AND dispatch.state = 'acknowledged' AND dispatch.node_state IN ('queued','running','uncertain')
			  AND operation.type = 'image.import' AND operation.state IN ('running','uncertain')
			  AND host.installation_id = dispatch.installation_id AND host.lifecycle = 'enrolled'
		)`, operationID).Scan(&accepted); err != nil {
			return nil, err
		}
		if !accepted {
			return nil, ErrSecretExpired
		}
	}
	if secret.State != domain.OperationSecretStateCreated && secret.State != domain.OperationSecretStateDelivered {
		return nil, fmt.Errorf("%w: input secret is not deliverable", ErrConflict)
	}
	return s.openOperationSecret(secret)
}

// MarkOperationSecretDelivered records a positive Node receipt without consuming input.
func (tx *PlatformTx) MarkOperationSecretDelivered(ctx context.Context, id string) error {
	result, err := tx.rw.ExecContext(ctx, `UPDATE operation_secrets SET
		state = 'delivered', delivered_at = ?
		WHERE id = ? AND direction = 'input' AND state = 'created'`,
		databaseTime(tx.now), id)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: input secret cannot be marked delivered", ErrConflict)
	}
	return nil
}

// MarkOperationSecretApplied consumes a delivered input after confirmed Provider use.
func (tx *PlatformTx) MarkOperationSecretApplied(ctx context.Context, id string) error {
	result, err := tx.rw.ExecContext(ctx, `UPDATE operation_secrets SET
		state = 'applied', ciphertext = decode('', 'hex'), applied_at = ?
		WHERE id = ? AND direction = 'input' AND state = 'delivered'`,
		databaseTime(tx.now), id)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: input secret cannot be consumed", ErrConflict)
	}
	return nil
}

// applyInputOperationSecret erases an input only after a successful Node fact
// proves that the Provider accepted it. The state transition and audit event
// belong to the same Manager transaction as the Operation acknowledgement.
func (tx *PlatformTx) applyInputOperationSecret(ctx context.Context, operation domain.Operation, purpose domain.OperationSecretPurpose) error {
	secret, err := readOperationSecret(ctx, tx.rw, operation.ID, domain.SecretDirectionInput, purpose)
	if err != nil {
		return err
	}
	switch secret.State {
	case domain.OperationSecretStateCreated:
		if err := tx.MarkOperationSecretDelivered(ctx, secret.ID); err != nil {
			return err
		}
	case domain.OperationSecretStateDelivered:
	case domain.OperationSecretStateApplied, domain.OperationSecretStateExpired:
		// Retention has already erased expired inputs. The Operation outcome
		// remains authoritative even when the input can no longer be replayed.
		return nil
	default:
		return fmt.Errorf("%w: input secret cannot be applied from state %s", ErrConflict, secret.State)
	}
	if err := tx.MarkOperationSecretApplied(ctx, secret.ID); err != nil {
		return err
	}
	return tx.auditInputOperationSecret(ctx, operation, purpose, secret.State, domain.OperationSecretStateApplied)
}

// discardInputOperationSecret erases an input only when the protocol proves
// that no Provider call occurred, or when Node reports a definite rejection.
func (tx *PlatformTx) discardInputOperationSecret(ctx context.Context, operation domain.Operation, purpose domain.OperationSecretPurpose) error {
	secret, err := readOperationSecret(ctx, tx.rw, operation.ID, domain.SecretDirectionInput, purpose)
	if err != nil {
		return err
	}
	if secret.State == domain.OperationSecretStateExpired {
		return nil
	}
	if secret.State != domain.OperationSecretStateCreated && secret.State != domain.OperationSecretStateDelivered {
		return fmt.Errorf("%w: input secret cannot be discarded from state %s", ErrConflict, secret.State)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE operation_secrets
		SET state = 'expired', ciphertext = decode('', 'hex')
		WHERE id = ? AND direction = 'input' AND state IN ('created', 'delivered')`, secret.ID)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: input secret state changed", ErrConflict)
	}
	return tx.auditInputOperationSecret(ctx, operation, purpose, secret.State, domain.OperationSecretStateExpired)
}

func (tx *PlatformTx) expireOutputOperationSecret(ctx context.Context, operationID domain.OperationID,
	purpose domain.OperationSecretPurpose) error {
	secret, err := readOperationSecret(ctx, tx.rw, operationID, domain.SecretDirectionOutput, purpose)
	if err != nil {
		return err
	}
	if secret.State == domain.OperationSecretStateExpired {
		return nil
	}
	if secret.State != domain.OperationSecretStateCreated {
		return fmt.Errorf("%w: output secret cannot expire from state %s", ErrConflict, secret.State)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE operation_secrets SET state = 'expired', ciphertext = decode('', 'hex')
		WHERE id = ? AND direction = 'output' AND state = 'created'`, secret.ID)
	if err != nil {
		return dbError(err)
	}
	return requireChanged(result)
}

func (tx *PlatformTx) auditInputOperationSecret(ctx context.Context, operation domain.Operation,
	purpose domain.OperationSecretPurpose, before, after domain.OperationSecretState) error {
	if len(operation.Resources) == 0 {
		return fmt.Errorf("%w: Operation has no audit resource", ErrConflict)
	}
	beforeJSON, _ := json.Marshal(map[string]any{"purpose": purpose, "state": before})
	afterJSON, _ := json.Marshal(map[string]any{"purpose": purpose, "state": after})
	_, err := tx.appendAudit(ctx, AuditCreate{
		RequestID: "operation-secret:" + string(operation.ID), Actor: operation.Actor,
		Action: "operation.secret." + string(after), Resource: operation.Resources[0],
		OperationID: operation.ID, BindingGeneration: operation.BindingGeneration,
		Before: beforeJSON, After: afterJSON, Result: domain.AuditSucceeded,
	})
	return err
}

// ClaimOutputOperationSecret atomically consumes one output secret. Tenant
// callers supply the Owner observed during authorization so a concurrent
// transfer revokes the claim, including claims made through a delegation.
func (tx *PlatformTx) ClaimOutputOperationSecret(ctx context.Context, operationID domain.OperationID,
	purpose domain.OperationSecretPurpose, expectedOwner domain.UserID) ([]byte, error) {
	operation, err := tx.GetOperation(ctx, operationID)
	if err != nil {
		return nil, err
	}
	if operation.State != domain.OperationStateSucceeded {
		return nil, fmt.Errorf("%w: output secret is unavailable", ErrConflict)
	}
	if expectedOwner != "" {
		serverID, err := singleServerResource(operation.Resources)
		if err != nil {
			return nil, err
		}
		ownerID, err := tx.currentServerOwner(ctx, serverID)
		if err != nil {
			return nil, err
		}
		if ownerID != expectedOwner {
			return nil, fmt.Errorf("%w: Server Owner changed before the secret claim", ErrConflict)
		}
	}
	if purpose == domain.OperationSecretInitialCredential || purpose == domain.OperationSecretRescueCredential {
		var ready bool
		if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS(
			SELECT 1 FROM guest_credentials
			WHERE source_operation_id = ? AND purpose = ? AND state = 'applied'
		)`, operationID, purpose).Scan(&ready); err != nil {
			return nil, err
		}
		if !ready {
			return nil, fmt.Errorf("%w: Guest credential has not been applied", ErrConflict)
		}
	}
	secret, err := readOperationSecret(ctx, tx.rw, operationID, domain.SecretDirectionOutput, purpose)
	if err != nil {
		return nil, err
	}
	if secret.Retention == domain.OperationSecretUntilReplaced {
		return nil, fmt.Errorf("%w: retained output must be revealed through its Server", ErrConflict)
	}
	return tx.consumeOutputOperationSecret(ctx, secret)
}

func (tx *PlatformTx) consumeOutputOperationSecret(ctx context.Context, secret domain.OperationSecret) ([]byte, error) {
	if secret.State != domain.OperationSecretStateCreated || !tx.now.Before(secret.ExpiresAt) {
		return nil, ErrSecretExpired
	}
	plaintext, err := tx.keyring.Open(credential.Envelope{
		CipherVersion: secret.CipherVersion,
		KeyVersion:    secret.KeyVersion,
		Ciphertext:    secret.Ciphertext,
	}, "operation-secret", operationSecretAAD(secret))
	if err != nil {
		return nil, err
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE operation_secrets SET
		state = 'claimed', ciphertext = decode('', 'hex'), claimed_at = ?
		WHERE id = ? AND state = 'created' AND expires_at > ?`, databaseTime(tx.now), secret.ID, databaseTime(tx.now))
	if err != nil {
		clear(plaintext)
		return nil, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		clear(plaintext)
		return nil, ErrSecretExpired
	}
	return plaintext, nil
}

// expireOperationSecrets erases expired ciphertext, retaining only the original
// source needed by a dispatched image import until its owning operation ends.
func (tx *PlatformTx) expireOperationSecrets(ctx context.Context) error {
	_, err := tx.rw.ExecContext(ctx, `UPDATE operation_secrets SET state = 'expired', ciphertext = decode('', 'hex')
		WHERE id IN (
			SELECT id FROM operation_secrets
			WHERE state IN ('created', 'delivered') AND expires_at <= ?
			  AND (retention = 'until_expiry' OR purpose = 'password_reset')
			  AND purpose <> 'initial_credential'
			  AND NOT (direction = 'input' AND purpose = 'image_source' AND EXISTS (
				SELECT 1 FROM operation_dispatches dispatch JOIN operations operation ON operation.id = dispatch.operation_id
				WHERE dispatch.operation_id = operation_secrets.operation_id AND dispatch.method = 'image.import'
				  AND dispatch.state IN ('sending','uncertain','acknowledged')
				  AND operation.state IN ('running','uncertain')
			  ))
			ORDER BY expires_at, id LIMIT 1000
		)`, databaseTime(tx.now))
	return dbError(err)
}

func (s *Platform) readOperationSecret(ctx context.Context, operationID domain.OperationID, direction domain.SecretDirection, purpose domain.OperationSecretPurpose) (domain.OperationSecret, error) {
	return readOperationSecret(ctx, s.db, operationID, direction, purpose)
}

func readOperationSecret(ctx context.Context, queryer sqlQueryer, operationID domain.OperationID, direction domain.SecretDirection, purpose domain.OperationSecretPurpose) (domain.OperationSecret, error) {
	var secret domain.OperationSecret
	var createdAt time.Time
	var expiresAt sql.NullTime
	var deliveredAt, appliedAt, claimedAt sql.NullTime
	if err := queryer.QueryRowContext(ctx, `SELECT
		id, operation_id, direction, purpose, retention, state, cipher_version, key_version,
		ciphertext, created_at, expires_at, delivered_at, applied_at, claimed_at
		FROM operation_secrets WHERE operation_id = ? AND direction = ? AND purpose = ?`,
		operationID, direction, purpose).Scan(
		&secret.ID, &secret.OperationID, &secret.Direction, &secret.Purpose, &secret.Retention,
		&secret.State, &secret.CipherVersion, &secret.KeyVersion, &secret.Ciphertext,
		&createdAt, &expiresAt, &deliveredAt, &appliedAt, &claimedAt,
	); err != nil {
		if errorsIsNoRows(err) {
			return domain.OperationSecret{}, ErrNotFound
		}
		return domain.OperationSecret{}, fmt.Errorf("read Operation secret: %w", err)
	}
	var err error
	secret.CreatedAt, err = readTime(createdAt)
	if err != nil {
		return domain.OperationSecret{}, err
	}
	if expiresAt.Valid {
		secret.ExpiresAt, err = readTime(expiresAt.Time)
		if err != nil {
			return domain.OperationSecret{}, err
		}
	}
	secret.DeliveredAt, err = timePtr(deliveredAt)
	if err != nil {
		return domain.OperationSecret{}, err
	}
	secret.AppliedAt, err = timePtr(appliedAt)
	if err != nil {
		return domain.OperationSecret{}, err
	}
	secret.ClaimedAt, err = timePtr(claimedAt)
	return secret, err
}

func (s *Platform) openOperationSecret(secret domain.OperationSecret) ([]byte, error) {
	return s.keyring.Open(credential.Envelope{
		CipherVersion: secret.CipherVersion,
		KeyVersion:    secret.KeyVersion,
		Ciphertext:    secret.Ciphertext,
	}, "operation-secret", operationSecretAAD(secret))
}

func operationSecretAAD(secret domain.OperationSecret) []string {
	return []string{
		secret.ID, string(secret.OperationID), string(secret.Direction),
		string(secret.Purpose), canonicalTime(secret.ExpiresAt),
	}
}

func validSecretPurpose(purpose domain.OperationSecretPurpose) bool {
	switch purpose {
	case domain.OperationSecretInitialCredential, domain.OperationSecretRescueCredential,
		domain.OperationSecretPasswordReset,
		domain.OperationSecretCloudInit, domain.OperationSecretConsole,
		domain.OperationSecretImageSource, domain.OperationSecretBackupRepository:
		return true
	default:
		return false
	}
}

func (tx *PlatformTx) discardBackupRepositorySecret(ctx context.Context, operation domain.Operation,
	method nodeproto.Method, payload json.RawMessage) error {
	required := false
	switch method {
	case nodeproto.MethodBackupCreate:
		request, err := nodeproto.DecodePayload[nodeproto.BackupCreateRequest](payload, 3<<20)
		if err != nil || request.ValidateIntent() != nil {
			return fmt.Errorf("stored Backup create request is invalid")
		}
		required = request.Repository.NeedsSecrets()
	case nodeproto.MethodBackupVerify:
		request, err := nodeproto.DecodePayload[nodeproto.BackupVerifyRequest](payload, 1<<20)
		if err != nil || request.ValidateIntent() != nil {
			return fmt.Errorf("stored Backup verify request is invalid")
		}
		required = request.Repository.NeedsSecrets()
	case nodeproto.MethodBackupRestore:
		request, err := nodeproto.DecodePayload[nodeproto.BackupRestoreRequest](payload, 3<<20)
		if err != nil || request.ValidateIntent() != nil {
			return fmt.Errorf("stored Backup restore request is invalid")
		}
		required = request.Repository.NeedsSecrets()
	case nodeproto.MethodBackupDelete:
		request, err := nodeproto.DecodePayload[nodeproto.BackupDeleteRequest](payload, 1<<20)
		if err != nil || request.ValidateIntent() != nil {
			return fmt.Errorf("stored Backup delete request is invalid")
		}
		required = request.Repository.NeedsSecrets()
	default:
		return fmt.Errorf("%w: method has no Backup Repository secret", ErrInvalid)
	}
	if !required {
		return nil
	}
	return tx.discardInputOperationSecret(ctx, operation, domain.OperationSecretBackupRepository)
}
