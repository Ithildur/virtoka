package store

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"

	credentialvault "github.com/Ithildur/virtoka/internal/credential"
	"github.com/Ithildur/virtoka/internal/domain"
)

func (tx *PlatformTx) createGuestCredential(ctx context.Context, operationID domain.OperationID,
	serverID domain.ServerID, generation uint64, purpose domain.OperationSecretPurpose,
	username string, createdAt, expiresAt time.Time, password []byte) error {
	if operationID == "" || serverID == "" || generation == 0 || username == "" || len(username) > 128 ||
		(purpose != domain.OperationSecretInitialCredential && !expiresAt.After(createdAt)) ||
		(purpose != domain.OperationSecretInitialCredential && purpose != domain.OperationSecretRescueCredential) {
		return fmt.Errorf("%w: Guest credential contract is invalid", ErrInvalid)
	}
	for _, character := range username {
		if character < 0x21 || character == 0x7f {
			return fmt.Errorf("%w: Guest credential username is invalid", ErrInvalid)
		}
	}
	ownerID, err := tx.currentServerOwner(ctx, serverID)
	if err != nil {
		return err
	}
	if len(password) == 0 {
		password, err = guestCredentialPassword()
		if err != nil {
			return err
		}
	}
	defer clear(password)
	var expiry any = databaseTime(expiresAt)
	if purpose == domain.OperationSecretInitialCredential {
		expiresAt = time.Time{}
		expiry = nil
	}
	if _, err := tx.CreateOperationSecret(ctx, operationID, domain.SecretDirectionInput,
		purpose, password, expiresAt); err != nil {
		return err
	}
	if purpose == domain.OperationSecretInitialCredential {
		if _, err := tx.CreateRetainedOperationSecret(ctx, operationID, purpose, password, expiresAt); err != nil {
			return err
		}
	} else {
		if _, err := tx.CreateOperationSecret(ctx, operationID, domain.SecretDirectionOutput,
			purpose, password, expiresAt); err != nil {
			return err
		}
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO guest_credentials (
		source_operation_id, server_id, owner_id, purpose, binding_generation,
		username, state, created_at, expires_at
	) VALUES (?, ?, ?, ?, ?, ?, 'pending', ?, ?)`, operationID, serverID, ownerID, purpose,
		generation, username, databaseTime(createdAt), expiry); err != nil {
		return dbError(err)
	}
	return nil
}

func (tx *PlatformTx) currentServerOwner(ctx context.Context, serverID domain.ServerID) (domain.UserID, error) {
	var ownerID domain.UserID
	if err := tx.rw.QueryRowContext(ctx, `SELECT owner_id FROM server_assignments
		WHERE server_id = ? AND effective_from <= ?
		  AND (effective_until IS NULL OR effective_until > ?)`, serverID,
		databaseTime(tx.now), databaseTime(tx.now)).Scan(&ownerID); err != nil {
		if errorsIsNoRows(err) {
			return "", fmt.Errorf("%w: Server has no current Owner", ErrConflict)
		}
		return "", err
	}
	return ownerID, nil
}

func guestCredentialPassword() ([]byte, error) {
	random := make([]byte, 18)
	if _, err := rand.Read(random); err != nil {
		return nil, fmt.Errorf("generate initial guest credential: %w", err)
	}
	password := append([]byte(base64.RawURLEncoding.EncodeToString(random)), []byte("Aa1!")...)
	clear(random)
	return password, nil
}

// CurrentServerCredential returns metadata for the latest retained password
// still belonging to the current Owner and backend generation.
func (s *Platform) CurrentServerCredential(ctx context.Context, serverID domain.ServerID,
	generation uint64, ownerID domain.UserID, at time.Time) (domain.ServerCredential, error) {
	return currentServerCredential(ctx, s.db, serverID, generation, ownerID, "", at)
}

// RevealServerCredential rereads the initial password within the current Owner and Binding.
func (tx *PlatformTx) RevealServerCredential(ctx context.Context, serverID domain.ServerID,
	generation uint64, ownerID domain.UserID, sourceID domain.OperationID) (domain.ServerCredential, []byte, error) {
	credential, err := currentServerCredential(ctx, tx.rw, serverID, generation, ownerID, sourceID, tx.now)
	if err != nil {
		return domain.ServerCredential{}, nil, err
	}
	secret, err := readOperationSecret(ctx, tx.rw, credential.SourceOperationID,
		domain.SecretDirectionOutput, credential.Purpose)
	if err != nil {
		return domain.ServerCredential{}, nil, err
	}
	if secret.Retention != domain.OperationSecretUntilReplaced || secret.State != domain.OperationSecretStateCreated {
		return domain.ServerCredential{}, nil, ErrSecretExpired
	}
	plaintext, err := tx.keyring.Open(credentialvault.Envelope{
		CipherVersion: secret.CipherVersion,
		KeyVersion:    secret.KeyVersion,
		Ciphertext:    secret.Ciphertext,
	}, "operation-secret", operationSecretAAD(secret))
	if err != nil {
		return domain.ServerCredential{}, nil, err
	}
	return credential, plaintext, nil
}

// RevealServerCredential rechecks the current credential identity and records
// a secret-free audit event in the same transaction as decryption.
func (s *Platform) RevealServerCredential(ctx context.Context, serverID domain.ServerID,
	generation uint64, ownerID domain.UserID, sourceID domain.OperationID,
	actor domain.PrincipalRef, requestID string) (domain.ServerCredential, []byte, error) {
	if requestID == "" || len(requestID) > 128 {
		return domain.ServerCredential{}, nil, fmt.Errorf("%w: credential reveal request ID is invalid", ErrInvalid)
	}
	var result domain.ServerCredential
	var plaintext []byte
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		result, plaintext, err = tx.RevealServerCredential(ctx, serverID, generation, ownerID, sourceID)
		if err != nil {
			return err
		}
		after, _ := json.Marshal(map[string]any{
			"purpose": result.Purpose, "username": result.Username, "state": "revealed",
		})
		_, err = tx.AppendAudit(ctx, AuditCreate{
			RequestID: requestID, Actor: actor, Action: "server.credential.revealed",
			Resource:    domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(serverID)},
			OperationID: result.SourceOperationID, BindingGeneration: generation,
			After: after, Result: domain.AuditSucceeded,
		})
		return err
	})
	if err != nil {
		clear(plaintext)
		return domain.ServerCredential{}, nil, err
	}
	return result, plaintext, nil
}

func currentServerCredential(ctx context.Context, queryer sqlQueryer, serverID domain.ServerID,
	generation uint64, ownerID domain.UserID, sourceID domain.OperationID, at time.Time) (domain.ServerCredential, error) {
	if serverID == "" || generation == 0 || ownerID == "" || at.IsZero() {
		return domain.ServerCredential{}, fmt.Errorf("%w: current Server credential identity is incomplete", ErrInvalid)
	}
	query := `SELECT credential.source_operation_id, credential.server_id, credential.owner_id,
		credential.purpose, credential.binding_generation, credential.username,
		credential.created_at, credential.applied_at
		FROM guest_credentials credential
		JOIN operation_secrets secret ON secret.operation_id = credential.source_operation_id
		  AND secret.direction = 'output' AND secret.purpose = credential.purpose
		JOIN server_bindings binding ON binding.server_id = credential.server_id
		  AND binding.generation = credential.binding_generation AND binding.unbound_at IS NULL
		WHERE credential.server_id = ? AND credential.binding_generation = ?
		  AND credential.owner_id = ? AND credential.state = 'applied' AND credential.purpose = 'initial_credential'
		  AND secret.retention = 'until_replaced' AND secret.state = 'created'
		  AND EXISTS (SELECT 1 FROM server_assignments assignment
		    WHERE assignment.server_id = credential.server_id AND assignment.owner_id = credential.owner_id
		      AND assignment.effective_from <= ?
		      AND (assignment.effective_until IS NULL OR assignment.effective_until > ?))`
	args := []any{serverID, generation, ownerID, databaseTime(at), databaseTime(at)}
	if sourceID != "" {
		query += ` AND credential.source_operation_id = ?`
		args = append(args, sourceID)
	}
	query += ` ORDER BY credential.applied_at DESC, credential.created_at DESC,
		credential.source_operation_id DESC LIMIT 1`
	var result domain.ServerCredential
	var createdAt, appliedAt time.Time
	if err := queryer.QueryRowContext(ctx, query, args...).Scan(
		&result.SourceOperationID, &result.ServerID, &result.OwnerID, &result.Purpose,
		&result.BindingGeneration, &result.Username, &createdAt, &appliedAt,
	); err != nil {
		if errorsIsNoRows(err) {
			return domain.ServerCredential{}, ErrNotFound
		}
		return domain.ServerCredential{}, err
	}
	var err error
	result.CreatedAt, err = readTime(createdAt)
	if err != nil {
		return domain.ServerCredential{}, err
	}
	result.AppliedAt, err = readTime(appliedAt)
	return result, err
}

// pruneServerCredentials erases retained passwords that no longer belong to
// the current Binding generation or Owner.
func (s *Platform) pruneServerCredentials(ctx context.Context) error {
	const limit = 100
	return s.Write(ctx, func(tx *PlatformTx) error {
		rows, err := tx.rw.QueryContext(ctx, `SELECT credential.source_operation_id, credential.purpose
			FROM guest_credentials credential
			JOIN operation_secrets secret ON secret.operation_id = credential.source_operation_id
			  AND secret.direction = 'output' AND secret.purpose = credential.purpose
			WHERE credential.state = 'applied' AND secret.state = 'created'
			  AND secret.retention = 'until_replaced'
			  AND (NOT EXISTS (SELECT 1 FROM server_bindings binding
			      WHERE binding.server_id = credential.server_id
			        AND binding.generation = credential.binding_generation AND binding.unbound_at IS NULL)
			    OR NOT EXISTS (SELECT 1 FROM server_assignments assignment
			      WHERE assignment.server_id = credential.server_id AND assignment.owner_id = credential.owner_id
			        AND assignment.effective_from <= ?
			        AND (assignment.effective_until IS NULL OR assignment.effective_until > ?)))
			ORDER BY credential.applied_at, credential.source_operation_id LIMIT ?`,
			databaseTime(tx.now), databaseTime(tx.now), limit)
		if err != nil {
			return err
		}
		type candidate struct {
			id      domain.OperationID
			purpose domain.OperationSecretPurpose
		}
		candidates := make([]candidate, 0, limit)
		for rows.Next() {
			var item candidate
			if err := rows.Scan(&item.id, &item.purpose); err != nil {
				_ = rows.Close()
				return err
			}
			candidates = append(candidates, item)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, item := range candidates {
			if err := tx.supersedeGuestCredential(ctx, item.id, item.purpose); err != nil {
				return err
			}
		}
		return nil
	})
}

func (tx *PlatformTx) supersedeGuestCredential(ctx context.Context, sourceID domain.OperationID,
	purpose domain.OperationSecretPurpose) error {
	if err := tx.expireOutputOperationSecret(ctx, sourceID, purpose); err != nil {
		return err
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE guest_credentials SET state = 'superseded'
		WHERE source_operation_id = ? AND purpose = ? AND state = 'applied'`, sourceID, purpose)
	if err != nil {
		return dbError(err)
	}
	return requireChanged(result)
}

func (tx *PlatformTx) supersedeServerCredentials(ctx context.Context, serverID domain.ServerID,
	generation uint64, except domain.OperationID) error {
	pendingRows, err := tx.rw.QueryContext(ctx, `SELECT source_operation_id, purpose
		FROM guest_credentials
		WHERE server_id = ? AND binding_generation = ? AND state IN ('pending', 'uncertain')
		  AND source_operation_id <> ?
		ORDER BY created_at, source_operation_id`, serverID, generation, except)
	if err != nil {
		return err
	}
	type candidate struct {
		id      domain.OperationID
		purpose domain.OperationSecretPurpose
	}
	var pending []candidate
	for pendingRows.Next() {
		var item candidate
		if err := pendingRows.Scan(&item.id, &item.purpose); err != nil {
			_ = pendingRows.Close()
			return err
		}
		pending = append(pending, item)
	}
	if err := pendingRows.Err(); err != nil {
		_ = pendingRows.Close()
		return err
	}
	if err := pendingRows.Close(); err != nil {
		return err
	}
	for _, item := range pending {
		if err := tx.finishGuestCredential(ctx, item.id, "expired"); err != nil {
			return err
		}
	}

	rows, err := tx.rw.QueryContext(ctx, `SELECT credential.source_operation_id, credential.purpose
		FROM guest_credentials credential
		JOIN operation_secrets secret ON secret.operation_id = credential.source_operation_id
		  AND secret.direction = 'output' AND secret.purpose = credential.purpose
		WHERE credential.server_id = ? AND credential.binding_generation = ? AND credential.state = 'applied'
		  AND credential.purpose = 'initial_credential'
		  AND secret.retention = 'until_replaced' AND secret.state = 'created'
		  AND credential.source_operation_id <> ?
		ORDER BY credential.applied_at, credential.source_operation_id`, serverID, generation, except)
	if err != nil {
		return err
	}
	var candidates []candidate
	for rows.Next() {
		var item candidate
		if err := rows.Scan(&item.id, &item.purpose); err != nil {
			_ = rows.Close()
			return err
		}
		candidates = append(candidates, item)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, item := range candidates {
		if err := tx.supersedeGuestCredential(ctx, item.id, item.purpose); err != nil {
			return err
		}
	}
	return nil
}

func (tx *PlatformTx) supersedePasswordResetCredential(ctx context.Context, operation domain.Operation) error {
	serverID, err := singleServerResource(operation.Resources)
	if err != nil {
		return err
	}
	return tx.supersedeServerCredentials(ctx, serverID, operation.BindingGeneration, operation.ID)
}

func (tx *PlatformTx) deliverGuestCredential(ctx context.Context,
	operationID domain.OperationID) error {
	var credentialState string
	var secretID string
	var secretState domain.OperationSecretState
	if err := tx.rw.QueryRowContext(ctx, `SELECT credential.state, secret.id, secret.state
		FROM guest_credentials credential
		JOIN operation_secrets secret ON secret.operation_id = credential.source_operation_id
		  AND secret.direction = 'input' AND secret.purpose = credential.purpose
		WHERE credential.source_operation_id = ?`, operationID).Scan(
		&credentialState, &secretID, &secretState,
	); err != nil {
		if errorsIsNoRows(err) {
			return nil
		}
		return err
	}
	if credentialState != "pending" && credentialState != "uncertain" {
		return nil
	}
	switch secretState {
	case domain.OperationSecretStateCreated:
		return tx.MarkOperationSecretDelivered(ctx, secretID)
	case domain.OperationSecretStateDelivered, domain.OperationSecretStateExpired:
		return nil
	default:
		return fmt.Errorf("%w: Guest credential input is not deliverable", ErrConflict)
	}
}

func (tx *PlatformTx) completeGuestCredential(ctx context.Context,
	operation domain.Operation) error {
	var serverID domain.ServerID
	var purpose domain.OperationSecretPurpose
	var state string
	if err := tx.rw.QueryRowContext(ctx, `SELECT server_id, purpose, state
		FROM guest_credentials WHERE source_operation_id = ?`, operation.ID).Scan(
		&serverID, &purpose, &state,
	); err != nil {
		if errorsIsNoRows(err) {
			return nil
		}
		return err
	}
	if state == "applied" {
		return nil
	}
	if state != "pending" && state != "uncertain" {
		return fmt.Errorf("%w: Guest credential cannot complete from state %s", ErrConflict, state)
	}
	if err := tx.applyInputOperationSecret(ctx, operation, purpose); err != nil {
		return err
	}
	if purpose == domain.OperationSecretInitialCredential {
		if err := tx.supersedeServerCredentials(ctx, serverID,
			operation.BindingGeneration, operation.ID); err != nil {
			return err
		}
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE guest_credentials SET
		state = 'applied', applied_at = ?
		WHERE source_operation_id = ? AND state IN ('pending', 'uncertain')`,
		databaseTime(tx.now), operation.ID)
	if err != nil {
		return dbError(err)
	}
	return requireChanged(result)
}

func (tx *PlatformTx) finishGuestCredential(ctx context.Context,
	sourceID domain.OperationID, outcome string) error {
	if outcome != "failed" && outcome != "uncertain" && outcome != "expired" {
		return fmt.Errorf("%w: Guest credential outcome is invalid", ErrInvalid)
	}
	var serverID domain.ServerID
	var purpose domain.OperationSecretPurpose
	var state string
	if err := tx.rw.QueryRowContext(ctx, `SELECT server_id, purpose, state
		FROM guest_credentials WHERE source_operation_id = ?`, sourceID).Scan(
		&serverID, &purpose, &state,
	); err != nil {
		if errorsIsNoRows(err) {
			return nil
		}
		return err
	}
	if state == outcome {
		return nil
	}
	if state != "pending" && state != "uncertain" {
		return fmt.Errorf("%w: Guest credential cannot finish from state %s", ErrConflict, state)
	}
	source, err := tx.GetOperation(ctx, sourceID)
	if err != nil {
		return err
	}
	if outcome == "uncertain" {
		result, err := tx.rw.ExecContext(ctx, `UPDATE guest_credentials SET state = 'uncertain'
			WHERE source_operation_id = ? AND state = 'pending'`, sourceID)
		if err != nil {
			return dbError(err)
		}
		return requireChanged(result)
	}
	if err := tx.discardInputOperationSecret(ctx, source, purpose); err != nil {
		return err
	}
	if err := tx.expireOutputOperationSecret(ctx, sourceID, purpose); err != nil {
		return err
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE guest_credentials SET state = ?
		WHERE source_operation_id = ? AND state IN ('pending', 'uncertain')`, outcome, sourceID)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return err
	}
	after, _ := json.Marshal(map[string]string{"state": outcome})
	_, err = tx.appendAudit(ctx, AuditCreate{
		RequestID: "guest-credential:" + string(sourceID), Actor: source.Actor,
		Action:      "server.guest_credential." + string(purpose) + "." + outcome,
		Resource:    domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(serverID)},
		OperationID: sourceID, BindingGeneration: source.BindingGeneration,
		After: after, Result: domain.AuditSucceeded,
	})
	return err
}

func (tx *PlatformTx) expirePendingGuestCredential(ctx context.Context,
	sourceID domain.OperationID) error {
	return tx.finishGuestCredential(ctx, sourceID, "expired")
}
