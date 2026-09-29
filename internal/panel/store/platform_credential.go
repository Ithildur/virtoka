package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/Ithildur/virtoka/internal/credential"
	"github.com/Ithildur/virtoka/internal/domain"
)

type credentialRotation struct {
	ID            string
	FromVersion   uint32
	TargetVersion uint32
	Phase         string
	RequestID     string
	Actor         domain.PrincipalRef
}

type encryptedRecord struct {
	table    string
	id       string
	domain   string
	aad      []string
	envelope credential.Envelope
}

// RotateCredentialKey stages a durable key before a single PostgreSQL transaction
// rewrites every live secret. The old key remains archived in the keyring so a
// matching database backup can still be restored.
func (s *Platform) RotateCredentialKey(ctx context.Context, keyringPath string,
	actor domain.AuthPrincipal, requestID, idempotencyKey string) (uint32, error) {
	if keyringPath == "" || requestID == "" || idempotencyKey == "" || len(idempotencyKey) > 128 ||
		(actor.Kind != domain.PrincipalKindUser && actor.Kind != domain.PrincipalKindAPIToken) ||
		(actor.Role != domain.RoleAdministrator && actor.Role != domain.RoleOperator) {
		return 0, fmt.Errorf("%w: credential key rotation identity is invalid", ErrInvalid)
	}
	if err := s.acquireWrite(ctx); err != nil {
		return 0, err
	}
	defer s.releaseWrite()
	prior, found, err := s.credentialRotationByCommand(ctx, actor, idempotencyKey)
	if err != nil {
		return 0, err
	}
	if found {
		if prior.Phase != "activated" {
			if err := s.resumeCredentialRotationLocked(ctx, keyringPath, prior); err != nil {
				return 0, err
			}
		}
		return prior.TargetVersion, nil
	}

	pending, found, err := s.pendingCredentialRotation(ctx)
	if err != nil {
		return 0, err
	}
	if found {
		return 0, fmt.Errorf("%w: credential key rotation %s is already pending", ErrConflict, pending.ID)
	}
	status, err := s.PlatformStatus(ctx)
	if err != nil {
		return 0, err
	}
	if status.Mode != "ready" || status.CredentialKeyVersion != s.keyring.ActiveVersion() {
		return 0, fmt.Errorf("%w: platform is not ready for credential key rotation", ErrConflict)
	}
	target, err := s.keyring.Stage()
	if err != nil {
		return 0, err
	}
	if err := s.keyring.Save(keyringPath); err != nil {
		return 0, err
	}
	rotation, err := s.beginCredentialRotation(ctx, status.CredentialKeyVersion, target, actor, requestID, idempotencyKey)
	if err != nil {
		return 0, err
	}
	if err := s.resumeCredentialRotationLocked(ctx, keyringPath, rotation); err != nil {
		return 0, err
	}
	return target, nil
}

// ResumeCredentialKeyRotation completes an interrupted maintenance rotation.
// It is safe to call at every startup before reconciliation.
func (s *Platform) ResumeCredentialKeyRotation(ctx context.Context, keyringPath string) error {
	if keyringPath == "" {
		return fmt.Errorf("%w: credential keyring path is required", ErrInvalid)
	}
	if err := s.acquireWrite(ctx); err != nil {
		return err
	}
	defer s.releaseWrite()
	rotation, found, err := s.pendingCredentialRotation(ctx)
	if err != nil || !found {
		return err
	}
	return s.resumeCredentialRotationLocked(ctx, keyringPath, rotation)
}

func (s *Platform) beginCredentialRotation(ctx context.Context, from, target uint32,
	actor domain.AuthPrincipal, requestID, idempotencyKey string) (credentialRotation, error) {
	tx, err := s.db.begin(ctx)
	if err != nil {
		return credentialRotation{}, err
	}
	defer rollback(tx)
	var mode string
	var databaseVersion uint32
	if err := tx.QueryRowContext(ctx, `SELECT mode, credential_key_version FROM platform_state
		WHERE singleton = 1`).Scan(&mode, &databaseVersion); err != nil {
		return credentialRotation{}, err
	}
	if mode != "ready" || databaseVersion != from || from == target || !s.keyring.HasVersion(target) {
		return credentialRotation{}, fmt.Errorf("%w: credential key rotation precondition changed", ErrConflict)
	}
	id, err := newID("credential-rotation")
	if err != nil {
		return credentialRotation{}, err
	}
	now := databaseTime(time.Now().UTC())
	if _, err := tx.ExecContext(ctx, `INSERT INTO credential_key_rotations (
		id, from_version, target_version, phase, outcome, previous_mode,
		request_id, actor_kind, actor_id, actor_role, idempotency_key, started_at, updated_at
	) VALUES (?, ?, ?, 'staged', 'pending', 'ready', ?, ?, ?, ?, ?, ?, ?)`,
		id, from, target, requestID, actor.Kind, actor.ID, actor.Role, idempotencyKey, now, now); err != nil {
		return credentialRotation{}, dbError(err)
	}
	result, err := tx.ExecContext(ctx, `UPDATE platform_state SET mode = 'maintenance', updated_at = ?
		WHERE singleton = 1 AND mode = 'ready' AND credential_key_version = ?`, now, from)
	if err != nil {
		return credentialRotation{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return credentialRotation{}, fmt.Errorf("%w: platform mode changed", ErrConflict)
	}
	if err := tx.Commit(); err != nil {
		return credentialRotation{}, err
	}
	return credentialRotation{ID: id, FromVersion: from, TargetVersion: target, Phase: "staged",
		RequestID: requestID, Actor: domain.PrincipalRef{Kind: actor.Kind, ID: actor.ID, Role: actor.Role}}, nil
}

func (s *Platform) resumeCredentialRotationLocked(ctx context.Context, keyringPath string,
	rotation credentialRotation) error {
	if !s.keyring.HasVersion(rotation.FromVersion) || !s.keyring.HasVersion(rotation.TargetVersion) {
		return fmt.Errorf("%w: credential key rotation requires key versions %d and %d",
			ErrInvalid, rotation.FromVersion, rotation.TargetVersion)
	}
	if rotation.Phase == "staged" {
		if err := s.reencryptCredentialDatabase(ctx, rotation); err != nil {
			return err
		}
		rotation.Phase = "database_reencrypted"
	}
	if rotation.Phase != "database_reencrypted" && rotation.Phase != "activated" {
		return fmt.Errorf("%w: credential key rotation phase is invalid", ErrInvalid)
	}
	if err := s.keyring.Activate(rotation.TargetVersion); err != nil {
		return err
	}
	if err := s.keyring.Save(keyringPath); err != nil {
		return err
	}
	return s.completeCredentialRotation(ctx, rotation)
}

func (s *Platform) reencryptCredentialDatabase(ctx context.Context, rotation credentialRotation) error {
	tx, err := s.db.begin(ctx)
	if err != nil {
		return err
	}
	defer rollback(tx)
	records, err := loadEncryptedRecords(ctx, tx)
	if err != nil {
		return err
	}
	for _, record := range records {
		plaintext, err := s.keyring.Open(record.envelope, record.domain, record.aad)
		if err != nil {
			return fmt.Errorf("open %s %s during credential rotation: %w", record.table, record.id, err)
		}
		resealed, sealErr := s.keyring.SealWithVersion(rotation.TargetVersion, record.domain, record.aad, plaintext)
		verified, verifyErr := s.keyring.Open(resealed, record.domain, record.aad)
		valid := sealErr == nil && verifyErr == nil && bytes.Equal(verified, plaintext)
		clear(plaintext)
		clear(verified)
		if !valid {
			return fmt.Errorf("verify %s %s during credential rotation", record.table, record.id)
		}
		result, err := updateEncryptedRecord(ctx, tx, record, resealed)
		if err != nil {
			return err
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: %s %s changed during credential rotation", ErrConflict, record.table, record.id)
		}
	}
	var stale int
	if err := tx.QueryRowContext(ctx, `SELECT
		(SELECT COUNT(*) FROM host_identities WHERE octet_length(private_key_ciphertext) > 0 AND key_version <> ?) +
		(SELECT COUNT(*) FROM mfa_credentials WHERE key_version <> ?) +
		(SELECT COUNT(*) FROM mfa_enrollment_challenges WHERE key_version <> ?) +
		(SELECT COUNT(*) FROM operation_secrets WHERE octet_length(ciphertext) > 0 AND key_version <> ?) +
		(SELECT COUNT(*) FROM image_revision_sources WHERE key_version <> ?) +
		(SELECT COUNT(*) FROM object_endpoint_revisions WHERE octet_length(credential_ciphertext) > 0 AND key_version <> ?) +
		(SELECT COUNT(*) FROM backup_repository_revisions WHERE octet_length(credential_ciphertext) > 0 AND key_version <> ?) +
		(SELECT COUNT(*) FROM reverse_dns_providers WHERE key_version <> ?) +
		(SELECT COUNT(*) FROM webhook_endpoints WHERE key_version <> ?) +
		(SELECT COUNT(*) FROM mail_settings WHERE password_ciphertext IS NOT NULL AND key_version <> ?) +
		(SELECT COUNT(*) FROM native_provider_artifacts WHERE key_version <> ?) +
		(SELECT COUNT(*) FROM native_recovery_bundles WHERE key_version <> ?)`, rotation.TargetVersion,
		rotation.TargetVersion, rotation.TargetVersion, rotation.TargetVersion, rotation.TargetVersion,
		rotation.TargetVersion,
		rotation.TargetVersion, rotation.TargetVersion, rotation.TargetVersion,
		rotation.TargetVersion, rotation.TargetVersion, rotation.TargetVersion).Scan(&stale); err != nil {
		return err
	}
	if stale != 0 {
		return fmt.Errorf("%w: %d credential records were not re-encrypted", ErrConflict, stale)
	}
	now := databaseTime(time.Now().UTC())
	result, err := tx.ExecContext(ctx, `UPDATE credential_key_rotations
		SET phase = 'database_reencrypted', updated_at = ?
		WHERE id = ? AND phase = 'staged' AND outcome = 'pending'`, now, rotation.ID)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: credential key rotation journal changed", ErrConflict)
	}
	result, err = tx.ExecContext(ctx, `UPDATE platform_state SET credential_key_version = ?, updated_at = ?
		WHERE singleton = 1 AND mode = 'maintenance' AND credential_key_version = ?`,
		rotation.TargetVersion, now, rotation.FromVersion)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: credential key version changed", ErrConflict)
	}
	return tx.Commit()
}

func (s *Platform) completeCredentialRotation(ctx context.Context, rotation credentialRotation) error {
	tx, err := s.db.begin(ctx)
	if err != nil {
		return err
	}
	defer rollback(tx)
	now := time.Now().UTC()
	result, err := tx.ExecContext(ctx, `UPDATE credential_key_rotations SET
		phase = 'activated', outcome = 'completed', updated_at = ?, finished_at = ?
		WHERE id = ? AND phase IN ('database_reencrypted', 'activated') AND outcome = 'pending'`,
		databaseTime(now), databaseTime(now), rotation.ID)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: credential key rotation journal changed", ErrConflict)
	}
	result, err = tx.ExecContext(ctx, `UPDATE platform_state SET mode = 'ready', updated_at = ?
		WHERE singleton = 1 AND mode = 'maintenance' AND credential_key_version = ?`,
		databaseTime(now), rotation.TargetVersion)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: platform credential state changed", ErrConflict)
	}
	auditTx := &PlatformTx{rw: tx, keyring: s.keyring, now: now}
	before, _ := json.Marshal(map[string]uint32{"key_version": rotation.FromVersion})
	after, _ := json.Marshal(map[string]uint32{"key_version": rotation.TargetVersion})
	if _, err := auditTx.AppendAudit(ctx, AuditCreate{
		RequestID: rotation.RequestID, Actor: rotation.Actor, Action: "credential.key.rotate",
		Resource: domain.ResourceRef{Kind: domain.ResourceKindAuthentication, ID: "credential-keyring"},
		Before:   before, After: after, Result: domain.AuditSucceeded,
	}); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Platform) pendingCredentialRotation(ctx context.Context) (credentialRotation, bool, error) {
	var rotation credentialRotation
	err := s.db.QueryRowContext(ctx, `SELECT id, from_version, target_version, phase,
		request_id, actor_kind, actor_id, actor_role FROM credential_key_rotations
		WHERE outcome = 'pending'`).Scan(&rotation.ID, &rotation.FromVersion, &rotation.TargetVersion,
		&rotation.Phase, &rotation.RequestID, &rotation.Actor.Kind, &rotation.Actor.ID, &rotation.Actor.Role)
	if errors.Is(err, sql.ErrNoRows) {
		return credentialRotation{}, false, nil
	}
	return rotation, err == nil, err
}

func (s *Platform) credentialRotationByCommand(ctx context.Context, actor domain.AuthPrincipal,
	idempotencyKey string) (credentialRotation, bool, error) {
	var rotation credentialRotation
	err := s.db.QueryRowContext(ctx, `SELECT id, from_version, target_version, phase,
		request_id, actor_kind, actor_id, actor_role FROM credential_key_rotations
		WHERE actor_kind = ? AND actor_id = ? AND idempotency_key = ?`, actor.Kind, actor.ID, idempotencyKey).Scan(
		&rotation.ID, &rotation.FromVersion, &rotation.TargetVersion, &rotation.Phase,
		&rotation.RequestID, &rotation.Actor.Kind, &rotation.Actor.ID, &rotation.Actor.Role)
	if errors.Is(err, sql.ErrNoRows) {
		return credentialRotation{}, false, nil
	}
	return rotation, err == nil, err
}

func loadEncryptedRecords(ctx context.Context, tx sqlReadWriter) ([]encryptedRecord, error) {
	var records []encryptedRecord
	rows, err := tx.QueryContext(ctx, `SELECT id, host_id, generation, cipher_version,
		key_version, private_key_ciphertext FROM host_identities WHERE octet_length(private_key_ciphertext) > 0`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var record encryptedRecord
		var hostID int64
		var generation uint64
		record.table, record.domain = "host_identities", "host-ssh-identity"
		if err := rows.Scan(&record.id, &hostID, &generation, &record.envelope.CipherVersion,
			&record.envelope.KeyVersion, &record.envelope.Ciphertext); err != nil {
			_ = rows.Close()
			return nil, err
		}
		record.aad = []string{strconv.FormatInt(hostID, 10), record.id, strconv.FormatUint(generation, 10)}
		records = append(records, record)
	}
	if err := closeCredentialRows(rows); err != nil {
		return nil, err
	}

	type querySpec struct{ table, query, encryptionDomain string }
	for _, spec := range []querySpec{
		{"mfa_credentials", `SELECT id, principal_kind, principal_id, cipher_version, key_version, seed_ciphertext FROM mfa_credentials`, "totp-seed"},
		{"mfa_enrollment_challenges", `SELECT id, principal_kind, principal_id, cipher_version, key_version, seed_ciphertext FROM mfa_enrollment_challenges`, "mfa-enrollment-seed"},
	} {
		rows, err = tx.QueryContext(ctx, spec.query)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var record encryptedRecord
			var kind, principalID string
			record.table, record.domain = spec.table, spec.encryptionDomain
			if err := rows.Scan(&record.id, &kind, &principalID, &record.envelope.CipherVersion,
				&record.envelope.KeyVersion, &record.envelope.Ciphertext); err != nil {
				_ = rows.Close()
				return nil, err
			}
			record.aad = []string{kind, principalID, record.id}
			records = append(records, record)
		}
		if err := closeCredentialRows(rows); err != nil {
			return nil, err
		}
	}

	rows, err = tx.QueryContext(ctx, `SELECT id, operation_id, direction, purpose,
		expires_at, cipher_version, key_version, ciphertext FROM operation_secrets WHERE octet_length(ciphertext) > 0`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var record encryptedRecord
		var operationID, direction, purpose string
		var expiresAt sql.NullTime
		record.table, record.domain = "operation_secrets", "operation-secret"
		if err := rows.Scan(&record.id, &operationID, &direction, &purpose, &expiresAt,
			&record.envelope.CipherVersion, &record.envelope.KeyVersion, &record.envelope.Ciphertext); err != nil {
			_ = rows.Close()
			return nil, err
		}
		record.aad = []string{record.id, operationID, direction, purpose, canonicalTime(expiresAt.Time)}
		records = append(records, record)
	}
	if err := closeCredentialRows(rows); err != nil {
		return nil, err
	}

	rows, err = tx.QueryContext(ctx, `SELECT revision_id, cipher_version, key_version,
		source_url_ciphertext FROM image_revision_sources`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var record encryptedRecord
		record.table, record.domain = "image_revision_sources", imageRevisionSourceEncryptionDomain
		if err := rows.Scan(&record.id, &record.envelope.CipherVersion,
			&record.envelope.KeyVersion, &record.envelope.Ciphertext); err != nil {
			_ = rows.Close()
			return nil, err
		}
		record.aad = []string{record.id}
		records = append(records, record)
	}
	if err := closeCredentialRows(rows); err != nil {
		return nil, err
	}

	rows, err = tx.QueryContext(ctx, `SELECT id, endpoint_id, revision_number, driver,
		cipher_version, key_version, credential_ciphertext
		FROM object_endpoint_revisions WHERE octet_length(credential_ciphertext) > 0`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var record encryptedRecord
		var endpointID, driver string
		var number uint64
		record.table, record.domain = "object_endpoint_revisions", objectEndpointCredentialDomain
		if err := rows.Scan(&record.id, &endpointID, &number, &driver,
			&record.envelope.CipherVersion, &record.envelope.KeyVersion,
			&record.envelope.Ciphertext); err != nil {
			_ = rows.Close()
			return nil, err
		}
		record.aad = objectEndpointCredentialAAD(endpointID, record.id,
			domain.ObjectEndpointDriver(driver), number)
		records = append(records, record)
	}
	if err := closeCredentialRows(rows); err != nil {
		return nil, err
	}

	rows, err = tx.QueryContext(ctx, `SELECT id, repository_id, revision_number, driver,
		cipher_version, key_version, credential_ciphertext
		FROM backup_repository_revisions WHERE octet_length(credential_ciphertext) > 0`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var record encryptedRecord
		var repositoryID, driver string
		var number uint64
		record.table, record.domain = "backup_repository_revisions", backupRepositoryCredentialDomain
		if err := rows.Scan(&record.id, &repositoryID, &number, &driver, &record.envelope.CipherVersion,
			&record.envelope.KeyVersion, &record.envelope.Ciphertext); err != nil {
			_ = rows.Close()
			return nil, err
		}
		record.aad = backupRepositoryCredentialAAD(repositoryID, record.id,
			domain.BackupRepositoryDriver(driver), number)
		records = append(records, record)
	}
	if err := closeCredentialRows(rows); err != nil {
		return nil, err
	}

	rows, err = tx.QueryContext(ctx, `SELECT id, server, zone, key_name, algorithm,
		cipher_version, key_version, secret_ciphertext FROM reverse_dns_providers`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var record encryptedRecord
		var server, zone, keyName, algorithm string
		record.table, record.domain = "reverse_dns_providers", reverseDNSCredentialDomain
		if err := rows.Scan(&record.id, &server, &zone, &keyName, &algorithm,
			&record.envelope.CipherVersion, &record.envelope.KeyVersion,
			&record.envelope.Ciphertext); err != nil {
			_ = rows.Close()
			return nil, err
		}
		record.aad = []string{record.id, server, zone, keyName, algorithm}
		records = append(records, record)
	}
	if err := closeCredentialRows(rows); err != nil {
		return nil, err
	}

	rows, err = tx.QueryContext(ctx, `SELECT id, server_id, binding_generation,
		source_operation_id, configuration_digest, artifact_set_digest, kind, name,
		dependencies_json, media_type, format_version,
		digest, plaintext_size, cipher_version, key_version, ciphertext
		FROM native_provider_artifacts`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var record encryptedRecord
		var ref NativeProviderArtifactRef
		var dependencies string
		record.table, record.domain = "native_provider_artifacts", nativeProviderArtifactEncryptionDomain
		if err := rows.Scan(&ref.ID, &ref.ServerID, &ref.BindingGeneration,
			&ref.SourceOperationID, &ref.ConfigurationDigest, &ref.ArtifactSetDigest,
			&ref.Kind, &ref.Name, &dependencies, &ref.MediaType, &ref.FormatVersion,
			&ref.Digest, &ref.PlaintextSize, &record.envelope.CipherVersion,
			&record.envelope.KeyVersion, &record.envelope.Ciphertext); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if json.Unmarshal([]byte(dependencies), &ref.Dependencies) != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("stored Native Provider artifact dependencies are invalid")
		}
		record.id = ref.ID
		record.aad = nativeProviderArtifactAAD(ref)
		records = append(records, record)
	}
	if err := closeCredentialRows(rows); err != nil {
		return nil, err
	}

	rows, err = tx.QueryContext(ctx, `SELECT id, server_id, binding_generation,
		source_operation_id, source_config_revision_id, source_config_digest,
		source_provider_digest, artifact_set_digest, archive_digest, plaintext_size,
		cipher_version, key_version, ciphertext FROM native_recovery_bundles`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var record encryptedRecord
		var ref nativeRecoveryBundleRef
		record.table, record.domain = "native_recovery_bundles", nativeRecoveryBundleEncryptionDomain
		if err := rows.Scan(&ref.ID, &ref.ServerID, &ref.BindingGeneration,
			&ref.SourceOperationID, &ref.ConfigRevisionID, &ref.ConfigDigest,
			&ref.ProviderDigest, &ref.ArtifactSetDigest, &ref.ArchiveDigest,
			&ref.PlaintextSize, &record.envelope.CipherVersion,
			&record.envelope.KeyVersion, &record.envelope.Ciphertext); err != nil {
			_ = rows.Close()
			return nil, err
		}
		record.id = string(ref.ID)
		record.aad = nativeRecoveryBundleAAD(ref)
		records = append(records, record)
	}
	if err := closeCredentialRows(rows); err != nil {
		return nil, err
	}

	rows, err = tx.QueryContext(ctx, `SELECT id, cipher_version, key_version, secret_ciphertext FROM webhook_endpoints`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var record encryptedRecord
		record.table, record.domain = "webhook_endpoints", "webhook-secret"
		if err := rows.Scan(&record.id, &record.envelope.CipherVersion, &record.envelope.KeyVersion,
			&record.envelope.Ciphertext); err != nil {
			_ = rows.Close()
			return nil, err
		}
		record.aad = []string{record.id}
		records = append(records, record)
	}
	if err := closeCredentialRows(rows); err != nil {
		return nil, err
	}

	rows, err = tx.QueryContext(ctx, `SELECT cipher_version, key_version, password_ciphertext
		FROM mail_settings WHERE password_ciphertext IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		record := encryptedRecord{table: "mail_settings", id: "settings", domain: "mail-password",
			aad: []string{"settings"}}
		if err := rows.Scan(&record.envelope.CipherVersion, &record.envelope.KeyVersion,
			&record.envelope.Ciphertext); err != nil {
			_ = rows.Close()
			return nil, err
		}
		records = append(records, record)
	}
	return records, closeCredentialRows(rows)
}

func closeCredentialRows(rows *sql.Rows) error {
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	return rows.Close()
}

func updateEncryptedRecord(ctx context.Context, tx sqlReadWriter, record encryptedRecord,
	envelope credential.Envelope) (execResult, error) {
	var query string
	switch record.table {
	case "host_identities":
		query = `UPDATE host_identities SET private_key_ciphertext = ?, cipher_version = ?, key_version = ? WHERE id = ? AND key_version = ?`
	case "mfa_credentials", "mfa_enrollment_challenges":
		query = `UPDATE ` + record.table + ` SET seed_ciphertext = ?, cipher_version = ?, key_version = ? WHERE id = ? AND key_version = ?`
	case "operation_secrets":
		query = `UPDATE operation_secrets SET ciphertext = ?, cipher_version = ?, key_version = ? WHERE id = ? AND key_version = ?`
	case "image_revision_sources":
		query = `UPDATE image_revision_sources SET source_url_ciphertext = ?, cipher_version = ?, key_version = ? WHERE revision_id = ? AND key_version = ?`
	case "object_endpoint_revisions":
		query = `UPDATE object_endpoint_revisions SET credential_ciphertext = ?, cipher_version = ?, key_version = ? WHERE id = ? AND key_version = ?`
	case "backup_repository_revisions":
		query = `UPDATE backup_repository_revisions SET credential_ciphertext = ?, cipher_version = ?, key_version = ? WHERE id = ? AND key_version = ?`
	case "reverse_dns_providers":
		query = `UPDATE reverse_dns_providers SET secret_ciphertext = ?, cipher_version = ?, key_version = ? WHERE id = ? AND key_version = ?`
	case "webhook_endpoints":
		query = `UPDATE webhook_endpoints SET secret_ciphertext = ?, cipher_version = ?, key_version = ? WHERE id = ? AND key_version = ?`
	case "mail_settings":
		query = `UPDATE mail_settings SET password_ciphertext = ?, cipher_version = ?, key_version = ? WHERE singleton = 1 AND key_version = ?`
	case "native_provider_artifacts":
		query = `UPDATE native_provider_artifacts SET ciphertext = ?, cipher_version = ?, key_version = ? WHERE id = ? AND key_version = ?`
	case "native_recovery_bundles":
		query = `UPDATE native_recovery_bundles SET ciphertext = ?, cipher_version = ?, key_version = ? WHERE id = ? AND key_version = ?`
	default:
		return nil, fmt.Errorf("unknown credential table %q", record.table)
	}
	args := []any{envelope.Ciphertext, envelope.CipherVersion, envelope.KeyVersion, record.id, record.envelope.KeyVersion}
	if record.table == "mail_settings" {
		args = []any{envelope.Ciphertext, envelope.CipherVersion, envelope.KeyVersion, record.envelope.KeyVersion}
	}
	result, err := tx.ExecContext(ctx, query, args...)
	return result, dbError(err)
}
