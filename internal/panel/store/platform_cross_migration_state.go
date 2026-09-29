package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// CrossMigrationPlan reads the durable cross-Provider coordinator fact.
func (s *Platform) CrossMigrationPlan(ctx context.Context,
	operationID domain.OperationID) (CrossMigrationPlan, error) {
	return loadCrossMigrationPlan(ctx, s.db, operationID)
}

func loadCrossMigrationPlan(ctx context.Context, queryer sqlQueryer,
	operationID domain.OperationID) (CrossMigrationPlan, error) {
	var plan CrossMigrationPlan
	var currentRaw, destinationRaw, osRaw, sourceConfigRaw, disksRaw, nvramRaw string
	var nativeDestinationRaw, pveDestinationRaw, nativeConfigRaw, sourceVolumesRaw, sourceRaw string
	var destinationResultRaw string
	err := queryer.QueryRowContext(ctx, `SELECT migration.operation_id,
		migration.source_provider_id, migration.destination_provider_id,
		migration.source_host_id, migration.destination_host_id,
		migration.current_generation, migration.destination_generation,
		migration.current_target_json, migration.destination_target_json,
		migration.os_json, migration.native_source_config_json, migration.disks_json,
		migration.nvram_json, migration.native_destination_json, migration.pve_destination_json,
		migration.destination_native_config_json, migration.source_native_volumes_json,
		migration.source_result_json, migration.destination_result_json, migration.source_operation_id,
		migration.destination_prepare_operation_id, migration.destination_activate_operation_id,
		COALESCE(migration.active_transfer_id, ''), migration.transfer_index,
		migration.destination_revision, migration.preserve_ip, migration.phase,
		migration.outcome, migration.error_code, source.installation_id,
		destination.installation_id, destination.data_plane_address
		FROM cross_provider_migrations migration
		JOIN hosts source ON source.id = migration.source_host_id
		JOIN hosts destination ON destination.id = migration.destination_host_id
		WHERE migration.operation_id = ?`, operationID).Scan(&plan.OperationID,
		&plan.SourceProviderID, &plan.DestinationProviderID, &plan.SourceHostID,
		&plan.DestinationHostID, &plan.CurrentGeneration, &plan.DestinationGeneration,
		&currentRaw, &destinationRaw, &osRaw, &sourceConfigRaw, &disksRaw, &nvramRaw,
		&nativeDestinationRaw, &pveDestinationRaw, &nativeConfigRaw, &sourceVolumesRaw,
		&sourceRaw, &destinationResultRaw, &plan.SourceOperationID, &plan.DestinationPrepareOperationID,
		&plan.DestinationActivateOperationID,
		&plan.ActiveTransferID, &plan.TransferIndex,
		&plan.DestinationRevision,
		&plan.PreserveIP, &plan.Phase, &plan.Outcome,
		&plan.ErrorCode, &plan.SourceInstallation, &plan.DestinationInstallation,
		&plan.DestinationDataAddress)
	if errorsIsNoRows(err) {
		return CrossMigrationPlan{}, ErrNotFound
	}
	if err != nil {
		return CrossMigrationPlan{}, err
	}
	if json.Unmarshal([]byte(currentRaw), &plan.CurrentTarget) != nil ||
		json.Unmarshal([]byte(osRaw), &plan.OS) != nil ||
		json.Unmarshal([]byte(disksRaw), &plan.Disks) != nil ||
		json.Unmarshal([]byte(sourceVolumesRaw), &plan.SourceNativeVolumes) != nil ||
		plan.CurrentTarget.Validate() != nil || plan.OS.Validate() != nil ||
		plan.CurrentGeneration == 0 || plan.DestinationGeneration != plan.CurrentGeneration+1 ||
		len(plan.Disks) == 0 || len(plan.Disks) > 32 {
		return CrossMigrationPlan{}, fmt.Errorf("stored cross-Provider migration plan is invalid")
	}
	if destinationRaw != "null" {
		var target nodeproto.ServerTarget
		if json.Unmarshal([]byte(destinationRaw), &target) != nil || target.Validate() != nil {
			return CrossMigrationPlan{}, fmt.Errorf("stored cross-Provider destination target is invalid")
		}
		plan.DestinationTarget = &target
	}
	if sourceConfigRaw != "null" {
		var config domain.NativeConfig
		if json.Unmarshal([]byte(sourceConfigRaw), &config) != nil || config.Validate() != nil {
			return CrossMigrationPlan{}, fmt.Errorf("stored cross-Provider source configuration is invalid")
		}
		plan.NativeSourceConfig = &config
	}
	if nvramRaw != "null" {
		var nvram nodeproto.CrossMigrationNVRAM
		if json.Unmarshal([]byte(nvramRaw), &nvram) != nil {
			return CrossMigrationPlan{}, fmt.Errorf("stored cross-Provider NVRAM plan is invalid")
		}
		plan.NVRAM = &nvram
	}
	if nativeDestinationRaw != "null" {
		var destination nodeproto.CrossNativeDestination
		if json.Unmarshal([]byte(nativeDestinationRaw), &destination) != nil {
			return CrossMigrationPlan{}, fmt.Errorf("stored Native migration destination is invalid")
		}
		plan.NativeDestination = &destination
	}
	if pveDestinationRaw != "null" {
		var destination nodeproto.CrossPVEDestination
		if json.Unmarshal([]byte(pveDestinationRaw), &destination) != nil {
			return CrossMigrationPlan{}, fmt.Errorf("stored PVE migration destination is invalid")
		}
		plan.PVEDestination = &destination
	}
	if (plan.NativeDestination == nil) == (plan.PVEDestination == nil) {
		return CrossMigrationPlan{}, fmt.Errorf("stored cross-Provider destination is ambiguous")
	}
	if nativeConfigRaw != "null" {
		var config domain.NativeConfig
		if json.Unmarshal([]byte(nativeConfigRaw), &config) != nil || config.Validate() != nil {
			return CrossMigrationPlan{}, fmt.Errorf("stored cross-Provider Native target configuration is invalid")
		}
		plan.DestinationNativeConfig = &config
	}
	if sourceRaw != "null" {
		var source nodeproto.CrossMigrationSourceResult
		if json.Unmarshal([]byte(sourceRaw), &source) != nil || source.Validate() != nil {
			return CrossMigrationPlan{}, fmt.Errorf("stored cross-Provider source result is invalid")
		}
		plan.SourceResult = &source
	}
	if destinationResultRaw != "null" {
		var destination nodeproto.CrossMigrationEndpointResult
		if json.Unmarshal([]byte(destinationResultRaw), &destination) != nil || destination.Validate() != nil {
			return CrossMigrationPlan{}, fmt.Errorf("stored cross-Provider destination result is invalid")
		}
		plan.DestinationResult = &destination
	}
	return plan, nil
}

// SetCrossMigrationPVETarget binds the allocator-selected VMID to the already
// reserved replacement incarnation before the first Provider write.
func (s *Platform) SetCrossMigrationPVETarget(ctx context.Context,
	operationID domain.OperationID, vmid uint32) error {
	return s.Write(ctx, func(tx *PlatformTx) error {
		current, err := loadCrossMigrationPlan(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		operation, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		reserved, exists, err := tx.reservedPVEVMID(ctx, operationID)
		if err != nil {
			return err
		}
		if operation.State != domain.OperationStateQueued || current.Phase != CrossMigrationReserved ||
			current.PVEDestination == nil || current.NativeDestination != nil || !exists || reserved != vmid {
			return fmt.Errorf("%w: PVE cross-migration target is not reservable", ErrConflict)
		}
		intent, err := tx.getBindingIntent(ctx, operationID)
		if err != nil {
			return err
		}
		target := nodeproto.ServerTarget{ServerID: current.CurrentTarget.ServerID,
			IncarnationID: intent.IncarnationID,
			PVE:           &domain.PVEBindingRef{GuestType: domain.PVEGuestTypeQEMU, VMID: vmid}}
		if target.Validate() != nil {
			return fmt.Errorf("stored PVE cross-migration target is invalid")
		}
		raw, _ := json.Marshal(target)
		result, err := tx.rw.ExecContext(ctx, `UPDATE cross_provider_migrations
			SET destination_target_json = ?, updated_at = ?
			WHERE operation_id = ? AND phase = 'reserved' AND destination_target_json = 'null'::jsonb`,
			string(raw), databaseTime(tx.now), operationID)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			if current.DestinationTarget != nil && sameCrossMigrationTarget(*current.DestinationTarget, target) {
				return nil
			}
			return fmt.Errorf("%w: PVE cross-migration target changed", ErrConflict)
		}
		return nil
	})
}

// StartCrossMigration starts the durable parent only after both endpoint
// identities, address leases, storage and capacity have been fixed.
func (s *Platform) StartCrossMigration(ctx context.Context,
	operationID domain.OperationID) error {
	return s.Write(ctx, func(tx *PlatformTx) error {
		current, err := loadCrossMigrationPlan(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		if current.DestinationTarget == nil {
			return fmt.Errorf("%w: cross-Provider destination identity is unavailable", ErrConflict)
		}
		operation, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		if operation.State == domain.OperationStateQueued {
			if _, err := tx.StartOperation(ctx, operationID, string(CrossMigrationSourcePreparing)); err != nil {
				return err
			}
		}
		if _, err := tx.rw.ExecContext(ctx, `UPDATE cross_provider_migrations SET
			phase = 'source_preparing', updated_at = ? WHERE operation_id = ? AND phase = 'reserved'`,
			databaseTime(tx.now), operationID); err != nil {
			return dbError(err)
		}
		return nil
	})
}

func (s *Platform) CrossMigrationSourceRequest(ctx context.Context,
	operationID domain.OperationID) (nodeproto.CrossMigrationSourceRequest, error) {
	var request nodeproto.CrossMigrationSourceRequest
	err := s.Write(ctx, func(tx *PlatformTx) error {
		plan, err := loadCrossMigrationPlan(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		if plan.DestinationTarget == nil || plan.Phase != CrossMigrationSourcePreparing {
			return fmt.Errorf("%w: cross-Provider source is not ready", ErrConflict)
		}
		operation, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		var selected domain.MigrateServerIntent
		if json.Unmarshal(operation.Input, &selected) != nil || selected.Mode != domain.MigrationCold {
			return fmt.Errorf("stored cross-Provider migration selection is invalid")
		}
		request = nodeproto.CrossMigrationSourceRequest{
			Operation: nodeproto.OperationMeta{OperationID: plan.SourceOperationID,
				BindingGeneration: plan.DestinationGeneration},
			ParentOperationID: operationID, CurrentTarget: plan.CurrentTarget,
			CurrentGeneration: plan.CurrentGeneration, ReplacementTarget: *plan.DestinationTarget,
			ExpectedRevision: selected.ExpectedRevision, OS: plan.OS,
			NativeConfiguration: plan.NativeSourceConfig, Disks: slices.Clone(plan.Disks),
			NVRAM: cloneCrossNVRAM(plan.NVRAM),
		}
		request.Initialization, err = crossMigrationInitialization(plan)
		if err != nil {
			return err
		}
		digest, err := nodeproto.CrossMigrationSourceInputDigest(request)
		if err != nil {
			return err
		}
		request.Operation.InputDigest = digest
		return nil
	})
	return request, err
}

func cloneCrossNVRAM(value *nodeproto.CrossMigrationNVRAM) *nodeproto.CrossMigrationNVRAM {
	if value == nil {
		return nil
	}
	clone := *value
	return &clone
}

func (s *Platform) RecordCrossMigrationSource(ctx context.Context,
	operationID domain.OperationID, result nodeproto.CrossMigrationSourceResult) error {
	return s.Write(ctx, func(tx *PlatformTx) error {
		current, err := loadCrossMigrationPlan(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		if result.Validate() != nil || result.ParentOperationID != operationID ||
			!sameCrossMigrationTarget(result.CurrentTarget, current.CurrentTarget) ||
			current.DestinationTarget == nil ||
			!sameCrossMigrationTarget(result.ReplacementTarget, *current.DestinationTarget) ||
			result.CurrentGeneration != current.CurrentGeneration ||
			!sameCrossMigrationDiskIdentities(current.Disks, result.Disks) || !sameCrossInitialization(current, result.Initialization) {
			return fmt.Errorf("%w: cross-Provider source result differs from its plan", ErrConflict)
		}
		if current.Phase == CrossMigrationSourceStopped && current.SourceResult != nil {
			return nil
		}
		if current.Phase != CrossMigrationSourcePreparing {
			return fmt.Errorf("%w: cross-Provider source phase changed", ErrConflict)
		}
		var destinationConfigRaw any = "null"
		if current.NativeDestination != nil {
			config, err := crossMigrationNativeConfig(result, *current.NativeDestination,
				current.DestinationActivateOperationID, current.DestinationGeneration)
			if err != nil {
				return err
			}
			raw, _ := json.Marshal(config)
			destinationConfigRaw = string(raw)
		}
		raw, _ := json.Marshal(result)
		updated, err := tx.rw.ExecContext(ctx, `UPDATE cross_provider_migrations SET
			source_result_json = ?, destination_native_config_json = ?,
			phase = 'source_stopped', outcome = 'source_current', updated_at = ?
			WHERE operation_id = ? AND phase = 'source_preparing'`, string(raw),
			destinationConfigRaw, databaseTime(tx.now), operationID)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(updated); err != nil {
			return fmt.Errorf("%w: cross-Provider source phase changed", ErrConflict)
		}
		return tx.RecordOperationProgress(ctx, operationID,
			string(CrossMigrationSourceStopped), "")
	})
}

func crossMigrationNativeConfig(source nodeproto.CrossMigrationSourceResult,
	destination nodeproto.CrossNativeDestination, childID domain.OperationID,
	generation uint64) (domain.NativeConfig, error) {
	disks := slices.Clone(source.Disks)
	slices.SortFunc(disks, func(left, right nodeproto.CrossMigrationDisk) int {
		return int(left.DeviceIndex) - int(right.DeviceIndex)
	})
	var system nodeproto.NativeProvisionVolume
	data := make([]nodeproto.NativeProvisionVolume, 0, len(disks)-1)
	for _, disk := range disks {
		if disk.NativeDestination == nil {
			return domain.NativeConfig{}, fmt.Errorf("stored Native migration Volume target is absent")
		}
		if disk.Role == "system" {
			system = *disk.NativeDestination
		} else {
			data = append(data, *disk.NativeDestination)
		}
	}
	config := source.Configuration
	request := nodeproto.NativeProvisionRequest{
		Operation: nodeproto.OperationMeta{OperationID: childID, BindingGeneration: generation},
		Target:    source.ReplacementTarget,
		Source: nodeproto.NativeProvisionSource{Location: system.Location,
			ObjectPath: system.ObjectPath, Format: system.Format},
		SystemVolume: system, DataVolumes: data, CloudInitVolume: destination.CloudInitVolume,
		Name: config.Name, Description: config.Description, Tags: slices.Clone(config.Tags),
		Architecture: config.Architecture, Machine: destination.Machine, VCPUs: config.VCPUs,
		MemoryBytes: config.MemoryBytes, CPUType: config.CPUType, OS: config.OS,
		Hardware: config.Hardware, BootOrder: []domain.NativeBootDevice{domain.NativeBootSystemDisk},
		OnBoot: config.OnBoot, GuestAgent: config.GuestAgent, NICs: slices.Clone(destination.NICs),
		Imported: true,
	}
	return request.CanonicalConfig()
}

func sameCrossMigrationDiskIdentities(planned, observed []nodeproto.CrossMigrationDisk) bool {
	if len(planned) != len(observed) {
		return false
	}
	bySource := make(map[string]nodeproto.CrossMigrationDisk, len(planned))
	for _, disk := range planned {
		bySource[disk.SourceVolumeID] = disk
	}
	for _, disk := range observed {
		want, ok := bySource[disk.SourceVolumeID]
		if !ok || disk.DestinationVolumeID != want.DestinationVolumeID || disk.Role != want.Role ||
			disk.DeviceIndex != want.DeviceIndex || disk.Format != want.Format ||
			disk.SizeBytes != want.SizeBytes || disk.PVEBackendObjectID != want.PVEBackendObjectID ||
			!reflect.DeepEqual(disk.Source, want.Source) || !reflect.DeepEqual(disk.Destination, want.Destination) ||
			!sameNativeProvisionVolume(disk.NativeDestination, want.NativeDestination) {
			return false
		}
	}
	return true
}

func sameNativeProvisionVolume(left, right *nodeproto.NativeProvisionVolume) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	leftValue, rightValue := *left, *right
	leftValue.QoS, rightValue.QoS = domain.BlockIOPolicy{}, domain.BlockIOPolicy{}
	return leftValue == rightValue
}

func sameCrossMigrationTarget(left, right nodeproto.ServerTarget) bool {
	return left.ServerID == right.ServerID && left.IncarnationID == right.IncarnationID &&
		(left.PVE == nil) == (right.PVE == nil) && (left.Native == nil) == (right.Native == nil) &&
		(left.PVE == nil || *left.PVE == *right.PVE) &&
		(left.Native == nil || *left.Native == *right.Native)
}

// AdvanceCrossMigration records coordinator-only transitions between endpoint
// side effects.
func (s *Platform) AdvanceCrossMigration(ctx context.Context, operationID domain.OperationID,
	expected, next CrossMigrationPhase, outcome nodeproto.NativeMigrationOutcome) error {
	return s.Write(ctx, func(tx *PlatformTx) error {
		updated, err := tx.rw.ExecContext(ctx, `UPDATE cross_provider_migrations SET
			phase = ?, outcome = ?, updated_at = ? WHERE operation_id = ? AND phase = ?`,
			next, outcome, databaseTime(tx.now), operationID, expected)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(updated); err != nil {
			current, loadErr := loadCrossMigrationPlan(ctx, tx.rw, operationID)
			if loadErr != nil {
				return loadErr
			}
			if current.Phase == next {
				return nil
			}
			return fmt.Errorf("%w: cross-Provider migration phase changed", ErrConflict)
		}
		return tx.RecordOperationProgress(ctx, operationID, string(next), "")
	})
}

func (s *Platform) CrossMigrationDestinationRequest(ctx context.Context,
	operationID domain.OperationID, method nodeproto.Method) (nodeproto.CrossMigrationDestinationRequest, error) {
	var request nodeproto.CrossMigrationDestinationRequest
	err := s.Write(ctx, func(tx *PlatformTx) error {
		plan, err := loadCrossMigrationPlan(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		expected := CrossMigrationDestinationPreparing
		childID := plan.DestinationPrepareOperationID
		if method == nodeproto.MethodCrossMigrationDestinationActivate {
			expected, childID = CrossMigrationDestinationActivating, plan.DestinationActivateOperationID
		} else if method != nodeproto.MethodCrossMigrationDestinationPrepare {
			return fmt.Errorf("%w: cross-Provider destination method is invalid", ErrInvalid)
		}
		if plan.Phase != expected || plan.SourceResult == nil {
			return fmt.Errorf("%w: cross-Provider destination is not ready", ErrConflict)
		}
		request = nodeproto.CrossMigrationDestinationRequest{
			Operation: nodeproto.OperationMeta{OperationID: childID,
				BindingGeneration: plan.DestinationGeneration},
			Source: *plan.SourceResult, Native: cloneCrossNativeDestination(plan.NativeDestination),
			PVE: cloneCrossPVEDestination(plan.PVEDestination),
		}
		if method == nodeproto.MethodCrossMigrationDestinationActivate && request.Native != nil {
			if plan.NativeDestination.NativePolicy != nil {
				policy := *plan.NativeDestination.NativePolicy
				request.Native.NativePolicy = &policy
			} else {
				host, err := tx.GetHost(ctx, plan.DestinationHostID)
				if err != nil {
					return err
				}
				generation, policies, err := tx.nativeNICPolicySnapshot(ctx,
					plan.DestinationHostID, operationID, plan.CurrentTarget.ServerID)
				if err != nil {
					return err
				}
				if len(policies) == 0 {
					return fmt.Errorf("%w: assemble cross-Provider Native NIC policy", ErrConflict)
				}
				policy := nodeproto.NICPolicySnapshot{HostID: host.ID,
					InstallationID: host.InstallationID, Generation: generation,
					Revision: policyRevision("cross-migration", operationID, generation), Policies: policies}
				request.Native.NativePolicy = &policy
				stored := *plan.NativeDestination
				stored.NativePolicy = &policy
				raw, marshalErr := json.Marshal(stored)
				if marshalErr != nil || len(raw) > 8<<20 {
					return fmt.Errorf("encode cross-Provider Native NIC policy")
				}
				updated, updateErr := tx.rw.ExecContext(ctx, `UPDATE cross_provider_migrations
					SET native_destination_json = ?, updated_at = ?
					WHERE operation_id = ? AND phase = 'destination_activating'
					  AND native_destination_json -> 'native_policy' IS NULL`,
					string(raw), databaseTime(tx.now), operationID)
				if updateErr != nil {
					return dbError(updateErr)
				}
				if err := requireChanged(updated); err != nil {
					return fmt.Errorf("%w: cross-Provider Native NIC policy changed", ErrConflict)
				}
			}
		}
		digest, err := nodeproto.CrossMigrationDestinationInputDigest(method, request)
		if err != nil {
			return err
		}
		request.Operation.InputDigest = digest
		return nil
	})
	return request, err
}

func cloneCrossNativeDestination(value *nodeproto.CrossNativeDestination) *nodeproto.CrossNativeDestination {
	if value == nil {
		return nil
	}
	clone := *value
	clone.NICs = slices.Clone(value.NICs)
	clone.NativePolicy = nil
	return &clone
}

func cloneCrossPVEDestination(value *nodeproto.CrossPVEDestination) *nodeproto.CrossPVEDestination {
	if value == nil {
		return nil
	}
	clone := *value
	clone.NICs = slices.Clone(value.NICs)
	return &clone
}

func (s *Platform) RecordCrossMigrationDestination(ctx context.Context,
	operationID domain.OperationID, result nodeproto.CrossMigrationEndpointResult,
	activate bool) error {
	return s.Write(ctx, func(tx *PlatformTx) error {
		current, err := loadCrossMigrationPlan(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		expected, next := CrossMigrationDestinationPreparing, CrossMigrationDestinationStaged
		if activate {
			expected, next = CrossMigrationDestinationActivating, CrossMigrationDestinationReady
		}
		if result.Validate() != nil || result.ParentOperationID != operationID ||
			current.DestinationTarget == nil ||
			!sameCrossMigrationTarget(result.Target, *current.DestinationTarget) ||
			result.Generation != current.DestinationGeneration ||
			(!activate && !result.Staged) ||
			activate && !result.Running && !result.Staged ||
			activate && current.NativeDestination != nil &&
				(result.NativeProvision == nil || result.NativeProvision.Validate() != nil) ||
			activate && current.PVEDestination != nil &&
				(result.PVEProvision == nil || result.PVEProvision.Validate() != nil) {
			return fmt.Errorf("%w: cross-Provider destination result differs from its plan", ErrConflict)
		}
		raw := "null"
		if activate {
			encoded, err := json.Marshal(result)
			if err != nil {
				return err
			}
			raw = string(encoded)
		}
		outcome := nodeproto.NativeMigrationDestinationStaged
		if result.Running {
			outcome = nodeproto.NativeMigrationDestinationRunning
		}
		updated, err := tx.rw.ExecContext(ctx, `UPDATE cross_provider_migrations SET
			phase = ?, outcome = ?, destination_revision = ?, destination_result_json = ?, updated_at = ?
			WHERE operation_id = ? AND phase = ?`, next, outcome,
			result.ConfigurationDigest, raw, databaseTime(tx.now), operationID, expected)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(updated); err != nil {
			if current.Phase == next {
				return nil
			}
			return fmt.Errorf("%w: cross-Provider destination phase changed", ErrConflict)
		}
		return tx.RecordOperationProgress(ctx, operationID, string(next), "")
	})
}

type crossMigrationTransferObject struct {
	Manifest    domain.ObjectManifest
	Source      nodeproto.DataTransferObject
	Destination nodeproto.DataTransferObject
}

func crossMigrationTransferObjects(source nodeproto.CrossMigrationSourceResult) []crossMigrationTransferObject {
	objects := make([]crossMigrationTransferObject, 0, len(source.Disks)+1)
	for _, disk := range source.Disks {
		objects = append(objects, crossMigrationTransferObject{Manifest: disk.Manifest,
			Source: disk.Source, Destination: disk.Destination})
	}
	if source.NVRAM != nil {
		objects = append(objects, crossMigrationTransferObject{Manifest: source.NVRAM.Manifest,
			Source: source.NVRAM.Source, Destination: source.NVRAM.Destination})
	}
	objects = append(objects, crossMigrationTransferObject{Manifest: source.Initialization.Manifest,
		Source: source.Initialization.Source, Destination: source.Initialization.Destination})
	return objects
}

func (s *Platform) CreateCrossMigrationTransfer(ctx context.Context,
	operationID domain.OperationID) (domain.DataTransfer, nodeproto.DataTransferObject,
	nodeproto.DataTransferObject, bool, error) {
	var transfer domain.DataTransfer
	var sourceObject, destinationObject nodeproto.DataTransferObject
	var complete bool
	err := s.Write(ctx, func(tx *PlatformTx) error {
		plan, err := loadCrossMigrationPlan(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		if plan.SourceResult == nil || plan.Phase != CrossMigrationDestinationStaged &&
			plan.Phase != CrossMigrationTransferring {
			return fmt.Errorf("%w: cross-Provider migration is not ready to transfer", ErrConflict)
		}
		objects := crossMigrationTransferObjects(*plan.SourceResult)
		if plan.TransferIndex >= len(objects) {
			complete = true
			return nil
		}
		selected := objects[plan.TransferIndex]
		if plan.ActiveTransferID != "" {
			transfer, err = tx.GetDataTransfer(ctx, plan.ActiveTransferID)
			if err != nil {
				return err
			}
		} else {
			transfer, err = tx.CreateDataTransfer(ctx, operationID, domain.DataTransferColdMigration,
				domain.DataTransferEndpoint{Kind: domain.DataTransferEndpointHost,
					ID: strconv.FormatInt(int64(plan.SourceHostID), 10)},
				domain.DataTransferEndpoint{Kind: domain.DataTransferEndpointHost,
					ID: strconv.FormatInt(int64(plan.DestinationHostID), 10)},
				selected.Manifest, tx.now.Add(2*time.Hour))
			if err != nil {
				return err
			}
			if _, err := tx.rw.ExecContext(ctx, `UPDATE cross_provider_migrations SET
				active_transfer_id = ?, phase = 'transferring', updated_at = ?
				WHERE operation_id = ? AND phase = 'destination_staged' AND active_transfer_id IS NULL`,
				transfer.ID, databaseTime(tx.now), operationID); err != nil {
				return dbError(err)
			}
		}
		sourceObject, destinationObject = selected.Source, selected.Destination
		return nil
	})
	return transfer, sourceObject, destinationObject, complete, err
}

func (s *Platform) CompleteCrossMigrationTransfer(ctx context.Context,
	operationID domain.OperationID, id domain.DataTransferID) error {
	return s.Write(ctx, func(tx *PlatformTx) error {
		transfer, err := tx.GetDataTransfer(ctx, id)
		if err != nil {
			return err
		}
		if transfer.OperationID != operationID || transfer.State != domain.DataTransferStateSucceeded {
			return fmt.Errorf("%w: cross-Provider migration transfer is not complete", ErrConflict)
		}
		updated, err := tx.rw.ExecContext(ctx, `UPDATE cross_provider_migrations SET
			active_transfer_id = NULL, transfer_index = transfer_index + 1,
			phase = 'destination_staged', updated_at = ?
			WHERE operation_id = ? AND active_transfer_id = ? AND phase = 'transferring'`,
			databaseTime(tx.now), operationID, id)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(updated); err != nil {
			return fmt.Errorf("%w: cross-Provider transfer phase changed", ErrConflict)
		}
		return nil
	})
}

// CompleteCrossMigrationBinding switches the stable platform identity after
// fresh inventory proves the exact replacement incarnation. A fully staged,
// stopped destination is valid when the single automatic start did not succeed.
func (s *Platform) CompleteCrossMigrationBinding(ctx context.Context,
	operationID domain.OperationID, endpoint nodeproto.CrossMigrationEndpointResult,
	inventory InventorySnapshot) (domain.ServerBinding, error) {
	var binding domain.ServerBinding
	err := s.Write(ctx, func(tx *PlatformTx) error {
		plan, err := loadCrossMigrationPlan(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		if plan.SourceResult == nil || plan.DestinationTarget == nil ||
			plan.Phase != CrossMigrationDestinationReady || endpoint.Validate() != nil ||
			(!endpoint.Running && !endpoint.Staged) ||
			endpoint.ParentOperationID != operationID ||
			!sameCrossMigrationTarget(endpoint.Target, *plan.DestinationTarget) ||
			endpoint.Generation != plan.DestinationGeneration || endpoint.ConfigurationDigest == "" ||
			endpoint.ConfigurationDigest != plan.DestinationRevision ||
			endpoint.Target.Native != nil &&
				(endpoint.NativeProvision == nil || endpoint.NativeProvision.Validate() != nil) ||
			endpoint.Target.PVE != nil &&
				(endpoint.PVEProvision == nil || endpoint.PVEProvision.Validate() != nil) ||
			inventory.CapturedAt.IsZero() || inventory.CapturedAt.After(tx.now.Add(time.Minute)) {
			return fmt.Errorf("%w: cross-Provider destination proof is invalid", ErrConflict)
		}
		operation, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		if operation.State != domain.OperationStateRunning &&
			operation.State != domain.OperationStateUncertain {
			return fmt.Errorf("%w: cross-Provider migration Operation is not running", ErrConflict)
		}
		intent, err := tx.getBindingIntent(ctx, operationID)
		if err != nil {
			return err
		}
		current, err := tx.CurrentBinding(ctx, plan.CurrentTarget.ServerID)
		if err != nil {
			return err
		}
		if current.Generation != plan.CurrentGeneration ||
			!sameCrossMigrationTarget(crossMigrationServerTarget(current), plan.CurrentTarget) {
			return fmt.Errorf("%w: cross-Provider source Binding changed", ErrConflict)
		}
		inventoryID, capturedAt, err := tx.reconcileCrossMigrationInventory(ctx,
			plan, intent, endpoint, inventory)
		if err != nil {
			return err
		}
		if err := tx.CloseCurrentBinding(ctx, current.ServerID, current.Generation,
			current.IncarnationID, capturedAt); err != nil {
			return err
		}
		if current.PVE != nil {
			if _, err := tx.rw.ExecContext(ctx, `UPDATE backend_inventory SET classification = 'unclaimed'
				WHERE provider_id = ? AND host_id = ? AND backend_kind = ? AND backend_ref = ?
				  AND classification IN ('bound', 'drift')`, plan.SourceProviderID, plan.SourceHostID,
				bindingKind(current), bindingBackendRef(current)); err != nil {
				return dbError(err)
			}
		} else if _, err := tx.rw.ExecContext(ctx, `UPDATE backend_inventory SET classification = 'unclaimed'
			WHERE provider_id = ? AND host_id = ? AND marker_server_id = ?
			  AND marker_generation = ? AND marker_incarnation_id = ? AND classification = 'bound'`,
			plan.SourceProviderID, plan.SourceHostID, current.ServerID,
			current.Generation, current.IncarnationID); err != nil {
			return dbError(err)
		}
		bindingID, err := newID("binding")
		if err != nil {
			return err
		}
		candidate := domain.ServerBinding{ID: bindingID, ServerID: intent.ServerID,
			ProviderID: intent.ProviderID, HostID: intent.HostID, Generation: intent.Generation,
			IncarnationID: intent.IncarnationID, PVE: endpoint.Target.PVE,
			Native: endpoint.Target.Native, BoundAt: capturedAt}
		updatedKind, err := tx.rw.ExecContext(ctx, `UPDATE servers SET kind = ?, updated_at = ?
			WHERE id = ? AND kind = ?`, bindingKind(candidate), databaseTime(tx.now),
			current.ServerID, bindingKind(current))
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(updatedKind); err != nil {
			return fmt.Errorf("%w: cross-Provider source Server kind changed", ErrConflict)
		}
		binding, err = tx.BindServerFromInventory(ctx, BindingClaim{OperationID: operationID,
			InventoryID: inventoryID, Binding: candidate})
		if err != nil {
			return err
		}
		if err := tx.switchCrossMigrationResources(ctx, operationID, plan, endpoint); err != nil {
			return err
		}
		completion := ProvisioningCompletion{OperationID: operationID}
		if endpoint.Target.PVE != nil {
			completion.PVEVMID = endpoint.Target.PVE.VMID
		} else {
			completion.NativeDomainUUID = endpoint.Target.Native.DomainUUID
		}
		if err := tx.bindIntentAndAllocation(ctx, intent, binding.ID, completion); err != nil {
			return err
		}
		if err := tx.RecordObservedServer(ctx, domain.ObservedServer{ServerID: intent.ServerID,
			BindingGeneration: intent.Generation, Power: endpoint.Power,
			ProviderRevision: endpoint.ConfigurationDigest, ObservedAt: capturedAt},
			ObservedResources{Name: plan.SourceResult.Configuration.Name,
				VCPUs:       plan.SourceResult.Configuration.VCPUs,
				MemoryBytes: plan.SourceResult.Configuration.MemoryBytes}); err != nil {
			return err
		}
		if endpoint.NativeProvision != nil {
			if err := tx.commitCrossMigrationNativeConfig(ctx, operation, plan,
				*endpoint.NativeProvision); err != nil {
				return err
			}
		}
		updated, err := tx.rw.ExecContext(ctx, `UPDATE cross_provider_migrations SET
			phase = 'binding_switched', outcome = ?, updated_at = ?
			WHERE operation_id = ? AND phase = 'destination_ready'`, endpointOutcome(endpoint),
			databaseTime(tx.now), operationID)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(updated); err != nil {
			return fmt.Errorf("%w: cross-Provider binding phase changed", ErrConflict)
		}
		before, _ := json.Marshal(map[string]any{"provider_id": current.ProviderID,
			"host_id": current.HostID, "generation": current.Generation})
		after, _ := json.Marshal(map[string]any{"provider_id": binding.ProviderID,
			"host_id": binding.HostID, "generation": binding.Generation,
			"preserve_ip": plan.PreserveIP})
		_, err = tx.appendAudit(ctx, AuditCreate{RequestID: "operation:" + string(operationID),
			Actor: operation.Actor, Action: "server.binding.migrate.cross_provider",
			Resource:    domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(intent.ServerID)},
			OperationID: operationID, ProviderID: intent.ProviderID, HostID: binding.HostID,
			ServerID: intent.ServerID, BindingGeneration: binding.Generation,
			Before: before, After: after, Result: domain.AuditSucceeded})
		return err
	})
	return binding, err
}

func (tx *PlatformTx) reconcileCrossMigrationInventory(ctx context.Context, plan CrossMigrationPlan,
	intent domain.BindingIntent, endpoint nodeproto.CrossMigrationEndpointResult,
	inventory InventorySnapshot) (string, time.Time, error) {
	if endpoint.Target.PVE != nil {
		if inventory.Profile != domain.NodeProfilePVE || inventory.PVE == nil {
			return "", time.Time{}, fmt.Errorf("%w: PVE destination inventory is invalid", ErrConflict)
		}
		if err := tx.ReconcilePVEInventorySnapshot(ctx, intent.ProviderID, intent.HostID,
			plan.DestinationInstallation, inventory.CapturedAt, *inventory.PVE, inventory.Bindings); err != nil {
			return "", time.Time{}, err
		}
	} else {
		if inventory.Profile != domain.NodeProfileNativeQEMU || inventory.Native == nil {
			return "", time.Time{}, fmt.Errorf("%w: Native destination inventory is invalid", ErrConflict)
		}
		if err := tx.ReconcileNativeInventorySnapshot(ctx, intent.ProviderID, intent.HostID,
			plan.DestinationInstallation, inventory.CapturedAt, *inventory.Native); err != nil {
			return "", time.Time{}, err
		}
	}
	backendRef := ""
	if endpoint.Target.PVE != nil {
		backendRef = pveBackendRef(endpoint.Target.PVE.GuestType, endpoint.Target.PVE.VMID)
	} else {
		backendRef = endpoint.Target.Native.DomainUUID
	}
	var id string
	var observedAtRaw time.Time
	var classification domain.BackendClassification
	query := `SELECT id, observed_at, classification FROM backend_inventory
		WHERE provider_id = ? AND host_id = ? AND backend_kind = ? AND backend_ref = ?
		  AND template = FALSE`
	arguments := []any{intent.ProviderID, intent.HostID, intent.BackendKind, backendRef}
	if endpoint.Target.Native != nil {
		query += ` AND marker_server_id = ? AND marker_generation = ?
		  AND marker_incarnation_id = ? AND config_revision = ?`
		arguments = append(arguments, intent.ServerID, intent.Generation, intent.IncarnationID,
			endpoint.ConfigurationDigest)
	}
	err := tx.rw.QueryRowContext(ctx, query, arguments...).Scan(&id, &observedAtRaw, &classification)
	if err != nil {
		if errorsIsNoRows(err) {
			return "", time.Time{}, fmt.Errorf("%w: exact cross-Provider destination is absent from inventory", ErrConflict)
		}
		return "", time.Time{}, err
	}
	observedAt, err := readTime(observedAtRaw)
	if err != nil {
		return "", time.Time{}, err
	}
	if !observedAt.Equal(databaseTime(inventory.CapturedAt)) ||
		classification != domain.BackendUnclaimed {
		return "", time.Time{}, fmt.Errorf("%w: cross-Provider destination inventory is stale", ErrConflict)
	}
	return id, observedAt, nil
}

func (tx *PlatformTx) switchCrossMigrationResources(ctx context.Context,
	operationID domain.OperationID, plan CrossMigrationPlan,
	endpoint nodeproto.CrossMigrationEndpointResult) error {
	now := databaseTime(tx.now)
	released, err := tx.rw.ExecContext(ctx, `UPDATE resource_reservations SET state = 'released',
		updated_at = ?, released_at = ? WHERE server_id = ? AND host_id = ?
		  AND operation_id <> ? AND state IN ('allocated', 'uncertain')`, now, now,
		plan.CurrentTarget.ServerID, plan.SourceHostID, operationID)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(released); err != nil {
		return fmt.Errorf("%w: cross-Provider source compute allocation is unavailable", ErrConflict)
	}
	allocated, err := tx.rw.ExecContext(ctx, `UPDATE resource_reservations SET state = 'allocated',
		updated_at = ? WHERE operation_id = ? AND server_id = ? AND host_id = ?
		  AND state IN ('reserved', 'uncertain')`, now, operationID,
		plan.CurrentTarget.ServerID, plan.DestinationHostID)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(allocated); err != nil {
		return fmt.Errorf("%w: cross-Provider destination compute reservation is unavailable", ErrConflict)
	}
	rows, err := tx.rw.QueryContext(ctx, `SELECT nic_id, source_network_id, destination_network_id
		FROM cross_provider_migration_nics WHERE operation_id = ? ORDER BY nic_id`, operationID)
	if err != nil {
		return err
	}
	type mapping struct {
		nic                 domain.NICID
		source, destination domain.NetworkID
	}
	var mappings []mapping
	for rows.Next() {
		var item mapping
		if err := rows.Scan(&item.nic, &item.source, &item.destination); err != nil {
			_ = rows.Close()
			return err
		}
		mappings = append(mappings, item)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if len(mappings) == 0 {
		return fmt.Errorf("stored cross-Provider NIC mapping is empty")
	}
	// The destination NIC is the complete address set, including an omitted IPv6.
	targets := make(map[domain.NICID]nodeproto.PVEProvisionNIC, len(mappings))
	if plan.NativeDestination != nil {
		for _, nic := range plan.NativeDestination.NICs {
			targets[nic.NICID] = nodeproto.PVEProvisionNIC(nic)
		}
	} else {
		for _, nic := range plan.PVEDestination.NICs {
			targets[nic.NICID] = nic
		}
	}
	for _, item := range mappings {
		target, ok := targets[item.nic]
		if !ok {
			return fmt.Errorf("%w: migration destination NIC is missing", ErrConflict)
		}
		if target.IPv4 != nil {
			if err := tx.replaceNICAddressFamily(ctx, operationID, item.nic, 4, 1+len(target.AdditionalIPv4)); err != nil {
				return err
			}
		}
		v6 := 0
		if target.IPv6 != nil {
			v6 = 1
		}
		if err := tx.replaceNICAddressFamily(ctx, operationID, item.nic, 6, v6); err != nil {
			return err
		}
		changed, err := tx.rw.ExecContext(ctx, `UPDATE server_nics SET network_id = ?, firewall_enabled = ?
			WHERE id = ? AND server_id = ? AND network_id = ? AND lifecycle = 'active'`,
			item.destination, target.Firewall, item.nic, plan.CurrentTarget.ServerID, item.source)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(changed); err != nil {
			return fmt.Errorf("%w: cross-Provider NIC network changed", ErrConflict)
		}
		oldPlacement, err := tx.rw.ExecContext(ctx, `UPDATE nic_placements SET state = 'released',
			released_at = ? WHERE nic_id = ? AND binding_generation = ? AND host_id = ?
			  AND state IN ('active', 'uncertain')`, now, item.nic,
			plan.CurrentGeneration, plan.SourceHostID)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(oldPlacement); err != nil {
			return fmt.Errorf("%w: cross-Provider source NIC placement is unavailable", ErrConflict)
		}
		newPlacement, err := tx.rw.ExecContext(ctx, `UPDATE nic_placements SET state = 'active',
			activated_at = ? WHERE nic_id = ? AND binding_generation = ? AND host_id = ?
			  AND operation_id = ? AND state IN ('reserved', 'uncertain')`, now, item.nic,
			plan.DestinationGeneration, plan.DestinationHostID, operationID)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(newPlacement); err != nil {
			return fmt.Errorf("%w: cross-Provider destination NIC placement is unavailable", ErrConflict)
		}
	}
	if err := tx.activateCrossMigrationVolumes(ctx, operationID, plan, endpoint); err != nil {
		return err
	}
	_, err = tx.rw.ExecContext(ctx, `UPDATE volumes SET lifecycle = 'detached', updated_at = ?
		WHERE server_id = ? AND binding_generation = ? AND lifecycle = 'active'`,
		now, plan.CurrentTarget.ServerID, plan.CurrentGeneration)
	if err != nil {
		return dbError(err)
	}
	return nil
}

func (tx *PlatformTx) activateCrossMigrationVolumes(ctx context.Context,
	operationID domain.OperationID, plan CrossMigrationPlan,
	endpoint nodeproto.CrossMigrationEndpointResult) error {
	ordered := slices.Clone(plan.SourceResult.Disks)
	slices.SortFunc(ordered, func(left, right nodeproto.CrossMigrationDisk) int {
		return int(left.DeviceIndex) - int(right.DeviceIndex)
	})
	if endpoint.PVEProvision != nil {
		dataIndex := 0
		for _, disk := range ordered {
			objectID := endpoint.PVEProvision.SystemVolumeBackendID
			if disk.Role == "data" {
				if dataIndex >= len(endpoint.PVEProvision.DataVolumeBackendIDs) {
					return fmt.Errorf("%w: PVE migration data Volume result is incomplete", ErrConflict)
				}
				objectID = endpoint.PVEProvision.DataVolumeBackendIDs[dataIndex]
				dataIndex++
			}
			if _, err := tx.ActivateVolume(ctx, operationID, disk.DestinationVolumeID,
				objectID, plan.DestinationGeneration); err != nil {
				return err
			}
		}
		if dataIndex != len(endpoint.PVEProvision.DataVolumeBackendIDs) {
			return fmt.Errorf("%w: PVE migration returned extra data Volumes", ErrConflict)
		}
		return nil
	}
	result := endpoint.NativeProvision
	if result == nil || result.Validate() != nil || plan.NativeDestination == nil ||
		plan.DestinationNativeConfig == nil || result.ConfigurationDigest != endpoint.ConfigurationDigest {
		return fmt.Errorf("%w: Native migration Volume result is invalid", ErrConflict)
	}
	wantedDigest, err := plan.DestinationNativeConfig.Digest()
	actualDigest, actualErr := result.Configuration.Digest()
	if err != nil || actualErr != nil || wantedDigest != actualDigest {
		return fmt.Errorf("%w: Native migration configuration differs", ErrConflict)
	}
	facts := make(map[string]nodeproto.NativeVolumeFact, len(result.DataVolumes)+2)
	facts[result.SystemVolume.VolumeID] = result.SystemVolume
	for _, fact := range result.DataVolumes {
		facts[fact.VolumeID] = fact
	}
	for _, disk := range ordered {
		fact, exists := facts[disk.DestinationVolumeID]
		if !exists || disk.NativeDestination == nil || fact.ObjectPath != disk.NativeDestination.ObjectPath {
			return fmt.Errorf("%w: Native migration Volume mapping is incomplete", ErrConflict)
		}
		if _, err := tx.ActivateVolume(ctx, operationID, disk.DestinationVolumeID,
			fact.ObjectPath, plan.DestinationGeneration); err != nil {
			return err
		}
		if err := tx.updateNativeVolumeFacts(ctx, disk.DestinationVolumeID, fact); err != nil {
			return err
		}
	}
	cloud := plan.NativeDestination.CloudInitVolume
	if result.CloudInitVolume.VolumeID != cloud.VolumeID ||
		result.CloudInitVolume.ObjectPath != cloud.ObjectPath {
		return fmt.Errorf("%w: Native migration cloud-init Volume differs", ErrConflict)
	}
	if _, err := tx.ActivateVolume(ctx, operationID, cloud.VolumeID,
		cloud.ObjectPath, plan.DestinationGeneration); err != nil {
		return err
	}
	return tx.updateNativeVolumeFacts(ctx, cloud.VolumeID, result.CloudInitVolume)
}

func (tx *PlatformTx) commitCrossMigrationNativeConfig(ctx context.Context,
	operation domain.Operation, plan CrossMigrationPlan, result nodeproto.NativeProvisionResult) error {
	if plan.DestinationNativeConfig == nil {
		return fmt.Errorf("stored cross-Provider Native configuration is absent")
	}
	_, err := tx.nativeConfigState(ctx, plan.CurrentTarget.ServerID)
	if err == nil {
		_, err = tx.appendNativeConfig(ctx, operation, plan.CurrentTarget.ServerID,
			plan.DestinationGeneration, "migration", "", result.Configuration,
			result.ConfigurationDigest)
		return err
	}
	if !errors.Is(err, ErrNotFound) {
		return err
	}
	_, err = tx.commitInitialNativeConfig(ctx, operation, plan.CurrentTarget.ServerID,
		plan.DestinationGeneration, "migration", domain.NativeSourceExpressionObservation{
			State: domain.NativeSourceExpressionPlatformExplicit}, result.Configuration,
		result.ConfigurationDigest)
	return err
}

func endpointOutcome(endpoint nodeproto.CrossMigrationEndpointResult) nodeproto.NativeMigrationOutcome {
	if endpoint.Running {
		return nodeproto.NativeMigrationDestinationRunning
	}
	return nodeproto.NativeMigrationDestinationStaged
}

// RetainCrossMigrationSource completes the placement and keeps the stopped
// source endpoint until a separate human cleanup Operation.
func (s *Platform) RetainCrossMigrationSource(ctx context.Context,
	operationID domain.OperationID) (domain.Operation, error) {
	var operation domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		plan, err := loadCrossMigrationPlan(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		if plan.Phase != CrossMigrationMeterStarting ||
			(plan.Outcome != nodeproto.NativeMigrationDestinationRunning &&
				plan.Outcome != nodeproto.NativeMigrationDestinationStaged) {
			return fmt.Errorf("%w: cross-Provider migration source cannot be retained", ErrConflict)
		}
		destination, err := tx.CurrentBinding(ctx, plan.CurrentTarget.ServerID)
		if err != nil {
			return err
		}
		if destination.ProviderID != plan.DestinationProviderID ||
			destination.HostID != plan.DestinationHostID ||
			destination.Generation != plan.DestinationGeneration {
			return fmt.Errorf("%w: cross-Provider migration placement is incomplete", ErrConflict)
		}
		autoStart := domain.MigrationAutoStartFailed
		if plan.Outcome == nodeproto.NativeMigrationDestinationRunning {
			autoStart = domain.MigrationAutoStartSucceeded
		}
		if err := tx.retainMigrationSource(ctx, domain.MigrationRetention{
			MigrationOperationID: operationID, ServerID: plan.CurrentTarget.ServerID,
			Kind: domain.MigrationRetentionCross, SourceHostID: plan.SourceHostID,
			AutoStart: autoStart,
		}); err != nil {
			return err
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE cross_provider_migrations SET
			phase = 'source_retained', updated_at = ?
			WHERE operation_id = ? AND phase = 'meter_starting'`, databaseTime(tx.now), operationID)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: cross-Provider migration retention phase changed", ErrConflict)
		}
		current, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		operation, err = tx.FinishOperation(ctx, operationID, current.State, OperationFinish{
			State: domain.OperationStateSucceeded, Phase: string(CrossMigrationSourceRetained)})
		return err
	})
	return operation, err
}

// CrossMigrationRetentionCleanupRequest binds source deletion to the explicit
// human cleanup Operation.
func (s *Platform) CrossMigrationRetentionCleanupRequest(ctx context.Context,
	cleanupID domain.OperationID) (nodeproto.CrossMigrationCleanupRequest, error) {
	retention, err := s.MigrationRetentionForCleanup(ctx, cleanupID)
	if err != nil {
		return nodeproto.CrossMigrationCleanupRequest{}, err
	}
	plan, err := s.CrossMigrationPlan(ctx, retention.MigrationOperationID)
	if err != nil {
		return nodeproto.CrossMigrationCleanupRequest{}, err
	}
	if retention.Kind != domain.MigrationRetentionCross ||
		retention.State != domain.MigrationSourceCleaning || plan.SourceResult == nil ||
		plan.DestinationTarget == nil || plan.Phase != CrossMigrationSourceRetained {
		return nodeproto.CrossMigrationCleanupRequest{},
			fmt.Errorf("%w: retained cross-Provider source cleanup is unavailable", ErrConflict)
	}
	request := nodeproto.CrossMigrationCleanupRequest{
		Operation: nodeproto.OperationMeta{OperationID: cleanupID,
			BindingGeneration: plan.CurrentGeneration},
		ParentOperationID: plan.OperationID, Target: plan.CurrentTarget,
		Generation: plan.CurrentGeneration, Role: nodeproto.DataTransferSource,
		ExpectedRevision: plan.SourceResult.SourceRevision,
		Disks:            slices.Clone(plan.SourceResult.Disks), NVRAM: cloneCrossNVRAM(plan.SourceResult.NVRAM),
		NativeVolumes: slices.Clone(plan.SourceNativeVolumes),
		PVEVolumes:    slices.Clone(plan.SourceResult.PVEVolumes),
	}
	digest, err := nodeproto.CrossMigrationCleanupInputDigest(request)
	if err != nil {
		return nodeproto.CrossMigrationCleanupRequest{}, err
	}
	request.Operation.InputDigest = digest
	return request, nil
}

// CompleteCrossMigrationRetention releases the source resources only after
// the exact retained endpoint is absent.
func (s *Platform) CompleteCrossMigrationRetention(ctx context.Context,
	cleanupID domain.OperationID, result nodeproto.CrossMigrationEndpointResult) (domain.Operation, error) {
	var operation domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		retention, err := migrationRetentionForCleanup(ctx, tx.rw, cleanupID)
		if err != nil {
			return err
		}
		plan, err := loadCrossMigrationPlan(ctx, tx.rw, retention.MigrationOperationID)
		if err != nil {
			return err
		}
		if retention.Kind != domain.MigrationRetentionCross ||
			retention.State != domain.MigrationSourceCleaning ||
			plan.Phase != CrossMigrationSourceRetained || result.Validate() != nil ||
			plan.SourceResult == nil || plan.SourceResult.Validate() != nil ||
			!result.Removed || result.ParentOperationID != plan.OperationID ||
			!sameCrossMigrationTarget(result.Target, plan.CurrentTarget) ||
			result.Generation != plan.CurrentGeneration {
			return fmt.Errorf("%w: retained cross-Provider source cleanup result is invalid", ErrConflict)
		}
		source, err := bindingGeneration(ctx, tx.rw, plan.CurrentTarget.ServerID,
			plan.CurrentGeneration)
		if err != nil {
			return err
		}
		if source.UnboundAt == nil || source.ProviderID != plan.SourceProviderID ||
			source.HostID != plan.SourceHostID ||
			!sameCrossMigrationTarget(crossMigrationServerTarget(source), plan.CurrentTarget) {
			return fmt.Errorf("%w: retained cross-Provider source Binding is invalid", ErrConflict)
		}
		if err := tx.releaseBackendAllocation(ctx, source); err != nil {
			return err
		}
		now := databaseTime(tx.now)
		query := `UPDATE volumes SET lifecycle = 'deleted',
			deleted_at = ?, updated_at = ? WHERE server_id = ? AND binding_generation = ?
			  AND lifecycle = 'detached'`
		arguments := []any{now, now, plan.CurrentTarget.ServerID, plan.CurrentGeneration}
		if source.Native != nil {
			// Native deletes only the fixed cleanup manifest, not every detached disk on the Host.
			query += ` AND id IN (SELECT volume ->> 'volume_id'
				FROM cross_provider_migrations migration,
				jsonb_array_elements(migration.source_native_volumes_json) AS volume
				WHERE migration.operation_id = ?)`
			arguments = append(arguments, plan.OperationID)
		} else {
			query += ` AND backend_object_id IN (SELECT jsonb_array_elements_text(
				migration.source_result_json -> 'pve_volumes')
				FROM cross_provider_migrations migration WHERE migration.operation_id = ?)`
			arguments = append(arguments, plan.OperationID)
		}
		if _, err := tx.rw.ExecContext(ctx, query, arguments...); err != nil {
			return dbError(err)
		}
		updated, err := tx.rw.ExecContext(ctx, `UPDATE cross_provider_migrations SET
			phase = 'succeeded', error_code = '', updated_at = ?
			WHERE operation_id = ? AND phase = 'source_retained'`, now, plan.OperationID)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(updated); err != nil {
			return fmt.Errorf("%w: retained cross-Provider migration completion changed", ErrConflict)
		}
		operation, err = tx.finishMigrationRetention(ctx, retention, cleanupID)
		return err
	})
	return operation, err
}

func (s *Platform) MarkCrossMigrationUncertain(ctx context.Context,
	operationID domain.OperationID, outcome nodeproto.NativeMigrationOutcome,
	code string) (domain.Operation, error) {
	var operation domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		if code == "" || len(code) > 128 || outcome != nodeproto.NativeMigrationSourceCurrent &&
			outcome != nodeproto.NativeMigrationDestinationStaged &&
			outcome != nodeproto.NativeMigrationDestinationRunning &&
			outcome != nodeproto.NativeMigrationUncertain {
			return fmt.Errorf("%w: cross-Provider uncertain fact is invalid", ErrInvalid)
		}
		current, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		if _, err := tx.rw.ExecContext(ctx, `UPDATE cross_provider_migrations SET
			phase = 'uncertain', outcome = ?, error_code = ?, updated_at = ?
			WHERE operation_id = ? AND phase NOT IN ('succeeded', 'resolved')`, outcome, code,
			databaseTime(tx.now), operationID); err != nil {
			return dbError(err)
		}
		// The VMID allocation remains reserved/uncertain, but the allocator is
		// only a short selection mutex and must never be held by human recovery.
		if err := tx.releasePVEAllocator(ctx, operationID); err != nil {
			return err
		}
		if current.State == domain.OperationStateUncertain {
			operation = current
			return nil
		}
		operation, err = tx.FinishOperation(ctx, operationID, current.State, OperationFinish{
			State: domain.OperationStateUncertain, Phase: string(CrossMigrationUncertain),
			ErrorCode: code, ErrorMessage: "Cross-Provider migration requires endpoint reconciliation"})
		return err
	})
	return operation, err
}

func (tx *PlatformTx) releaseCrossMigrationWithoutBackend(ctx context.Context,
	operationID domain.OperationID, code string) error {
	if code == "" || len(code) > 128 {
		return fmt.Errorf("%w: cross-Provider release code is invalid", ErrInvalid)
	}
	plan, err := loadCrossMigrationPlan(ctx, tx.rw, operationID)
	if err != nil {
		return err
	}
	if plan.Phase != CrossMigrationReserved {
		return fmt.Errorf("%w: cross-Provider migration has already started", ErrConflict)
	}
	if err := tx.releasePVEAllocator(ctx, operationID); err != nil {
		return err
	}
	now := databaseTime(tx.now)
	if err := tx.releaseIPv4BlockReservationOperation(ctx, operationID, now); err != nil {
		return err
	}
	for _, update := range []struct {
		query string
		args  []any
	}{
		{`UPDATE ip_assignments SET lifecycle = 'released', released_at = ?
		  WHERE reservation_operation_id = ? AND lifecycle = 'reserved'`, []any{now, operationID}},
		{`UPDATE nic_placements SET state = 'released', released_at = ?
		  WHERE operation_id = ? AND state = 'reserved'`, []any{now, operationID}},
		{`UPDATE resource_reservations SET state = 'released', updated_at = ?, released_at = ?
		  WHERE operation_id = ? AND state = 'reserved'`, []any{now, now, operationID}},
		{`UPDATE volumes SET lifecycle = 'released', deleted_at = ?, updated_at = ?
		  WHERE operation_id = ? AND lifecycle = 'reserved'`, []any{now, now, operationID}},
		{`UPDATE backend_allocations SET state = 'released', updated_at = ?, released_at = ?
		  WHERE operation_id = ? AND state = 'reserved'`, []any{now, now, operationID}},
		{`UPDATE binding_intents SET state = 'released', updated_at = ?, released_at = ?
		  WHERE operation_id = ? AND state = 'reserved'`, []any{now, now, operationID}},
	} {
		if _, err := tx.rw.ExecContext(ctx, update.query, update.args...); err != nil {
			return dbError(err)
		}
	}
	_, err = tx.rw.ExecContext(ctx, `UPDATE cross_provider_migrations SET
		phase = 'resolved', outcome = 'source_current', error_code = ?, updated_at = ?
		WHERE operation_id = ? AND phase = 'reserved'`, code, now, operationID)
	return dbError(err)
}
