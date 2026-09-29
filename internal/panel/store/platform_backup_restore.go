package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/bits"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

var restoreRevisionPattern = regexp.MustCompile(`^(?:[a-f0-9]{40,64}|sha256:[a-f0-9]{64})$`)

// BackupRestoreStorages lists disk-capable destinations on the current PVE Host.
func (s *Platform) BackupRestoreStorages(ctx context.Context, binding domain.ServerBinding) ([]domain.BackupRestoreStorage, error) {
	return backupRestoreStorages(ctx, s.db, binding)
}

func backupRestoreStorages(ctx context.Context, queryer sqlReadWriter, binding domain.ServerBinding) ([]domain.BackupRestoreStorage, error) {
	storages := make([]domain.BackupRestoreStorage, 0)
	if binding.PVE == nil {
		return storages, nil
	}
	content := "images"
	if binding.PVE.GuestType == domain.PVEGuestTypeLXC {
		content = "rootdir"
	}
	rows, err := queryer.QueryContext(ctx, `SELECT pool.id, pool.name FROM storage_pools pool
		JOIN pve_storage_inventory inventory ON inventory.provider_id = pool.provider_id
		  AND inventory.storage_id = pool.backend_identity AND inventory.host_id = ?
		WHERE pool.provider_id = ? AND pool.lifecycle = 'active'
		  AND (pool.shared = TRUE OR pool.host_id = ?)
		  AND inventory.active = TRUE AND inventory.enabled = TRUE
		  AND ? = ANY(inventory.content) ORDER BY pool.name, pool.id`,
		binding.HostID, binding.ProviderID, binding.HostID, content)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var storage domain.BackupRestoreStorage
		if err := rows.Scan(&storage.ID, &storage.Name); err != nil {
			return nil, err
		}
		storages = append(storages, storage)
	}
	return storages, rows.Err()
}

func (tx *PlatformTx) selectBackupRestoreStorage(ctx context.Context, binding domain.ServerBinding,
	selected domain.StoragePoolID, volumes []nodeproto.BackupRestoreVolumeTarget) error {
	if binding.PVE == nil {
		if selected != "" {
			return fmt.Errorf("%w: Native restore does not accept a PVE storage pool", ErrInvalid)
		}
		return nil
	}
	storages, err := backupRestoreStorages(ctx, tx.rw, binding)
	if err != nil {
		return err
	}
	if selected == "" || !slices.ContainsFunc(storages, func(storage domain.BackupRestoreStorage) bool { return storage.ID == selected }) {
		return fmt.Errorf("%w: select an available restore destination storage", ErrInvalid)
	}
	storage := domain.StorageRef{PoolID: selected}
	backend, _, err := tx.nodeStorageTarget(ctx, binding, storage)
	if err != nil {
		return err
	}
	for index := range volumes {
		volumes[index].Storage = storage
		volumes[index].PVEStorage = backend
	}
	return nil
}

// RejectQueuedBackupRestore terminates an intent before Node dispatch.
func (s *Platform) RejectQueuedBackupRestore(ctx context.Context, operationID domain.OperationID) (domain.Operation, error) {
	var failed domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		operation, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		if operation.Type != domain.OperationTypeBackupRestore || operation.State != domain.OperationStateQueued {
			return fmt.Errorf("%w: queued Backup restore is required", ErrConflict)
		}
		var dispatched bool
		if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM operation_dispatches WHERE operation_id = ?)`, operationID).Scan(&dispatched); err != nil {
			return err
		}
		if dispatched {
			return fmt.Errorf("%w: Backup restore was already dispatched", ErrConflict)
		}
		failed, err = tx.FinishOperation(ctx, operationID, domain.OperationStateQueued, OperationFinish{
			State: domain.OperationStateFailed, Phase: "restore_rejected", ErrorCode: "config_changed",
		})
		return err
	})
	return failed, err
}

// CheckBackupRestoreSource validates a restore source without locking or writing backup records.
func (s *Platform) CheckBackupRestoreSource(ctx context.Context, binding domain.ServerBinding, backupID domain.BackupID) error {
	tx, err := s.db.begin(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return err
	}
	defer rollback(tx)
	_, err = loadBackupRestoreChain(ctx, tx, binding, backupID)
	return err
}

func loadBackupRestoreChain(ctx context.Context, reader sqlQueryer, binding domain.ServerBinding, backupID domain.BackupID) ([]domain.Backup, error) {
	backup, err := getBackup(ctx, reader, backupID)
	if err != nil {
		return nil, err
	}
	if backup.ServerID != binding.ServerID {
		return nil, fmt.Errorf("%w: Backup belongs to a different Server", ErrConflict)
	}
	if binding.PVE != nil && backup.Method != domain.BackupMethodFull {
		return nil, fmt.Errorf("%w: PVE Backup is not independently restorable", ErrConflict)
	}
	return backupRestoreChain(ctx, reader, backup)
}

// backupRestoreChain returns the complete immutable dependency chain in
// restore order. Repository revision equality keeps one credential boundary;
// Volume equality prevents a disk hotplug or resize from crossing a chain.
func backupRestoreChain(ctx context.Context, reader sqlQueryer, selected domain.Backup) ([]domain.Backup, error) {
	if !readyBackupForRestore(selected) {
		return nil, fmt.Errorf("%w: Backup is not ready for restore", ErrConflict)
	}
	reversed := []domain.Backup{selected}
	seen := map[domain.BackupID]struct{}{selected.ID: {}}
	current := selected
	for current.BaseBackupID != "" {
		if len(reversed) > domain.MaximumBackupChainDepth {
			return nil, fmt.Errorf("%w: Backup chain exceeds its bound", ErrConflict)
		}
		base, err := getBackup(ctx, reader, current.BaseBackupID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return nil, fmt.Errorf("%w: Backup dependency is unavailable", ErrConflict)
			}
			return nil, err
		}
		if !readyBackupForRestore(base) ||
			base.ServerID != selected.ServerID ||
			base.BindingGeneration != selected.BindingGeneration ||
			base.RepositoryRevisionID != selected.RepositoryRevisionID ||
			!base.CreatedAt.Before(current.CreatedAt) ||
			!sameBackupChainVolumes(base.Volumes, selected.Volumes, base.Checkpoint) {
			return nil, fmt.Errorf("%w: Backup dependency is unavailable", ErrConflict)
		}
		if _, duplicate := seen[base.ID]; duplicate {
			return nil, fmt.Errorf("%w: Backup dependency cycle", ErrConflict)
		}
		seen[base.ID] = struct{}{}
		reversed = append(reversed, base)
		current = base
	}
	chain := make([]domain.Backup, len(reversed))
	for index := range reversed {
		chain[len(reversed)-1-index] = reversed[index]
	}
	if len(chain) != int(selected.ChainDepth)+1 || chain[0].ID != selected.ChainRootID ||
		chain[0].Method != domain.BackupMethodFull {
		return nil, fmt.Errorf("Backup chain root is invalid")
	}
	for index, backup := range chain {
		if backup.ChainRootID != chain[0].ID || backup.ChainDepth != uint32(index) {
			return nil, fmt.Errorf("Backup chain order is invalid")
		}
		if len(chain) > 1 && !sameBackupChainVolumes(backup.Volumes, selected.Volumes, backup.Checkpoint) {
			return nil, fmt.Errorf("Backup chain Volume set is invalid")
		}
		if index == 0 {
			if len(chain) > 1 && backup.Checkpoint == "" {
				return nil, fmt.Errorf("Backup chain root has no checkpoint")
			}
			continue
		}
		if backup.Method != domain.BackupMethodIncremental ||
			backup.BaseBackupID != chain[index-1].ID || backup.Checkpoint == "" {
			return nil, fmt.Errorf("Backup chain member is invalid")
		}
	}
	return chain, nil
}

func readyBackupForRestore(backup domain.Backup) bool {
	return backup.State == domain.BackupStateReady && backup.Health == domain.BackupHealthHealthy &&
		backup.VerifiedAt != nil && backup.Digest != "" && backup.SizeBytes != 0 &&
		len(backup.Volumes) != 0 && backup.ValidateLineage() == nil &&
		(backup.NativeConfiguration == nil ||
			validDigest(backup.NativeConfiguration.Digest) &&
				validDigest(backup.NativeConfiguration.ProviderRevision) &&
				validDigest(backup.NativeConfiguration.ArtifactSetDigest))
}

func sameBackupChainVolumes(stored, selected []domain.BackupVolume, checkpoint string) bool {
	if checkpoint == "" || len(stored) != len(selected) {
		return false
	}
	wanted := make(map[string]domain.BackupVolume, len(selected))
	for _, volume := range selected {
		wanted[volume.VolumeID] = volume
	}
	for _, volume := range stored {
		target, exists := wanted[volume.VolumeID]
		if !exists || volume.Storage != target.Storage || volume.Role != target.Role ||
			volume.Format != target.Format || volume.DeviceIndex != target.DeviceIndex ||
			volume.Size != target.Size ||
			volume.Role != "cloud_init" && volume.Bitmap != checkpoint ||
			volume.Role == "cloud_init" && volume.Bitmap != "" {
			return false
		}
		delete(wanted, volume.VolumeID)
	}
	return len(wanted) == 0
}

// CreateBackupRestoreIntent pins the stopped current VM and immutable backup chain.
func (s *Platform) CreateBackupRestoreIntent(ctx context.Context, input domain.OperationCreate,
	backupID domain.BackupID, expectedRevision string, policy domain.BackupRestorePolicy,
	startAfterRestore bool) (domain.Operation, bool, error) {
	var operation domain.Operation
	var reused bool
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		operation, reused, err = tx.createBackupRestoreIntent(ctx, input, backupID,
			expectedRevision, policy, startAfterRestore)
		return err
	})
	return operation, reused, err
}

func (tx *PlatformTx) createBackupRestoreIntent(ctx context.Context, input domain.OperationCreate,
	backupID domain.BackupID, expectedRevision string, policy domain.BackupRestorePolicy,
	startAfterRestore bool) (domain.Operation, bool, error) {
	if input.Type != domain.OperationTypeBackupRestore || backupID == "" ||
		!restoreRevisionPattern.MatchString(expectedRevision) || policy != domain.BackupRestoreReplaceAll {
		return domain.Operation{}, false, fmt.Errorf("%w: complete Backup restore intent is required", ErrInvalid)
	}
	canonical, digest, err := canonicalOperationInput(input.Input)
	if err != nil {
		return domain.Operation{}, false, err
	}
	var selected domain.RestoreBackupIntent
	if err := json.Unmarshal(canonical, &selected); err != nil || selected.BackupID != backupID ||
		selected.ExpectedRevision != expectedRevision || selected.OverwritePolicy != policy ||
		selected.StartAfterRestore != startAfterRestore {
		return domain.Operation{}, false, fmt.Errorf("%w: Backup restore selection is invalid", ErrInvalid)
	}
	if existingID, existingDigest, found, err := tx.idempotentOperation(ctx, input.Actor.ID, input.Idempotency); err != nil {
		return domain.Operation{}, false, err
	} else if found {
		if existingDigest != digest {
			return domain.Operation{}, false, fmt.Errorf("%w: idempotency key was already used with different input", ErrConflict)
		}
		existing, err := tx.GetOperation(ctx, existingID)
		if err != nil {
			return domain.Operation{}, false, err
		}
		if existing.Type != domain.OperationTypeBackupRestore {
			return domain.Operation{}, false, fmt.Errorf("stored idempotency record references the wrong Operation type")
		}
		return existing, true, nil
	}
	serverID, err := singleServerResource(input.Resources)
	if err != nil {
		return domain.Operation{}, false, err
	}
	server, err := tx.GetServer(ctx, serverID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if server.Lifecycle != domain.ServerLifecycleActive {
		return domain.Operation{}, false, fmt.Errorf("%w: only an active Server can be restored", ErrConflict)
	}
	current, err := tx.CurrentBinding(ctx, serverID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if input.BindingGeneration != current.Generation {
		return domain.Operation{}, false, fmt.Errorf("%w: restore must target the current Binding generation", ErrConflict)
	}
	host, err := tx.GetHost(ctx, current.HostID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	providerValue, err := tx.GetProvider(ctx, current.ProviderID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if host.ProviderID != current.ProviderID || host.Profile.ProviderKind() != providerValue.Kind ||
		host.Lifecycle != domain.HostLifecycleEnrolled || host.Maintenance || host.InstallationID == "" ||
		providerValue.State != domain.ProviderStateActive ||
		!host.Capabilities.Has(domain.CapabilityBackupRestore) ||
		!providerValue.Capabilities.Has(domain.CapabilityBackupRestore) {
		return domain.Operation{}, false, fmt.Errorf("%w: current Provider or Host cannot restore Backups", ErrConflict)
	}
	var observedGeneration uint64
	var power domain.PowerState
	var stale bool
	if err := tx.rw.QueryRowContext(ctx, `SELECT binding_generation, power_state, stale
		FROM observed_servers WHERE server_id = ?`, serverID).Scan(
		&observedGeneration, &power, &stale,
	); err != nil {
		if errorsIsNoRows(err) {
			return domain.Operation{}, false, fmt.Errorf("%w: current Server observation is unavailable", ErrConflict)
		}
		return domain.Operation{}, false, err
	}
	if stale || observedGeneration != current.Generation || power != domain.PowerStateStopped {
		return domain.Operation{}, false, fmt.Errorf("%w: restore requires the fresh stopped revision that was confirmed", ErrConflict)
	}
	chain, err := loadBackupRestoreChain(ctx, tx.rw, current, backupID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	backup := chain[len(chain)-1]
	repository, err := tx.getBackupRepositoryRevision(ctx, backup.RepositoryRevisionID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	var repositoryLifecycle domain.ResourceLifecycle
	if err := tx.rw.QueryRowContext(ctx, `SELECT lifecycle FROM backup_repositories WHERE id = ?`,
		repository.RepositoryID).Scan(&repositoryLifecycle); err != nil {
		return domain.Operation{}, false, err
	}
	if repositoryLifecycle != domain.ResourceLifecycleActive && repositoryLifecycle != domain.ResourceLifecycleRetired {
		return domain.Operation{}, false, fmt.Errorf("%w: Backup Repository is unavailable on the current Host", ErrConflict)
	}
	if err := tx.requireBackupRepositoryHost(ctx, repository, current.HostID); err != nil {
		return domain.Operation{}, false, err
	}
	var activeMedia int
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM server_media_assignments
		WHERE server_id = ? AND state IN ('mounting', 'mounted', 'ejecting', 'uncertain')`, serverID).Scan(&activeMedia); err != nil {
		return domain.Operation{}, false, err
	}
	if activeMedia != 0 {
		return domain.Operation{}, false, fmt.Errorf("%w: eject mounted media before restoring a Backup", ErrConflict)
	}

	_, err = tx.backupRepositoryTarget(ctx, repository)
	if err != nil {
		return domain.Operation{}, false, err
	}
	volumes, err := tx.backupRestoreDispatchVolumes(ctx, backup, current, host.Profile)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if err := tx.selectBackupRestoreStorage(ctx, current, selected.DestinationStoragePoolID, volumes); err != nil {
		return domain.Operation{}, false, err
	}
	required := make(map[domain.StorageRef]domain.Bytes)
	for _, target := range volumes {
		volume, err := tx.getVolume(ctx, target.VolumeID)
		if err != nil {
			return domain.Operation{}, false, err
		}
		additional := target.SizeBytes
		if volume.Storage == target.Storage {
			additional -= min(additional, volume.SizeBytes)
		}
		total, carry := bits.Add64(uint64(required[target.Storage]), uint64(additional), 0)
		if carry != 0 {
			return domain.Operation{}, false, fmt.Errorf("%w: restore capacity exceeds its bound", ErrCapacity)
		}
		required[target.Storage] = domain.Bytes(total)
	}
	for storage, additional := range required {
		if err := tx.requireStorageCapacity(ctx, storage, additional); err != nil {
			return domain.Operation{}, false, err
		}
	}
	resources := []domain.ResourceRef{
		{Kind: domain.ResourceKindProvider, ID: string(current.ProviderID)},
		{Kind: domain.ResourceKindHost, ID: strconv.FormatInt(int64(current.HostID), 10)},
		{Kind: domain.ResourceKindServer, ID: string(serverID)},
	}
	locks := []domain.OperationLock{{Resource: domain.ResourceRef{
		Kind: domain.ResourceKindServer, ID: string(serverID)}, Generation: input.BindingGeneration}}
	for _, source := range chain {
		resource := domain.ResourceRef{Kind: domain.ResourceKindBackup, ID: string(source.ID)}
		resources = append(resources, resource)
		locks = append(locks, domain.OperationLock{Resource: resource, Generation: source.BindingGeneration})
	}
	for storage := range required {
		kind := domain.ResourceKindStoragePool
		if storage.LocationID != "" {
			kind = domain.ResourceKindStorageLocation
		}
		resources = append(resources, domain.ResourceRef{Kind: kind, ID: storage.ID()})
	}
	for _, volume := range volumes {
		resources = append(resources, domain.ResourceRef{Kind: domain.ResourceKindVolume, ID: volume.VolumeID})
	}
	input.Resources = resources
	input.Locks = locks
	operation, reused, err := tx.CreateOperation(ctx, input)
	if err != nil || reused {
		return operation, reused, err
	}
	detail, err := json.Marshal(map[string]any{"backup_id": backup.ID,
		"binding_generation": current.Generation, "volume_count": len(volumes)})
	if err != nil {
		return domain.Operation{}, false, err
	}
	if err := tx.AppendOperationStep(ctx, operation.ID, "restore_target_pinned", "succeeded", detail); err != nil {
		return domain.Operation{}, false, err
	}
	if err := tx.createBackupRepositorySecret(ctx, operation.ID, backup.RepositoryRevisionID); err != nil {
		return domain.Operation{}, false, err
	}
	return operation, false, nil
}

// PrepareBackupRestoreDispatch freezes the current target and backup sources into the Node journal.
func (s *Platform) PrepareBackupRestoreDispatch(ctx context.Context,
	operationID domain.OperationID) (OperationDispatch, error) {
	var dispatch OperationDispatch
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		dispatch, err = tx.prepareBackupRestoreDispatch(ctx, operationID)
		return err
	})
	return dispatch, err
}

func (tx *PlatformTx) prepareBackupRestoreDispatch(ctx context.Context,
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
	if operation.Type != domain.OperationTypeBackupRestore || operation.State != domain.OperationStateQueued {
		return OperationDispatch{}, fmt.Errorf("%w: queued Backup restore Operation is required", ErrConflict)
	}
	var selected domain.RestoreBackupIntent
	if err := json.Unmarshal(operation.Input, &selected); err != nil || selected.BackupID == "" ||
		selected.OverwritePolicy != domain.BackupRestoreReplaceAll {
		return OperationDispatch{}, fmt.Errorf("stored Backup restore intent is invalid")
	}
	serverID, err := singleServerResource(operation.Resources)
	if err != nil {
		return OperationDispatch{}, err
	}
	current, err := tx.CurrentBinding(ctx, serverID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if current.Generation != operation.BindingGeneration {
		return OperationDispatch{}, fmt.Errorf("%w: restore Binding changed", ErrConflict)
	}
	host, err := tx.GetHost(ctx, current.HostID)
	if err != nil {
		return OperationDispatch{}, err
	}
	providerValue, err := tx.GetProvider(ctx, current.ProviderID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if host.ProviderID != current.ProviderID || host.Profile.ProviderKind() != providerValue.Kind ||
		host.Lifecycle != domain.HostLifecycleEnrolled || host.Maintenance || host.InstallationID == "" ||
		providerValue.State != domain.ProviderStateActive ||
		!host.Capabilities.Has(domain.CapabilityBackupRestore) ||
		!providerValue.Capabilities.Has(domain.CapabilityBackupRestore) {
		return OperationDispatch{}, fmt.Errorf("%w: current Provider or Host cannot restore Backups", ErrConflict)
	}
	chain, err := loadBackupRestoreChain(ctx, tx.rw, current, selected.BackupID)
	if err != nil {
		return OperationDispatch{}, err
	}
	backup := chain[len(chain)-1]
	for _, source := range chain {
		if err := tx.requireOperationResourceLock(ctx, operation.ID, domain.ResourceKindBackup,
			string(source.ID)); err != nil {
			return OperationDispatch{}, fmt.Errorf("%w: Backup dependency lock changed", ErrConflict)
		}
	}
	repository, err := tx.getBackupRepositoryRevision(ctx, backup.RepositoryRevisionID)
	if err != nil {
		return OperationDispatch{}, err
	}
	var lifecycle domain.ResourceLifecycle
	if err := tx.rw.QueryRowContext(ctx, `SELECT lifecycle FROM backup_repositories WHERE id = ?`,
		repository.RepositoryID).Scan(&lifecycle); err != nil {
		if errorsIsNoRows(err) {
			return OperationDispatch{}, fmt.Errorf("%w: Backup Repository is unavailable", ErrConflict)
		}
		return OperationDispatch{}, err
	}
	if lifecycle != domain.ResourceLifecycleActive && lifecycle != domain.ResourceLifecycleRetired {
		return OperationDispatch{}, fmt.Errorf("%w: Backup Repository is unavailable", ErrConflict)
	}
	if err := tx.requireBackupRepositoryHost(ctx, repository, current.HostID); err != nil {
		return OperationDispatch{}, err
	}
	repositoryTarget, err := tx.backupRepositoryTarget(ctx, repository)
	if err != nil {
		return OperationDispatch{}, err
	}
	volumes, err := tx.backupRestoreDispatchVolumes(ctx, backup, current, host.Profile)
	if err != nil {
		return OperationDispatch{}, err
	}
	if err := tx.selectBackupRestoreStorage(ctx, current, selected.DestinationStoragePoolID, volumes); err != nil {
		return OperationDispatch{}, err
	}
	request := nodeproto.BackupRestoreRequest{
		Operation: nodeproto.OperationMeta{OperationID: operation.ID, BindingGeneration: current.Generation},
		CurrentTarget: nodeproto.ServerTarget{ServerID: current.ServerID,
			IncarnationID: current.IncarnationID, PVE: current.PVE, Native: current.Native},
		CurrentGeneration: current.Generation, ExpectedRevision: selected.ExpectedRevision,
		BackupID: backup.ID,
		Method:   backup.Method, BaseBackupID: backup.BaseBackupID,
		ChainRootID: backup.ChainRootID, ChainDepth: backup.ChainDepth,
		Checkpoint:     backup.Checkpoint,
		Repository:     repositoryTarget,
		BackupObjectID: backup.ObjectID, BackupDigest: backup.Digest,
		BackupSizeBytes: backup.SizeBytes, Consistency: backup.Consistency,
		Volumes: volumes, StartAfterRestore: selected.StartAfterRestore,
	}
	if len(chain) > 1 {
		request.Dependencies = make([]nodeproto.BackupRestoreSource, 0, len(chain)-1)
		for _, source := range chain[:len(chain)-1] {
			configuration := source.NativeConfiguration
			if configuration == nil {
				return OperationDispatch{}, fmt.Errorf("%w: Native Backup dependency has no configuration", ErrConflict)
			}
			copyConfiguration := *configuration
			request.Dependencies = append(request.Dependencies, nodeproto.BackupRestoreSource{
				BackupID: source.ID, Method: source.Method, BaseBackupID: source.BaseBackupID,
				ChainRootID: source.ChainRootID, ChainDepth: source.ChainDepth,
				Checkpoint: source.Checkpoint, ObjectID: source.ObjectID, Digest: source.Digest,
				SizeBytes: source.SizeBytes, Consistency: source.Consistency,
				Volumes: slices.Clone(source.Volumes), NativeConfiguration: &copyConfiguration,
			})
		}
	}
	if current.Native != nil {
		if backup.NativeConfiguration == nil || !validDigest(backup.NativeConfiguration.ArtifactSetDigest) {
			return OperationDispatch{}, fmt.Errorf("%w: Native Backup has no complete configuration revision", ErrConflict)
		}
		backupRevision, revisionErr := readNativeConfigRevision(ctx, tx.rw, backup.ServerID,
			backup.NativeConfiguration.RevisionID)
		if revisionErr != nil {
			return OperationDispatch{}, revisionErr
		}
		if backupRevision.Digest != backup.NativeConfiguration.Digest ||
			backupRevision.BindingGeneration != backup.BindingGeneration {
			return OperationDispatch{}, fmt.Errorf("%w: Native Backup configuration revision changed", ErrConflict)
		}
		currentState, stateErr := tx.nativeConfigState(ctx, current.ServerID)
		if stateErr != nil {
			return OperationDispatch{}, stateErr
		}
		if currentState.Committed.BindingGeneration != current.Generation ||
			currentState.CommittedProviderRev != selected.ExpectedRevision {
			return OperationDispatch{}, fmt.Errorf("%w: current Native configuration revision changed", ErrConflict)
		}
		currentArtifactSetDigest := ""
		if currentState.Committed.Config.Unknown != nil {
			currentArtifactSetDigest = currentState.Committed.Config.Unknown.ArtifactSetDigest
		}
		request.CurrentNativeConfiguration = &nodeproto.NativeBackupConfiguration{
			RevisionID: currentState.Committed.ID, Digest: currentState.Committed.Digest,
			ProviderRevision:  currentState.CommittedProviderRev,
			ArtifactSetDigest: currentArtifactSetDigest,
			Configuration:     currentState.Committed.Config,
		}
		request.BackupNativeConfiguration = &nodeproto.NativeBackupConfiguration{
			RevisionID: backupRevision.ID, Digest: backupRevision.Digest,
			ProviderRevision:  backup.NativeConfiguration.ProviderRevision,
			ArtifactSetDigest: backup.NativeConfiguration.ArtifactSetDigest,
			Configuration:     backupRevision.Config,
		}
		restoredConfiguration, restoreErr := nodeproto.NativeRestoreConfiguration(
			currentState.Committed.Config, backupRevision.Config, request.Volumes)
		if restoreErr != nil {
			return OperationDispatch{}, fmt.Errorf("%w: derive Native Backup restored configuration", ErrConflict)
		}
		restoredDigest, restoreErr := restoredConfiguration.Digest()
		if restoreErr != nil {
			return OperationDispatch{}, fmt.Errorf("%w: digest Native Backup restored configuration", ErrConflict)
		}
		request.RestoredNativeConfiguration = &restoredConfiguration
		request.RestoredNativeConfigurationDigest = restoredDigest
		request.CurrentNativeVolumes, err = tx.nativeManagedVolumes(ctx, current.ServerID, current.Generation, false)
		if err != nil {
			return OperationDispatch{}, err
		}
		if request.StartAfterRestore {
			if !host.Capabilities.Has(domain.CapabilityNetworkWrite) ||
				!providerValue.Capabilities.Has(domain.CapabilityNetworkWrite) {
				return OperationDispatch{}, fmt.Errorf("%w: Native Host cannot apply canonical NIC policy", ErrConflict)
			}
			generation, policies, policyErr := tx.nativeNICPolicySnapshot(ctx, current.HostID, "", current.ServerID)
			if policyErr != nil {
				return OperationDispatch{}, policyErr
			}
			if len(policies) == 0 {
				return OperationDispatch{}, fmt.Errorf("%w: assemble Native restore NIC policy", ErrConflict)
			}
			request.NativePolicy = &nodeproto.NICPolicySnapshot{HostID: current.HostID,
				InstallationID: host.InstallationID, Generation: generation,
				Revision: "restore_" + string(operation.ID), Policies: policies}
		}
	}
	digest, err := nodeproto.BackupRestoreInputDigest(request)
	if err != nil {
		return OperationDispatch{}, fmt.Errorf("%w: stored Backup restore intent cannot form a Node request", ErrInvalid)
	}
	request.Operation.InputDigest = digest
	payload, err := json.Marshal(request)
	if err != nil {
		return OperationDispatch{}, fmt.Errorf("encode Backup restore dispatch: %w", err)
	}
	if len(payload) > 3<<20 {
		return OperationDispatch{}, fmt.Errorf("encode Backup restore dispatch")
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO operation_dispatches (
		operation_id, host_id, installation_id, protocol, method, payload_json,
		input_digest, state, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, 'prepared', ?)`, operation.ID, current.HostID,
		host.InstallationID, nodeproto.ProtocolBusinessV1, nodeproto.MethodBackupRestore,
		string(payload), digest, databaseTime(tx.now))
	if err != nil {
		return OperationDispatch{}, dbError(err)
	}
	return getOperationDispatch(ctx, tx.rw, operation.ID)
}

func (tx *PlatformTx) backupRestoreDispatchVolumes(ctx context.Context,
	backup domain.Backup, binding domain.ServerBinding, profile domain.NodeProfile) ([]nodeproto.BackupRestoreVolumeTarget, error) {
	sources := make(map[string]domain.BackupVolume, len(backup.Volumes))
	for _, source := range backup.Volumes {
		key := source.Role + ":" + strconv.Itoa(int(source.DeviceIndex))
		if _, duplicate := sources[key]; duplicate {
			return nil, fmt.Errorf("stored Backup Volume mapping is ambiguous")
		}
		sources[key] = source
	}
	query := ""
	switch profile {
	case domain.NodeProfilePVE:
		query = `SELECT volume.id, volume.storage_pool_id, volume.role, volume.format,
			volume.device_index, volume.size_bytes, volume.backend_object_id,
			pool.backend_identity, pool.provider_id, pool.host_id, pool.shared
			FROM volumes volume JOIN storage_pools pool ON pool.id = volume.storage_pool_id
			WHERE volume.binding_generation = ? AND volume.server_id = ? AND volume.lifecycle = 'active'
			  AND volume.role IN ('system', 'data')
			ORDER BY volume.role, volume.device_index, volume.id`
	case domain.NodeProfileNativeQEMU:
		query = `SELECT volume.id, volume.storage_location_id, volume.role, volume.format,
			volume.device_index, volume.size_bytes, volume.object_path,
			location.root_path, location.mount_identity, location.provider_id, location.host_id
			FROM volumes volume JOIN storage_locations location ON location.id = volume.storage_location_id
			WHERE volume.binding_generation = ? AND volume.server_id = ? AND volume.lifecycle = 'active'
			  AND volume.role IN ('system', 'data', 'cloud_init')
			ORDER BY CASE volume.role WHEN 'system' THEN 0 WHEN 'data' THEN 1 ELSE 2 END,
			  volume.device_index, volume.id`
	default:
		return nil, fmt.Errorf("Host profile cannot restore Backups")
	}
	rows, err := tx.rw.QueryContext(ctx, query, binding.Generation, binding.ServerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	volumes := make([]nodeproto.BackupRestoreVolumeTarget, 0, len(backup.Volumes))
	for rows.Next() {
		var target nodeproto.BackupRestoreVolumeTarget
		var rawSize databaseBytes
		var providerID domain.ProviderID
		if profile == domain.NodeProfilePVE {
			var poolID domain.StoragePoolID
			var poolHost *domain.HostID
			var shared bool
			if err := rows.Scan(&target.VolumeID, &poolID, &target.Role, &target.Format,
				&target.DeviceIndex, &rawSize, &target.ObjectID, &target.PVEStorage,
				&providerID, &poolHost, &shared); err != nil {
				return nil, err
			}
			target.Storage.PoolID = poolID
			if providerID != binding.ProviderID || shared && poolHost != nil ||
				!shared && (poolHost == nil || *poolHost != binding.HostID) || target.Format != "pve_managed" {
				return nil, fmt.Errorf("%w: PVE restore storage no longer matches the current Binding", ErrConflict)
			}
		} else {
			var locationID domain.StorageLocationID
			var rootPath, mountIdentity string
			var hostID domain.HostID
			if err := rows.Scan(&target.VolumeID, &locationID, &target.Role, &target.Format,
				&target.DeviceIndex, &rawSize, &target.ObjectID, &rootPath, &mountIdentity,
				&providerID, &hostID); err != nil {
				return nil, err
			}
			target.Storage.LocationID = locationID
			target.NativeLocation = &nodeproto.NativeStorageTarget{LocationID: locationID,
				RootPath: rootPath, MountIdentity: mountIdentity}
			if providerID != binding.ProviderID || hostID != binding.HostID ||
				!domain.ValidBackupVolumeShape(domain.ProviderKindNativeQEMU,
					target.Role, target.Format, target.DeviceIndex) {
				return nil, fmt.Errorf("%w: Native restore storage changed ownership", ErrConflict)
			}
		}
		target.SizeBytes, err = readDBBytes(rawSize)
		if err != nil {
			return nil, err
		}
		source, exists := sources[target.Role+":"+strconv.Itoa(int(target.DeviceIndex))]
		if !exists || source.Format != target.Format {
			return nil, fmt.Errorf("%w: restore Volume differs from Backup manifest", ErrConflict)
		}
		target.SizeBytes = source.Size
		target.SourceVolumeID = source.VolumeID
		target.SourceStorage = source.Storage
		target.SourceObject, target.SourceDigest = source.ObjectID, source.Digest
		volumes = append(volumes, target)
		delete(sources, target.Role+":"+strconv.Itoa(int(target.DeviceIndex)))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(volumes) != len(backup.Volumes) || len(sources) != 0 {
		return nil, fmt.Errorf("%w: restore Volume set is incomplete", ErrConflict)
	}
	return volumes, nil
}

// CompleteBackupRestore updates current disk facts after Node completion and fresh inventory.
func (s *Platform) CompleteBackupRestore(ctx context.Context, dispatch OperationDispatch,
	inventory InventorySnapshot, artifacts *nodeproto.NativeProviderArtifactSet) (domain.Operation, error) {
	var operation domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		operation, err = tx.completeBackupRestore(ctx, dispatch.OperationID, inventory, artifacts)
		return err
	})
	return operation, err
}

func (tx *PlatformTx) completeBackupRestore(ctx context.Context, operationID domain.OperationID,
	inventory InventorySnapshot, artifacts *nodeproto.NativeProviderArtifactSet) (domain.Operation, error) {
	if inventory.Validate() != nil || inventory.CapturedAt.IsZero() ||
		inventory.CapturedAt.After(tx.now.Add(time.Minute)) {
		return domain.Operation{}, fmt.Errorf("%w: restore inventory response is invalid", ErrInvalid)
	}
	dispatch, err := getOperationDispatch(ctx, tx.rw, operationID)
	if err != nil {
		return domain.Operation{}, err
	}
	if dispatch.Method != nodeproto.MethodBackupRestore || dispatch.State != OperationDispatchAcknowledged ||
		dispatch.NodeState != domain.OperationStateSucceeded || len(dispatch.NodeResult) == 0 ||
		inventory.CapturedAt.Before(dispatch.CreatedAt.Add(-time.Minute)) {
		return domain.Operation{}, fmt.Errorf("%w: Backup restore dispatch is not awaiting inventory", ErrConflict)
	}
	request, err := nodeproto.DecodePayload[nodeproto.BackupRestoreRequest](dispatch.Payload, 3<<20)
	if err != nil || request.ValidateIntent() != nil {
		return domain.Operation{}, fmt.Errorf("stored Backup restore request is invalid")
	}
	result, err := nodeproto.DecodePayload[nodeproto.BackupRestoreResult](dispatch.NodeResult, 64<<10)
	if err != nil || result.Validate() != nil || !result.Matches(request) {
		return domain.Operation{}, fmt.Errorf("%w: Node restore result differs from durable intent", ErrConflict)
	}
	if err := validateRestoredNativeArtifacts(request, result, inventory, artifacts); err != nil {
		return domain.Operation{}, err
	}
	operation, err := tx.GetOperation(ctx, operationID)
	if err != nil {
		return domain.Operation{}, err
	}
	if operation.Type != domain.OperationTypeBackupRestore ||
		(operation.State != domain.OperationStateRunning && operation.State != domain.OperationStateUncertain) {
		return domain.Operation{}, fmt.Errorf("%w: Backup restore is not awaiting completion", ErrConflict)
	}
	current, err := tx.CurrentBinding(ctx, request.CurrentTarget.ServerID)
	if err != nil {
		return domain.Operation{}, err
	}
	if current.Generation != request.Operation.BindingGeneration ||
		bindingBackendRef(current) != reinstallTargetBackendRef(request.CurrentTarget) ||
		current.IncarnationID != request.CurrentTarget.IncarnationID {
		return domain.Operation{}, fmt.Errorf("%w: restore Binding changed", ErrConflict)
	}
	intent := domain.BindingIntent{ServerID: current.ServerID, ProviderID: current.ProviderID,
		HostID: current.HostID, Generation: current.Generation, IncarnationID: current.IncarnationID, BackendKind: bindingKind(current)}
	if current.PVE != nil {
		intent.PVEGuestType = current.PVE.GuestType
	}
	if inventory.CapturedAt.Before(current.BoundAt) {
		return domain.Operation{}, fmt.Errorf("%w: restore inventory predates current Binding", ErrConflict)
	}
	if current.PVE != nil {
		if inventory.Profile != domain.NodeProfilePVE || inventory.PVE == nil || result.Target.PVE == nil {
			return domain.Operation{}, fmt.Errorf("%w: PVE restore received non-PVE inventory", ErrConflict)
		}
		if err := tx.ReconcilePVEInventorySnapshot(ctx, intent.ProviderID, intent.HostID,
			dispatch.InstallationID, inventory.CapturedAt, *inventory.PVE, inventory.Bindings); err != nil {
			return domain.Operation{}, err
		}
	} else {
		if inventory.Profile != domain.NodeProfileNativeQEMU || inventory.Native == nil || result.Target.Native == nil {
			return domain.Operation{}, fmt.Errorf("%w: Native restore received non-Native inventory", ErrConflict)
		}
		if err := tx.ReconcileNativeInventorySnapshot(ctx, intent.ProviderID, intent.HostID,
			dispatch.InstallationID, inventory.CapturedAt, *inventory.Native); err != nil {
			return domain.Operation{}, err
		}
	}
	backendRef := reinstallTargetBackendRef(result.Target)
	configRevision := ""
	if result.Target.Native != nil {
		configRevision = result.ConfigurationDigest
	}
	inventoryID, observedRaw, err := tx.requireReinstallReplacementInventory(ctx, intent, backendRef, result.ConfigurationDigest, inventory.CapturedAt)
	if err != nil {
		return domain.Operation{}, err
	}
	for _, target := range request.Volumes {
		objectID := ""
		for _, observed := range result.Volumes {
			if observed.VolumeID == target.VolumeID {
				objectID = observed.ObjectID
				break
			}
		}
		column := "backend_object_id"
		storageColumn := "storage_pool_id"
		if current.Native != nil {
			column = "object_path"
			storageColumn = "storage_location_id"
		}
		changed, err := tx.rw.ExecContext(ctx, `UPDATE volumes SET `+column+` = ?, `+storageColumn+` = ?, size_bytes = ?, updated_at = ?
			WHERE id = ? AND server_id = ? AND binding_generation = ? AND lifecycle = 'active'`,
			objectID, target.Storage.ID(), dbBytes(target.SizeBytes), databaseTime(tx.now), target.VolumeID, current.ServerID, current.Generation)
		if err != nil {
			return domain.Operation{}, dbError(err)
		}
		if err := requireChanged(changed); err != nil {
			return domain.Operation{}, err
		}
	}
	if err := tx.recordInventoryObservation(ctx, current, observedRaw, configRevision, inventory.CapturedAt); err != nil {
		return domain.Operation{}, err
	}
	if current.Native != nil {
		if request.RestoredNativeConfiguration == nil {
			return domain.Operation{}, fmt.Errorf("stored Native restored configuration is absent")
		}
		restored := *request.RestoredNativeConfiguration
		if restored.Unknown != nil {
			unknown := *restored.Unknown
			unknown.ArtifactSetDigest = artifacts.Digest
			restored.Unknown = &unknown
			if _, err := tx.storeNativeProviderArtifacts(ctx, operationID, intent.ServerID,
				intent.Generation, result.ConfigurationDigest, *artifacts); err != nil {
				return domain.Operation{}, err
			}
		}
		if _, err := tx.appendNativeConfig(ctx, operation, intent.ServerID, intent.Generation,
			"restore", "", restored, result.ConfigurationDigest); err != nil {
			return domain.Operation{}, err
		}
		if _, err := tx.rw.ExecContext(ctx, `UPDATE servers SET name = ?, updated_at = ?
				WHERE id = ? AND lifecycle = 'active'`, restored.Name,
			databaseTime(tx.now), intent.ServerID); err != nil {
			return domain.Operation{}, dbError(err)
		}
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE backend_inventory SET classification = 'bound', drift_kinds_json = '[]' WHERE id = ?`, inventoryID); err != nil {
		return domain.Operation{}, dbError(err)
	}

	if request.Repository.NeedsSecrets() {
		if err := tx.applyInputOperationSecret(ctx, operation,
			domain.OperationSecretBackupRepository); err != nil {
			return domain.Operation{}, err
		}
	}
	finish := OperationFinish{
		State: domain.OperationStateSucceeded, Phase: "complete", ProviderTaskRef: dispatch.ProviderTaskRef,
	}
	if request.StartAfterRestore != (result.Power == domain.PowerStateRunning) {
		finish.State, finish.Phase, finish.ErrorCode = domain.OperationStateFailed, "restore_power_failed", "restore_power_failed"
	}
	operation, err = tx.FinishOperation(ctx, operationID, operation.State, finish)
	if err != nil {
		return domain.Operation{}, err
	}
	return operation, nil
}

func validateRestoredNativeArtifacts(request nodeproto.BackupRestoreRequest,
	result nodeproto.BackupRestoreResult, inventory InventorySnapshot,
	artifacts *nodeproto.NativeProviderArtifactSet) error {
	required := result.Target.Native != nil && request.RestoredNativeConfiguration != nil &&
		request.RestoredNativeConfiguration.Unknown != nil
	if !required {
		if artifacts != nil {
			return fmt.Errorf("%w: unexpected Native Provider artifact set", ErrConflict)
		}
		return nil
	}
	if artifacts == nil || artifacts.Validate() != nil || inventory.Native == nil {
		return fmt.Errorf("%w: restored Native Provider artifact is unavailable", ErrConflict)
	}
	for _, observed := range inventory.Native.Domains {
		if observed.DomainUUID != result.Target.Native.DomainUUID {
			continue
		}
		if observed.MarkerState != domain.MarkerStateValid || observed.Marker == nil ||
			observed.Marker.ServerID != result.Target.ServerID ||
			observed.Marker.Generation != request.Operation.BindingGeneration ||
			observed.Marker.IncarnationID != result.Target.IncarnationID ||
			observed.ConfigurationDigest != result.ConfigurationDigest ||
			observed.ArtifactSetDigest != artifacts.Digest {
			return fmt.Errorf("%w: restored Native Provider artifact differs from inventory", ErrConflict)
		}
		return nil
	}
	return fmt.Errorf("%w: restored Native Provider artifact has no inventory target", ErrConflict)
}
