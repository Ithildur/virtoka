package store

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// PlanHardware contains the backend revision and edits confirmed for one plan change.
type PlanHardware struct {
	Preallocation bool
	RetainsQoS    bool
	Generation    uint64
	Configuration *domain.ServerConfigurationChange
	Resources     domain.ResourceLimits
	Growth        domain.GrowVolumeIntent
}

// ApplyPlanHardware records the hardware targets in the entitlement transaction.
func (tx *PlatformTx) ApplyPlanHardware(ctx context.Context, id domain.ServerID, target PlanHardware, actor domain.PrincipalRef, requestID string) error {
	binding, err := tx.CurrentBinding(ctx, id)
	if err != nil {
		return err
	}
	if binding.Generation != target.Generation {
		return fmt.Errorf("%w: server binding changed", ErrConflict)
	}
	if target.Growth.VolumeID != "" {
		vol, err := tx.getVolume(ctx, target.Growth.VolumeID)
		if err != nil {
			return err
		}
		if vol.ServerID != id || vol.Lifecycle != domain.VolumeLifecycleActive || vol.BindingGeneration != binding.Generation || vol.PendingSizeBytes != nil || vol.SizeBytes >= target.Growth.RequestedSize {
			return fmt.Errorf("%w: system disk changed", ErrConflict)
		}
		if err := tx.requireStorageCapacity(ctx, vol.Storage, target.Growth.RequestedSize-vol.SizeBytes); err != nil {
			return err
		}
	}
	if target.Configuration != nil {
		create, err := tx.planOperation(binding, actor, requestID, domain.OperationTypeServerConfigure, target.Configuration)
		if err != nil {
			return err
		}
		op, _, err := tx.submitHardwareChange(ctx, create, &target.Resources, func() (domain.Operation, bool, error) {
			return tx.createConfigurationIntent(ctx, create, target.Resources, tx.now.Add(-2*time.Minute), NativeConfigRolloutCreate{})
		})
		if err != nil {
			return err
		}
		if target.Growth.VolumeID != "" && binding.PVE != nil {
			// PVE's configure and resize each own the Server lock. Submit the resize on configuration completion.
			_, err = tx.rw.ExecContext(ctx, `INSERT INTO plan_disk_growth(configuration_id,volume_id,requested_size) VALUES (?,?,?)`, op.ID, target.Growth.VolumeID, dbBytes(target.Growth.RequestedSize))
			return dbError(err)
		}
	}
	if target.Growth.VolumeID != "" {
		return tx.growPlanDisk(ctx, binding, actor, requestID, target.Growth)
	}
	return nil
}

func (tx *PlatformTx) planOperation(binding domain.ServerBinding, actor domain.PrincipalRef, requestID string, kind domain.OperationType, input any) (domain.OperationCreate, error) {
	raw, err := json.Marshal(input)
	if err != nil {
		return domain.OperationCreate{}, err
	}
	server := domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(binding.ServerID)}
	scope := "/api/v1/servers/" + string(binding.ServerID) + "/plan-changes/" + string(kind)
	return domain.OperationCreate{Type: kind, Actor: actor, RequestID: requestID, BindingGeneration: binding.Generation, Input: raw,
		Resources:   []domain.ResourceRef{server, {Kind: domain.ResourceKindHost, ID: strconv.FormatInt(int64(binding.HostID), 10)}, {Kind: domain.ResourceKindProvider, ID: string(binding.ProviderID)}},
		Locks:       []domain.OperationLock{{Resource: server, Generation: binding.Generation}},
		Idempotency: domain.OperationIdempotency{Method: "POST", ResourceScope: scope, KeyHash: sha256.Sum256([]byte(requestID)), ExpiresAt: tx.now.Add(7 * 24 * time.Hour)}}, nil
}

func (tx *PlatformTx) growPlanDisk(ctx context.Context, binding domain.ServerBinding, actor domain.PrincipalRef, requestID string, growth domain.GrowVolumeIntent) error {
	create, err := tx.planOperation(binding, actor, requestID, domain.OperationTypeServerVolumeGrow, growth)
	if err != nil {
		return err
	}
	vol := domain.ResourceRef{Kind: domain.ResourceKindVolume, ID: growth.VolumeID}
	create.Resources = append(create.Resources, vol)
	create.Locks = append(create.Locks, domain.OperationLock{Resource: vol, Generation: binding.Generation})
	_, _, err = tx.submitHardwareChange(ctx, create, nil, func() (domain.Operation, bool, error) {
		return tx.createVolumeGrowthIntent(ctx, create, growth.VolumeID, growth.RequestedSize)
	})
	return err
}

func (tx *PlatformTx) finishPlanConfiguration(ctx context.Context, op domain.Operation) error {
	var growth domain.GrowVolumeIntent
	var size databaseBytes
	err := tx.rw.QueryRowContext(ctx, `DELETE FROM plan_disk_growth WHERE configuration_id = ? RETURNING volume_id,requested_size`, op.ID).Scan(&growth.VolumeID, &size)
	if errorsIsNoRows(err) {
		return nil
	}
	if err != nil || op.State != domain.OperationStateSucceeded {
		return err
	}
	growth.RequestedSize, err = readDBBytes(size)
	if err != nil {
		return err
	}
	id, err := singleServerResource(op.Resources)
	if err != nil {
		return err
	}
	binding, err := tx.CurrentBinding(ctx, id)
	if err != nil {
		return err
	}
	if _, err = tx.rw.ExecContext(ctx, `SAVEPOINT plan_resize`); err != nil {
		return err
	}
	if binding.Generation != op.BindingGeneration {
		err = fmt.Errorf("%w: server binding changed before resizing the system disk", ErrConflict)
	} else {
		err = tx.growPlanDisk(ctx, binding, op.Actor, string(op.ID), growth)
	}
	if err != nil {
		if _, rollbackErr := tx.rw.ExecContext(ctx, `ROLLBACK TO SAVEPOINT plan_resize`); rollbackErr != nil {
			return errors.Join(err, rollbackErr)
		}
		detail, _ := json.Marshal(map[string]string{"volume_id": growth.VolumeID, "reason": err.Error()})
		if err = tx.AppendOperationStep(ctx, op.ID, "plan_disk_growth", "failed", detail); err != nil {
			return err
		}
	}
	_, err = tx.rw.ExecContext(ctx, `RELEASE SAVEPOINT plan_resize`)
	return err
}
