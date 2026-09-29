package store

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

const (
	nicPolicyCauseBaseline  = "platform_baseline"
	nicPolicyCauseFirewall  = "firewall_policy"
	nicPolicyCauseEmergency = "emergency_network_block"
)

func validNICPolicyRolloutIntent(intent domain.NICPolicyRolloutIntent) bool {
	if intent.HostID <= 0 || intent.CauseID == "" || len(intent.CauseID) > 192 ||
		intent.Transition == "" || len(intent.Transition) > 32 ||
		strings.ContainsAny(intent.CauseID+intent.Transition, "\x00\r\n") {
		return false
	}
	// A tenant assignment without an explicit NIC must never become a Host rollout.
	if intent.TenantNICID != "" {
		return intent.Cause == nicPolicyCauseFirewall && intent.Transition == "assign" &&
			strings.HasPrefix(intent.CauseID, "tenant:"+string(intent.TenantNICID)+":")
	}
	switch intent.Cause {
	case nicPolicyCauseFirewall:
		return intent.Transition != "assign" || strings.HasPrefix(intent.CauseID, "assignment:")
	case nicPolicyCauseBaseline, nicPolicyCauseEmergency:
		return true
	default:
		return false
	}
}

func (tx *PlatformTx) policyHosts(ctx context.Context, ids []domain.HostID) ([]domain.Host, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := tx.rw.QueryContext(ctx, `SELECT id, provider_id, installation_id FROM hosts WHERE id IN ? ORDER BY id`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hosts := make([]domain.Host, 0, len(ids))
	for rows.Next() {
		var host domain.Host
		if err := rows.Scan(&host.ID, &host.ProviderID, &host.InstallationID); err != nil {
			return nil, err
		}
		hosts = append(hosts, host)
	}
	return hosts, rows.Err()
}

// createNICPolicyRollouts queues one full-snapshot apply per affected Host.
// It does not carry partial rules; dispatch always assembles current committed
// policy so queued changes naturally coalesce.
func (tx *PlatformTx) createNICPolicyRollouts(ctx context.Context, hosts []domain.Host,
	cause, causeID, transition string, actor domain.PrincipalRef, requestID string, affected ...domain.ResourceRef) ([]domain.Operation, error) {
	return tx.createNICPolicyRolloutsScoped(ctx, hosts, cause, causeID, transition, actor, requestID, "", affected...)
}

func (tx *PlatformTx) createNICPolicyRolloutsScoped(ctx context.Context, hosts []domain.Host,
	cause, causeID, transition string, actor domain.PrincipalRef, requestID string, tenantNICID domain.NICID,
	affected ...domain.ResourceRef) ([]domain.Operation, error) {
	operations := make([]domain.Operation, 0, len(hosts))
	for _, host := range hosts {
		intent := domain.NICPolicyRolloutIntent{
			Cause: cause, CauseID: causeID, Transition: transition, HostID: host.ID, TenantNICID: tenantNICID,
		}
		if !validNICPolicyRolloutIntent(intent) {
			return nil, fmt.Errorf("%w: NIC-policy rollout intent is invalid", ErrInvalid)
		}
		raw, err := json.Marshal(intent)
		if err != nil {
			return nil, err
		}
		identity := fmt.Sprintf("%s:%s:%s:%d", cause, causeID, transition, host.ID)
		keyHash := sha256.Sum256([]byte("virtoka:nic-policy-rollout:v2\x00" + identity))
		resource := domain.ResourceRef{Kind: domain.ResourceKindNICPolicy, ID: identity}
		resources := []domain.ResourceRef{
			{Kind: domain.ResourceKindProvider, ID: string(host.ProviderID)},
			{Kind: domain.ResourceKindHost, ID: strconv.FormatInt(int64(host.ID), 10)},
			resource,
		}
		locks := []domain.OperationLock{{Resource: resource}}
		if tenantNICID != "" {
			serverID, err := singleServerResource(affected)
			if err != nil {
				return nil, err
			}
			// The binding must remain on this Host through policy acknowledgement.
			locks = append(locks, domain.OperationLock{Resource: domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(serverID)}})
		}
		operation, _, err := tx.CreateOperation(ctx, domain.OperationCreate{
			Type: domain.OperationTypeHostNICPolicyApply, Actor: actor, Input: raw,
			Resources: append(resources, affected...),
			Locks:     locks,
			Idempotency: domain.OperationIdempotency{
				Method:        "APPLY",
				ResourceScope: "/internal/nic-policy-rollouts/" + identity,
				KeyHash:       keyHash,
				ExpiresAt:     tx.now.Add(31 * 24 * time.Hour),
			},
			RequestID: requestID + ":host:" + strconv.FormatInt(int64(host.ID), 10),
		})
		if err != nil {
			return nil, err
		}
		operations = append(operations, operation)
	}
	return operations, nil
}

// CreatePlatformBaselineRollouts protects newly introduced management or
// transfer prefixes on every affected Native Host. Tenant-network IPAM changes
// do not alter the mandatory baseline. causeID identifies the newly created
// Network or prefix, so subsequent additions cannot reuse an earlier rollout.
func (tx *PlatformTx) CreatePlatformBaselineRollouts(ctx context.Context,
	networkID domain.NetworkID, causeID string, actor domain.PrincipalRef, requestID string) ([]domain.Operation, error) {
	var providerID domain.ProviderID
	var kind domain.NetworkKind
	if err := tx.rw.QueryRowContext(ctx, `SELECT provider_id, kind FROM networks
		WHERE id = ? AND lifecycle = 'active'`, networkID).Scan(&providerID, &kind); err != nil {
		if errorsIsNoRows(err) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if kind != domain.NetworkKindManagement && kind != domain.NetworkKindTransfer {
		return nil, nil
	}
	var count int
	if err := tx.rw.QueryRowContext(ctx, `SELECT count(*) FROM networks network
		JOIN network_prefix_options prefix ON prefix.network_id = network.id AND prefix.deleted_at IS NULL
		JOIN providers provider ON provider.id = network.provider_id AND provider.kind = 'native_qemu'
		WHERE network.provider_id = ? AND network.lifecycle = 'active' AND network.kind IN ('management','transfer')`,
		providerID).Scan(&count); err != nil {
		return nil, err
	}
	if count > maximumProtectedPrefixes {
		return nil, fmt.Errorf("%w: management and transfer networks support %d protected prefixes per Native Host", ErrCapacity, maximumProtectedPrefixes)
	}
	hosts, err := tx.nativeHostsForNICPolicyScope(ctx, domain.EmergencyScopeProvider,
		string(providerID))
	if err != nil {
		return nil, err
	}
	return tx.createNICPolicyRollouts(ctx, hosts, nicPolicyCauseBaseline,
		causeID, "protected_prefix_change", actor, requestID)
}
