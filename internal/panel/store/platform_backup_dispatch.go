package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

var errBackupChainUnavailable = fmt.Errorf("%w: incremental Backup chain is unavailable", ErrConflict)

// PrepareBackupCreateDispatch binds one creating Backup to the current
// Provider incarnation, repository and exact platform Volume set.
func (s *Platform) PrepareBackupCreateDispatch(ctx context.Context,
	operationID domain.OperationID) (OperationDispatch, error) {
	var dispatch OperationDispatch
	var rejected bool
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		dispatch, err = tx.prepareBackupCreateDispatch(ctx, operationID)
		if !errors.Is(err, errBackupChainUnavailable) {
			return err
		}
		// No dispatch exists: the known broken chain cannot reach Node. End
		// this reservation instead of keeping an impossible queued operation.
		rejected = true
		backup, err := tx.backupByOperation(ctx, operationID)
		if err != nil {
			return err
		}
		if err := tx.FailBackup(ctx, backup.ID); err != nil {
			return err
		}
		operation, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		if err := tx.discardInputOperationSecret(ctx, operation, domain.OperationSecretBackupRepository); err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		_, err = tx.FinishOperation(ctx, operationID, domain.OperationStateQueued, OperationFinish{
			State: domain.OperationStateFailed, Phase: "backup_rejected", ErrorCode: "backup_chain_unavailable",
		})
		return err
	})
	if err == nil && rejected {
		return OperationDispatch{}, errBackupChainUnavailable
	}
	return dispatch, err
}

func (tx *PlatformTx) prepareBackupCreateDispatch(ctx context.Context,
	operationID domain.OperationID) (OperationDispatch, error) {
	if dispatch, err := getOperationDispatch(ctx, tx.rw, operationID); err == nil {
		return dispatch, nil
	} else if !errors.Is(err, ErrNotFound) {
		return OperationDispatch{}, err
	}
	operation, err := tx.GetOperation(ctx, operationID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if operation.Type != domain.OperationTypeBackupCreate || operation.State != domain.OperationStateQueued {
		return OperationDispatch{}, fmt.Errorf("%w: queued Backup create Operation is required", ErrConflict)
	}
	serverID, err := singleServerResource(operation.Resources)
	if err != nil {
		return OperationDispatch{}, err
	}
	binding, err := tx.CurrentBinding(ctx, serverID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if binding.Generation != operation.BindingGeneration {
		return OperationDispatch{}, fmt.Errorf("%w: Backup Binding changed", ErrConflict)
	}
	host, err := tx.GetHost(ctx, binding.HostID)
	if err != nil {
		return OperationDispatch{}, err
	}
	provider, err := tx.GetProvider(ctx, binding.ProviderID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if host.ProviderID != binding.ProviderID || host.Profile.ProviderKind() != provider.Kind ||
		host.Lifecycle != domain.HostLifecycleEnrolled || host.Maintenance || host.InstallationID == "" ||
		provider.State != domain.ProviderStateActive ||
		!host.Capabilities.Has(domain.CapabilityBackupCreate) ||
		!provider.Capabilities.Has(domain.CapabilityBackupCreate) {
		return OperationDispatch{}, fmt.Errorf("%w: current Provider or Host cannot create Backups", ErrConflict)
	}
	backup, err := tx.backupByOperation(ctx, operation.ID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if backup.ServerID != serverID || backup.BindingGeneration != binding.Generation ||
		backup.State != domain.BackupStateCreating {
		return OperationDispatch{}, fmt.Errorf("%w: Backup reservation changed", ErrConflict)
	}
	var intent domain.CreateBackupIntent
	if err := json.Unmarshal(operation.Input, &intent); err != nil ||
		intent.RepositoryID != backup.RepositoryID || intent.DesiredConsistency != backup.Consistency ||
		intent.Execution.Validate() != nil || intent.ForcedFullHours > 24*365*10 {
		return OperationDispatch{}, fmt.Errorf("%w: stored Backup intent differs from its reservation", ErrConflict)
	}
	repository, err := tx.getBackupRepositoryRevision(ctx, backup.RepositoryRevisionID)
	if err != nil {
		return OperationDispatch{}, err
	}
	var lifecycle domain.ResourceLifecycle
	if err := tx.rw.QueryRowContext(ctx, `SELECT lifecycle FROM backup_repositories WHERE id = ?`,
		repository.RepositoryID).Scan(&lifecycle); err != nil {
		if errorsIsNoRows(err) {
			return OperationDispatch{}, fmt.Errorf("%w: Backup Repository is unavailable on the current Host", ErrConflict)
		}
		return OperationDispatch{}, err
	}
	// Admission requires an active repository. Accepted work remains pinned to
	// its revision when a newer placement is retired with another Host.
	if lifecycle != domain.ResourceLifecycleActive && lifecycle != domain.ResourceLifecycleRetired {
		return OperationDispatch{}, fmt.Errorf("%w: Backup Repository is unavailable on the current Host", ErrConflict)
	}
	if err := tx.requireBackupRepositoryHost(ctx, repository, binding.HostID); err != nil {
		return OperationDispatch{}, err
	}
	target, err := tx.backupRepositoryTarget(ctx, repository)
	if err != nil {
		return OperationDispatch{}, err
	}
	byServer, err := tx.backupVolumeTargets(ctx, host.Profile, map[domain.ServerID]domain.ServerBinding{serverID: binding})
	if err != nil {
		return OperationDispatch{}, err
	}
	volumes := byServer[serverID]
	if !sameBackupVolumeResult(volumes, backup.Volumes) {
		return OperationDispatch{}, fmt.Errorf("%w: current Backup Volume set differs from the reservation", ErrConflict)
	}
	request, err := tx.reservedBackupRequest(ctx, operation.ID, backup, binding, target, volumes, intent)
	if err != nil {
		return OperationDispatch{}, err
	}
	digest := request.Operation.InputDigest
	payload, err := json.Marshal(request)
	if err != nil || len(payload) > 3<<20 {
		return OperationDispatch{}, fmt.Errorf("encode Backup create dispatch")
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO operation_dispatches (
		operation_id, host_id, installation_id, protocol, method, payload_json,
		input_digest, state, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, 'prepared', ?)`, operation.ID, binding.HostID,
		host.InstallationID, nodeproto.ProtocolBusinessV1, nodeproto.MethodBackupCreate,
		string(payload), digest, databaseTime(tx.now))
	if err != nil {
		return OperationDispatch{}, dbError(err)
	}
	return getOperationDispatch(ctx, tx.rw, operation.ID)
}

func (tx *PlatformTx) reservedBackupRequest(ctx context.Context, operationID domain.OperationID,
	backup domain.Backup, binding domain.ServerBinding, repositoryTarget nodeproto.BackupRepositoryTarget,
	volumes []nodeproto.BackupVolumeTarget, intent domain.CreateBackupIntent) (nodeproto.BackupCreateRequest, error) {
	baseCheckpoint := ""
	if backup.BaseBackupID != "" {
		base, baseErr := tx.getBackup(ctx, backup.BaseBackupID)
		if baseErr != nil {
			return nodeproto.BackupCreateRequest{}, baseErr
		}
		if base.RepositoryRevisionID != backup.RepositoryRevisionID ||
			base.ServerID != backup.ServerID || base.BindingGeneration != backup.BindingGeneration ||
			base.Checkpoint == "" {
			return nodeproto.BackupCreateRequest{}, fmt.Errorf("%w: Backup base checkpoint is unavailable", ErrConflict)
		}
		if _, err := backupRestoreChain(ctx, tx.rw, base); err != nil {
			if errors.Is(err, ErrConflict) {
				return nodeproto.BackupCreateRequest{}, errBackupChainUnavailable
			}
			return nodeproto.BackupCreateRequest{}, err
		}
		baseCheckpoint = base.Checkpoint
	}
	var native *nodeproto.NativeBackupConfiguration
	if backup.NativeConfiguration != nil {
		revision, revisionErr := readNativeConfigRevision(ctx, tx.rw, backup.ServerID,
			backup.NativeConfiguration.RevisionID)
		if revisionErr != nil {
			return nodeproto.BackupCreateRequest{}, revisionErr
		}
		if revision.BindingGeneration != backup.BindingGeneration ||
			revision.Digest != backup.NativeConfiguration.Digest {
			return nodeproto.BackupCreateRequest{}, fmt.Errorf("%w: captured Native Backup configuration changed", ErrConflict)
		}
		artifactSetDigest := ""
		if revision.Config.Unknown != nil {
			artifactSetDigest = revision.Config.Unknown.ArtifactSetDigest
		}
		native = &nodeproto.NativeBackupConfiguration{
			RevisionID: revision.ID, Digest: revision.Digest,
			ProviderRevision:  backup.NativeConfiguration.ProviderRevision,
			ArtifactSetDigest: artifactSetDigest, Configuration: revision.Config,
		}
	}
	lineage := backupLineage{Method: backup.Method, BaseBackupID: backup.BaseBackupID, BaseCheckpoint: baseCheckpoint,
		ChainRootID: backup.ChainRootID, ChainDepth: backup.ChainDepth, Checkpoint: backup.Checkpoint}
	return backupCreateRequest(operationID, binding, backup.ID, lineage, backup.CreatedAt, repositoryTarget, volumes, native, intent)
}

func backupCreateRequest(operationID domain.OperationID, binding domain.ServerBinding, backupID domain.BackupID,
	lineage backupLineage, at time.Time, repositoryTarget nodeproto.BackupRepositoryTarget, volumes []nodeproto.BackupVolumeTarget,
	native *nodeproto.NativeBackupConfiguration, intent domain.CreateBackupIntent) (nodeproto.BackupCreateRequest, error) {
	request := nodeproto.BackupCreateRequest{
		Operation: nodeproto.OperationMeta{OperationID: operationID, BindingGeneration: binding.Generation},
		Target: nodeproto.ServerTarget{ServerID: binding.ServerID, IncarnationID: binding.IncarnationID,
			PVE: binding.PVE, Native: binding.Native},
		BackupID:            backupID,
		Method:              lineage.Method,
		BaseBackupID:        lineage.BaseBackupID,
		BaseCheckpoint:      lineage.BaseCheckpoint,
		ChainRootID:         lineage.ChainRootID,
		ChainDepth:          lineage.ChainDepth,
		Checkpoint:          lineage.Checkpoint,
		Repository:          repositoryTarget,
		DesiredConsistency:  intent.DesiredConsistency,
		ConsistencyFailure:  intent.ConsistencyFailure,
		Execution:           intent.Execution,
		Volumes:             volumes,
		NativeConfiguration: native,
	}
	if repositoryTarget.Driver == domain.BackupRepositoryPBS {
		request.BackupTimeUnix = at.Unix()
	}
	digest, err := nodeproto.BackupCreateInputDigest(request)
	if err != nil {
		return nodeproto.BackupCreateRequest{}, fmt.Errorf("%w: stored Backup intent cannot form a Node request", ErrInvalid)
	}
	request.Operation.InputDigest = digest
	return request, nil
}

// A mismatched volume invalidates the entire Server's set, never just one disk.
func (tx *PlatformTx) backupVolumeTargets(ctx context.Context, profile domain.NodeProfile,
	bindings map[domain.ServerID]domain.ServerBinding) (map[domain.ServerID][]nodeproto.BackupVolumeTarget, error) {
	if len(bindings) == 0 {
		return nil, nil
	}
	query := ""
	switch profile {
	case domain.NodeProfilePVE:
		query = `SELECT volume.server_id, volume.binding_generation, volume.id, volume.storage_pool_id, volume.role, volume.format,
			volume.size_bytes, volume.device_index, volume.backend_object_id,
			pool.backend_identity, pool.provider_id, pool.host_id, pool.shared
			FROM volumes volume JOIN storage_pools pool ON pool.id = volume.storage_pool_id
			WHERE volume.server_id = ANY(?)
			  AND volume.lifecycle = 'active' AND volume.role IN ('system', 'data')
			ORDER BY volume.server_id, volume.role, volume.id`
	case domain.NodeProfileNativeQEMU:
		query = `SELECT volume.server_id, volume.binding_generation, volume.id, volume.storage_location_id, volume.role, volume.format,
			volume.size_bytes, volume.device_index, volume.object_path,
			location.root_path, location.mount_identity, location.provider_id, location.host_id
			FROM volumes volume JOIN storage_locations location ON location.id = volume.storage_location_id
			WHERE volume.server_id = ANY(?)
			  AND volume.lifecycle = 'active' AND volume.role IN ('system', 'data', 'cloud_init')
			ORDER BY volume.server_id, CASE volume.role WHEN 'system' THEN 0 WHEN 'data' THEN 1 ELSE 2 END,
			  volume.device_index, volume.id`
	default:
		return nil, fmt.Errorf("%w: Host profile cannot create Backups", ErrConflict)
	}
	rows, err := tx.rw.QueryContext(ctx, query, textArray(slices.Collect(maps.Keys(bindings))))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	volumes := make(map[domain.ServerID][]nodeproto.BackupVolumeTarget, len(bindings))
	for rows.Next() {
		var serverID domain.ServerID
		var generation uint64
		var target nodeproto.BackupVolumeTarget
		var size databaseBytes
		var providerID domain.ProviderID
		var hostID domain.HostID
		if profile == domain.NodeProfilePVE {
			var poolID domain.StoragePoolID
			var poolHost *domain.HostID
			var shared bool
			if err := rows.Scan(&serverID, &generation, &target.VolumeID, &poolID, &target.Role, &target.Format,
				&size, &target.DeviceIndex, &target.ObjectID, &target.PVEStorage,
				&providerID, &poolHost, &shared); err != nil {
				return nil, err
			}
			target.Storage.PoolID = poolID
			binding := bindings[serverID]
			if generation != binding.Generation || providerID != binding.ProviderID || shared && poolHost != nil ||
				!shared && (poolHost == nil || *poolHost != binding.HostID) || target.Format != "pve_managed" {
				volumes[serverID] = nil
				continue
			}
		} else {
			var locationID domain.StorageLocationID
			var rootPath, mountIdentity string
			if err := rows.Scan(&serverID, &generation, &target.VolumeID, &locationID, &target.Role, &target.Format,
				&size, &target.DeviceIndex, &target.ObjectID, &rootPath, &mountIdentity,
				&providerID, &hostID); err != nil {
				return nil, err
			}
			target.Storage.LocationID = locationID
			target.NativeLocation = &nodeproto.NativeStorageTarget{LocationID: locationID,
				RootPath: rootPath, MountIdentity: mountIdentity}
			binding := bindings[serverID]
			if generation != binding.Generation || providerID != binding.ProviderID || hostID != binding.HostID ||
				!domain.ValidBackupVolumeShape(domain.ProviderKindNativeQEMU,
					target.Role, target.Format, target.DeviceIndex) {
				volumes[serverID] = nil
				continue
			}
		}
		target.SizeBytes, err = readDBBytes(size)
		if err != nil {
			return nil, err
		}
		if set, exists := volumes[serverID]; !exists || set != nil {
			volumes[serverID] = append(set, target)
		}
	}
	return volumes, rows.Err()
}

func (tx *PlatformTx) backupByOperation(ctx context.Context,
	operationID domain.OperationID) (domain.Backup, error) {
	backup, err := scanBackup(tx.rw.QueryRowContext(ctx, `SELECT `+backupSelectColumns+` FROM backups backup
		JOIN backup_repository_revisions revision ON revision.id = backup.repository_revision_id
		WHERE backup.operation_id = ?`, operationID))
	if errorsIsNoRows(err) {
		return domain.Backup{}, ErrNotFound
	}
	return backup, err
}

// CompleteBackupCreate commits a verified Node manifest and the Manager
// Operation in one transaction.
func (s *Platform) CompleteBackupCreate(ctx context.Context,
	dispatch OperationDispatch) (domain.Operation, error) {
	var operation domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		current, err := getOperationDispatch(ctx, tx.rw, dispatch.OperationID)
		if err != nil {
			return err
		}
		operation, err = tx.GetOperation(ctx, dispatch.OperationID)
		if err != nil {
			return err
		}
		if operation.Type != domain.OperationTypeBackupCreate ||
			current.Method != nodeproto.MethodBackupCreate ||
			current.State != OperationDispatchAcknowledged ||
			current.NodeState != domain.OperationStateSucceeded || len(current.NodeResult) == 0 ||
			operation.State != domain.OperationStateRunning && operation.State != domain.OperationStateUncertain {
			return fmt.Errorf("%w: Backup create is not ready to complete", ErrConflict)
		}
		request, requestErr := nodeproto.DecodePayload[nodeproto.BackupCreateRequest](current.Payload, 3<<20)
		if requestErr != nil || request.ValidateIntent() != nil {
			return fmt.Errorf("%w: stored Backup create request is invalid", ErrConflict)
		}
		result, err := tx.completeBackup(ctx, operation.ID, request, current.NodeResult)
		if err != nil {
			return err
		}
		if request.Repository.NeedsSecrets() {
			if err := tx.applyInputOperationSecret(ctx, operation,
				domain.OperationSecretBackupRepository); err != nil {
				return err
			}
		}
		if result.GuestThawFailed {
			if err := tx.recordBackupThawRecovery(ctx, operation.ID, request.BackupID); err != nil {
				return err
			}
		}
		operation, err = tx.FinishOperation(ctx, operation.ID, operation.State, OperationFinish{
			State: domain.OperationStateSucceeded, Phase: "provider_succeeded",
			ProviderTaskRef: current.ProviderTaskRef,
		})
		return err
	})
	return operation, err
}

func sameNativeBackupConfiguration(expected *nodeproto.NativeBackupConfiguration,
	actual *domain.BackupNativeConfiguration) bool {
	if expected == nil || actual == nil {
		return expected == nil && actual == nil
	}
	return expected.RevisionID == actual.RevisionID && expected.Digest == actual.Digest &&
		expected.ProviderRevision == actual.ProviderRevision &&
		(expected.ArtifactSetDigest == "" || expected.ArtifactSetDigest == actual.ArtifactSetDigest)
}

func (tx *PlatformTx) failBackupCreate(ctx context.Context, operationID domain.OperationID, backupID domain.BackupID, code string) error {
	if code == nodeproto.BackupCreateThawRecoveredError {
		if err := tx.recordBackupThawRecovery(ctx, operationID, backupID); err != nil {
			return err
		}
	}
	return tx.FailBackup(ctx, backupID)
}

func (tx *PlatformTx) recordBackupThawRecovery(ctx context.Context, operationID domain.OperationID,
	backupID domain.BackupID) error {
	details, err := json.Marshal(map[string]any{
		"priority": "critical", "operation_id": operationID, "backup_id": backupID,
		"recovered": true,
	})
	if err != nil {
		return err
	}
	_, err = tx.appendOutbox(ctx, "backup.guest_thaw_recovered", "backup", string(backupID), details)
	return err
}

func backupVolumeManifest(volumes []nodeproto.BackupVolumeTarget) []domain.BackupVolume {
	manifest := make([]domain.BackupVolume, len(volumes))
	for i, v := range volumes {
		manifest[i] = domain.BackupVolume{VolumeID: v.VolumeID, Storage: v.Storage, Role: v.Role,
			Format: v.Format, DeviceIndex: v.DeviceIndex, Size: v.SizeBytes, ObjectID: v.ObjectID}
	}
	return manifest
}

func sameBackupVolumeResult(expected []nodeproto.BackupVolumeTarget,
	actual []domain.BackupVolume) bool {
	if len(expected) != len(actual) {
		return false
	}
	byID := make(map[string]domain.BackupVolume, len(actual))
	for _, volume := range actual {
		if _, exists := byID[volume.VolumeID]; exists {
			return false
		}
		byID[volume.VolumeID] = volume
	}
	for _, volume := range expected {
		observed, exists := byID[volume.VolumeID]
		if !exists || observed.Storage != volume.Storage || observed.Role != volume.Role ||
			observed.Format != volume.Format || observed.DeviceIndex != volume.DeviceIndex ||
			observed.Size != volume.SizeBytes {
			return false
		}
	}
	return true
}
