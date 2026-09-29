package store

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Ithildur/virtoka/internal/domain"
)

type serverQoS struct {
	BlockIO []domain.BlockIOPolicy
	NIC     []domain.NICRatePolicy
}

func (qos serverQoS) Within(limits domain.QoSLimits) bool {
	for _, policy := range qos.BlockIO {
		if !policy.Within(limits.BlockIO) {
			return false
		}
	}
	for _, policy := range qos.NIC {
		if !policy.Within(limits.NIC) {
			return false
		}
	}
	return true
}

func readServerQoS(ctx context.Context, queryer sqlReadWriter, serverID domain.ServerID) (serverQoS, error) {
	var kind domain.ServerKind
	if err := queryer.QueryRowContext(ctx, `SELECT kind FROM servers WHERE id = ? AND lifecycle <> 'deleted'`,
		serverID).Scan(&kind); err != nil {
		return serverQoS{}, err
	}
	rows, err := queryer.QueryContext(ctx, `SELECT rate_policy_json FROM server_nics
		WHERE server_id = ? AND lifecycle = 'active' ORDER BY device_index`, serverID)
	if err != nil {
		return serverQoS{}, err
	}
	var qos serverQoS
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			_ = rows.Close()
			return serverQoS{}, err
		}
		policy, err := decodeNICRatePolicy(raw)
		if err != nil {
			_ = rows.Close()
			return serverQoS{}, err
		}
		qos.NIC = append(qos.NIC, policy)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return serverQoS{}, err
	}
	if err := rows.Close(); err != nil {
		return serverQoS{}, err
	}
	if kind != domain.ServerKindNativeQEMU {
		if kind == domain.ServerKindPVEQEMU {
			var raw string
			err := queryer.QueryRowContext(ctx, `SELECT revision.spec_json
				FROM volumes volume
				JOIN operation_resources resource ON resource.operation_id = volume.operation_id
				  AND resource.resource_kind = 'profile_revision'
				JOIN provisioning_profile_revisions revision ON revision.id = resource.resource_id
				  AND revision.provider_kind = 'pve' AND revision.server_kind = 'pve_qemu'
				WHERE volume.server_id = ? AND volume.role = 'system' AND volume.lifecycle = 'active'`,
				serverID).Scan(&raw)
			if err == nil {
				var profile domain.ProvisioningProfileSpec
				if json.Unmarshal([]byte(raw), &profile) != nil || profile.Validate() != nil {
					return serverQoS{}, fmt.Errorf("stored PVE profile is invalid")
				}
				qos.BlockIO = append(qos.BlockIO, profile.SystemDiskQoS)
				return qos, nil
			}
			if !errorsIsNoRows(err) {
				return serverQoS{}, err
			}
		}
		// Imported PVE guests and LXC do not have a managed runtime block
		// throttle. Keep that explicit so a capped Plan cannot silently accept
		// an unlimited disk.
		qos.BlockIO = append(qos.BlockIO, domain.BlockIOPolicy{})
		return qos, nil
	}
	var raw string
	if err := queryer.QueryRowContext(ctx, `SELECT revision.config_json
		FROM native_config_heads head
		JOIN native_config_revisions revision ON revision.id = head.committed_revision_id
		WHERE head.server_id = ? AND revision.server_id = head.server_id`, serverID).Scan(&raw); err != nil {
		return serverQoS{}, err
	}
	var config domain.NativeConfig
	if json.Unmarshal([]byte(raw), &config) != nil || config.Validate() != nil {
		return serverQoS{}, fmt.Errorf("stored Native configuration is invalid")
	}
	for _, disk := range config.Disks {
		if disk.Role == "system" || disk.Role == "data" {
			qos.BlockIO = append(qos.BlockIO, disk.QoS)
		}
	}
	return qos, nil
}

func encodeNICRatePolicy(policy domain.NICRatePolicy) (string, error) {
	if err := policy.Validate(); err != nil {
		return "", fmt.Errorf("%w: NIC rate policy is invalid", ErrInvalid)
	}
	raw, err := json.Marshal(policy)
	if err != nil || len(raw) > 1_024 {
		return "", fmt.Errorf("%w: NIC rate policy is invalid", ErrInvalid)
	}
	return string(raw), nil
}

func decodeNICRatePolicy(raw string) (domain.NICRatePolicy, error) {
	var policy domain.NICRatePolicy
	if len(raw) == 0 || len(raw) > 1_024 || json.Unmarshal([]byte(raw), &policy) != nil ||
		policy.Validate() != nil {
		return domain.NICRatePolicy{}, fmt.Errorf("stored NIC rate policy is invalid")
	}
	return policy, nil
}
