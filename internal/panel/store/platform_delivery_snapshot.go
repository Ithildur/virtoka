package store

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
)

func operationTimezone(operation domain.Operation) (string, error) {
	var input struct {
		Timezone string `json:"timezone,omitempty"`
	}
	if err := json.Unmarshal(operation.Input, &input); err != nil {
		return "", fmt.Errorf("decode operation timezone: %w", err)
	}
	return input.Timezone, nil
}

// operationDelivery reads the immutable delivery snapshot pinned at admission.
func (tx *PlatformTx) operationDelivery(ctx context.Context, operation domain.Operation,
	provider domain.ProviderKind, kind domain.ServerKind) (domain.ProvisioningProfileSpec, error) {
	var input struct {
		Delivery *domain.ProvisioningProfileSpec `json:"delivery,omitempty"`
	}
	if err := json.Unmarshal(operation.Input, &input); err != nil {
		return domain.ProvisioningProfileSpec{}, fmt.Errorf("decode operation delivery: %w", err)
	}
	if input.Delivery == nil {
		return domain.ProvisioningProfileSpec{}, fmt.Errorf("stored delivery is missing")
	}
	spec := *input.Delivery
	var valid bool
	if operation.Type == domain.OperationTypeServerReinstall {
		valid = validReinstallDelivery(spec)
	} else {
		valid = spec.Validate() == nil
	}
	if spec.ProviderKind != provider || spec.Server.Kind != kind || !valid {
		return spec, fmt.Errorf("stored delivery is invalid")
	}
	// The reserved system volume owns the effective image, including a verified
	// replacement selected before dispatch. The initial request stays immutable.
	err := tx.rw.QueryRowContext(ctx, `SELECT copy.revision_id FROM volumes volume
		JOIN volume_image_refs ref ON ref.volume_id = volume.id
		JOIN image_copies copy ON copy.id = ref.image_copy_id
		WHERE volume.operation_id = ? AND volume.role = 'system' AND volume.lifecycle = 'reserved'`,
		operation.ID).Scan(&spec.ImageRevision)
	return spec, err
}

func validReinstallDelivery(spec domain.ProvisioningProfileSpec) bool {
	if spec.ProviderKind == domain.ProviderKindNativeQEMU {
		return spec.ValidateDelivery() == nil
	}
	if spec.ProviderKind != domain.ProviderKindPVE || spec.Server.Kind != domain.ServerKindPVEQEMU ||
		spec.Server.PVEQEMU != nil || spec.Server.PVELXC != nil || spec.Server.NativeQEMU != nil ||
		spec.ImageRevision == "" || spec.StoragePool == "" || spec.StorageLocation != "" ||
		spec.SystemDiskSize == 0 || len(spec.Networks) == 0 || len(spec.Networks) > 8 || len(spec.DataDisks) != 0 {
		return false
	}
	for _, network := range spec.Networks {
		if network.NetworkID == "" || network.IPv6DelegationPrefixID != "" || network.Rate.Validate() != nil {
			return false
		}
	}
	return true
}
