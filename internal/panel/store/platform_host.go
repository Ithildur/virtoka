package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"iter"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/credential"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"golang.org/x/crypto/ssh"
)

// HostCreate starts enrollment without accepting any bootstrap credential.
type HostCreate struct {
	Name               string
	AvailabilityZoneID domain.AvailabilityZoneID
	SSHAddress         string
	SSHPort            uint16
	DataPlaneAddress   string
	ProviderProfile    domain.ProviderProfile
}

// CreateHost creates a pending Host and its private source in the same transaction.
func (tx *PlatformTx) CreateHost(ctx context.Context, input HostCreate) (domain.Host, error) {
	providerID, err := tx.createHostSource(ctx, input.ProviderProfile)
	if err != nil {
		return domain.Host{}, err
	}
	if err := validateDisplayName(input.Name, "host name"); err != nil {
		return domain.Host{}, err
	}
	if input.AvailabilityZoneID == "" {
		input.AvailabilityZoneID = domain.DefaultAvailabilityZoneID
	}
	if _, err := tx.GetAvailabilityZone(ctx, input.AvailabilityZoneID); err != nil {
		return domain.Host{}, err
	}
	address := ""
	if input.SSHAddress == "" || input.SSHPort == 0 {
		if input.SSHAddress != "" || input.SSHPort != 0 {
			return domain.Host{}, fmt.Errorf("%w: SSH address and port must be provided together", ErrInvalid)
		}
	} else {
		address, err = canonicalSSHAddress(input.SSHAddress)
		if err != nil {
			return domain.Host{}, err
		}
	}
	dataPlane := ""
	if input.DataPlaneAddress != "" {
		dataPlane, err = canonicalSSHAddress(input.DataPlaneAddress)
		if err != nil {
			return domain.Host{}, fmt.Errorf("%w: data-plane address: %v", ErrInvalid, err)
		}
	}
	virtualizationDefaults, virtualizationDefaultsRevision, err := tx.GlobalVirtualizationDefaults(ctx)
	if err != nil {
		return domain.Host{}, err
	}
	trafficPolicy, trafficPolicySourceRevision, err := tx.GlobalTrafficPolicy(ctx)
	if err != nil {
		return domain.Host{}, err
	}
	ksmEnabled, ksmSourceRevision, err := tx.GlobalKSMEnabled(ctx)
	if err != nil {
		return domain.Host{}, err
	}
	virtualizationJSON, err := json.Marshal(virtualizationDefaults)
	if err != nil {
		return domain.Host{}, err
	}
	trafficPolicyJSON, err := json.Marshal(trafficPolicy)
	if err != nil {
		return domain.Host{}, err
	}
	virtualizationOverridesJSON, err := json.Marshal(domain.HostVirtualizationOverrides{SchemaVersion: 1})
	if err != nil {
		return domain.Host{}, err
	}
	trafficPolicyOverridesJSON, err := json.Marshal(domain.HostTrafficPolicyOverrides{SchemaVersion: 1})
	if err != nil {
		return domain.Host{}, err
	}
	now := databaseTime(tx.now)
	var id int64
	err = tx.rw.QueryRowContext(ctx, `INSERT INTO hosts (
		provider_id, availability_zone_id, name, ssh_address, ssh_port, data_plane_address, profile,
		lifecycle, enabled, maintenance, ksm_enabled, ksm_source_revision,
		virtualization_defaults_json, virtualization_overrides_json,
		virtualization_defaults_source_revision, traffic_policy_json, traffic_policy_overrides_json,
		traffic_policy_source_revision, created_at, updated_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, 'pending', TRUE, FALSE, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	RETURNING id`,
		providerID, input.AvailabilityZoneID, input.Name, address, input.SSHPort, dataPlane, input.ProviderProfile.NodeProfile(),
		ksmEnabled, ksmSourceRevision,
		string(virtualizationJSON), string(virtualizationOverridesJSON), virtualizationDefaultsRevision,
		string(trafficPolicyJSON), string(trafficPolicyOverridesJSON), trafficPolicySourceRevision,
		now, now).Scan(&id)
	if err != nil {
		return domain.Host{}, dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO host_traffic_policy_revisions (
		host_id, revision, policy_json, effective_at, created_by
	) VALUES (?, 1, ?, ?, 'system')`, id, string(trafficPolicyJSON), now); err != nil {
		return domain.Host{}, dbError(err)
	}
	return tx.GetHost(ctx, domain.HostID(id))
}

// RenameHost changes only the Panel display name of a live Host.
func (tx *PlatformTx) RenameHost(ctx context.Context, id domain.HostID, name string) (domain.Host, error) {
	if err := validateDisplayName(name, "host name"); err != nil {
		return domain.Host{}, err
	}
	current, err := tx.GetHost(ctx, id)
	if err != nil {
		return domain.Host{}, err
	}
	if current.Lifecycle == domain.HostLifecycleRemoved {
		return domain.Host{}, fmt.Errorf("%w: removed Host cannot be renamed", ErrConflict)
	}
	if current.Name == name {
		return current, nil
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE hosts SET name = ?, updated_at = ?
		WHERE id = ? AND lifecycle <> 'removed'`, name, databaseTime(tx.now), id)
	if err != nil {
		return domain.Host{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.Host{}, fmt.Errorf("%w: removed Host cannot be renamed", ErrConflict)
	}
	return tx.GetHost(ctx, id)
}

// UpdateHostKSMPolicy replaces the optional Host override and resolves the
// effective value from the current global setting.
func (s *Platform) UpdateHostKSMPolicy(ctx context.Context, hostID domain.HostID,
	expectedRevision uint64, override *bool, actor domain.PrincipalRef, requestID string) (domain.Host, error) {
	var host domain.Host
	err := s.Write(ctx, func(tx *PlatformTx) error {
		if hostID <= 0 || expectedRevision == 0 || requestID == "" || actor.ID == "" ||
			actor.Role != domain.RoleAdministrator && actor.Role != domain.RoleOperator {
			return fmt.Errorf("%w: Host KSM policy request is invalid", ErrInvalid)
		}
		before, err := tx.GetHost(ctx, hostID)
		if err != nil {
			return err
		}
		global, sourceRevision, err := tx.GlobalKSMEnabled(ctx)
		if err != nil {
			return err
		}
		effective := global
		if override != nil {
			effective = *override
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE hosts SET
			ksm_enabled = ?, ksm_override = ?, ksm_source_revision = ?,
			ksm_revision = ksm_revision + 1, updated_at = ?
			WHERE id = ? AND ksm_revision = ? AND lifecycle = 'enrolled'`,
			effective, override, sourceRevision, databaseTime(tx.now), hostID, expectedRevision)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: Host KSM policy changed", ErrConflict)
		}
		host, err = tx.GetHost(ctx, hostID)
		if err != nil {
			return err
		}
		beforeJSON, err := json.Marshal(before.KSM)
		if err != nil {
			return err
		}
		afterJSON, err := json.Marshal(host.KSM)
		if err != nil {
			return err
		}
		_, err = tx.AppendAudit(ctx, AuditCreate{
			RequestID: requestID, Actor: actor, Action: "host.ksm_policy.changed",
			Resource:   domain.ResourceRef{Kind: domain.ResourceKindHost, ID: fmt.Sprint(hostID)},
			ProviderID: host.ProviderID, HostID: hostID, Before: beforeJSON, After: afterJSON,
			Result: domain.AuditSucceeded,
		})
		return err
	})
	return host, err
}

// UpdateHostVirtualizationDefaults replaces the complete Host override document.
// The effective template is always recomputed from the current global policy.
func (s *Platform) UpdateHostVirtualizationDefaults(ctx context.Context, hostID domain.HostID,
	expectedRevision uint64, overrides domain.HostVirtualizationOverrides,
	actor domain.PrincipalRef, requestID string) (domain.Host, error) {
	var host domain.Host
	err := s.Write(ctx, func(tx *PlatformTx) error {
		if hostID <= 0 || expectedRevision == 0 || overrides.Validate() != nil || requestID == "" || actor.ID == "" ||
			actor.Role != domain.RoleAdministrator && actor.Role != domain.RoleOperator {
			return fmt.Errorf("%w: Host virtualization defaults request is invalid", ErrInvalid)
		}
		before, err := tx.GetHost(ctx, hostID)
		if err != nil {
			return err
		}
		global, globalRevision, err := tx.GlobalVirtualizationDefaults(ctx)
		if err != nil {
			return err
		}
		defaults := overrides.Resolve(global)
		if defaults.Validate() != nil {
			return fmt.Errorf("%w: resolved Host virtualization defaults are invalid", ErrInvalid)
		}
		if err := validateHostVirtualizationDefaults(ctx, tx.rw, before, defaults); err != nil {
			return err
		}
		raw, err := json.Marshal(defaults)
		if err != nil {
			return err
		}
		overridesRaw, err := json.Marshal(overrides)
		if err != nil {
			return err
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE hosts SET
			virtualization_defaults_json = ?, virtualization_overrides_json = ?,
			virtualization_defaults_source_revision = ?,
			virtualization_defaults_revision = virtualization_defaults_revision + 1,
			updated_at = ?
			WHERE id = ? AND virtualization_defaults_revision = ?
			  AND lifecycle = 'enrolled'`,
			string(raw), string(overridesRaw), globalRevision,
			databaseTime(tx.now), hostID, expectedRevision)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: Host virtualization defaults changed", ErrConflict)
		}
		host, err = tx.GetHost(ctx, hostID)
		if err != nil {
			return err
		}
		beforeJSON, err := json.Marshal(map[string]any{
			"defaults":  before.VirtualizationDefaults,
			"overrides": before.VirtualizationOverrides,
			"revision":  before.VirtualizationDefaultsRevision,
		})
		if err != nil {
			return err
		}
		afterJSON, err := json.Marshal(map[string]any{
			"defaults":  host.VirtualizationDefaults,
			"overrides": host.VirtualizationOverrides,
			"revision":  host.VirtualizationDefaultsRevision,
		})
		if err != nil {
			return err
		}
		_, err = tx.AppendAudit(ctx, AuditCreate{
			RequestID: requestID, Actor: actor, Action: "host.virtualization_defaults.changed",
			Resource:   domain.ResourceRef{Kind: domain.ResourceKindHost, ID: fmt.Sprint(hostID)},
			ProviderID: host.ProviderID, HostID: hostID, Before: beforeJSON, After: afterJSON,
			Result: domain.AuditSucceeded,
		})
		return err
	})
	return host, err
}

// UpdateHostTrafficPolicy publishes the next effective traffic contract from
// the current global policy and the complete Host override document.
// Existing Usage Cycles retain their immutable policy snapshot.
func (s *Platform) UpdateHostTrafficPolicy(ctx context.Context, hostID domain.HostID,
	expectedRevision uint64, overrides domain.HostTrafficPolicyOverrides,
	actor domain.PrincipalRef, requestID string) (domain.Host, error) {
	var host domain.Host
	err := s.Write(ctx, func(tx *PlatformTx) error {
		if hostID <= 0 || expectedRevision == 0 || overrides.Validate() != nil || requestID == "" || actor.ID == "" ||
			actor.Role != domain.RoleAdministrator && actor.Role != domain.RoleOperator {
			return fmt.Errorf("%w: Host traffic policy request is invalid", ErrInvalid)
		}
		before, err := tx.GetHost(ctx, hostID)
		if err != nil {
			return err
		}
		global, globalRevision, err := tx.GlobalTrafficPolicy(ctx)
		if err != nil {
			return err
		}
		policy := overrides.Resolve(global)
		if policy.Validate() != nil {
			return fmt.Errorf("%w: resolved Host traffic policy is invalid", ErrInvalid)
		}
		raw, err := json.Marshal(policy)
		if err != nil {
			return err
		}
		overridesRaw, err := json.Marshal(overrides)
		if err != nil {
			return err
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE hosts SET
			traffic_policy_json = ?, traffic_policy_overrides_json = ?,
			traffic_policy_source_revision = ?, traffic_policy_revision = traffic_policy_revision + 1,
			updated_at = ?
			WHERE id = ? AND traffic_policy_revision = ?
			  AND lifecycle = 'enrolled'`,
			string(raw), string(overridesRaw), globalRevision,
			databaseTime(tx.now), hostID, expectedRevision)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: Host traffic policy changed", ErrConflict)
		}
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO host_traffic_policy_revisions (
			host_id, revision, policy_json, effective_at, created_by
		) VALUES (?, ?, ?, ?, ?)`, hostID, expectedRevision+1, string(raw), databaseTime(tx.now), actor.ID); err != nil {
			return dbError(err)
		}
		host, err = tx.GetHost(ctx, hostID)
		if err != nil {
			return err
		}
		beforeJSON, err := json.Marshal(map[string]any{
			"policy":    before.TrafficPolicy,
			"overrides": before.TrafficPolicyOverrides,
			"revision":  before.TrafficPolicyRevision,
		})
		if err != nil {
			return err
		}
		afterJSON, err := json.Marshal(map[string]any{
			"policy":    host.TrafficPolicy,
			"overrides": host.TrafficPolicyOverrides,
			"revision":  host.TrafficPolicyRevision,
		})
		if err != nil {
			return err
		}
		_, err = tx.AppendAudit(ctx, AuditCreate{
			RequestID: requestID, Actor: actor, Action: "host.traffic_policy.changed",
			Resource:   domain.ResourceRef{Kind: domain.ResourceKindHost, ID: fmt.Sprint(hostID)},
			ProviderID: host.ProviderID, HostID: hostID, Before: beforeJSON, After: afterJSON,
			Result: domain.AuditSucceeded,
		})
		return err
	})
	return host, err
}

func validateHostVirtualizationDefaults(ctx context.Context, queryer sqlReadWriter,
	host domain.Host, defaults domain.VirtualizationDefaults) error {
	switch host.Profile {
	case domain.NodeProfilePVE:
		if host.Architecture == "arm64" && defaults.QEMU.MachineFamily != "virt" ||
			host.Architecture == "amd64" && defaults.QEMU.MachineFamily == "virt" {
			return fmt.Errorf("%w: PVE machine family is not supported by this Host", ErrInvalid)
		}
		types, err := pveHostCPUTypes(ctx, queryer, host.ID)
		if err != nil {
			return err
		}
		if !slices.Contains(types, defaults.QEMU.CPUType) {
			return fmt.Errorf("%w: PVE CPU default is not supported by this Host", ErrInvalid)
		}
	case domain.NodeProfileNativeQEMU:
		machines, err := nativeHostMachineCapabilities(ctx, queryer, host.ID)
		if err != nil {
			return err
		}
		if len(machines) == 0 && !host.Capabilities.Has(domain.CapabilityServerProvision) {
			// 仅导入 Host 不提供开通 ABI；创建模板不会修改已有实例。
			return nil
		}
		for _, machine := range machines {
			if nativeMachineFamily(machine.Machine) == defaults.QEMU.MachineFamily &&
				slices.Contains(machine.CPUTypes, defaults.QEMU.CPUType) &&
				machine.SupportsQEMUDisk(defaults.QEMU.SystemDisk) {
				return nil
			}
		}
		return fmt.Errorf("%w: Native machine family and CPU defaults are not supported by this Host", ErrInvalid)
	default:
		return fmt.Errorf("%w: Host profile is invalid", ErrInvalid)
	}
	return nil
}

func nativeMachineFamily(machine string) string {
	switch {
	case strings.HasPrefix(machine, "pc-q35-"):
		return "q35"
	case strings.HasPrefix(machine, "pc-i440fx-"):
		return "i440fx"
	case strings.HasPrefix(machine, "virt-") || machine == "virt":
		return "virt"
	default:
		return ""
	}
}

// GetHost reads a Host by its database-assigned platform ID.
func (s *Platform) GetHost(ctx context.Context, id domain.HostID) (domain.Host, error) {
	return getPlatformHost(ctx, s.db, id)
}

// GetHost reads a Host inside a write transaction.
func (tx *PlatformTx) GetHost(ctx context.Context, id domain.HostID) (domain.Host, error) {
	return getPlatformHost(ctx, tx.rw, id)
}

func getPlatformHost(ctx context.Context, queryer sqlQueryer, id domain.HostID) (domain.Host, error) {
	if id <= 0 {
		return domain.Host{}, fmt.Errorf("%w: host id must be positive", ErrInvalid)
	}
	host, err := scanPlatformHost(queryer.QueryRowContext(ctx, hostSelect+` WHERE id = ?`, id))
	if errorsIsNoRows(err) {
		return domain.Host{}, ErrNotFound
	}
	if err != nil {
		return domain.Host{}, fmt.Errorf("read host: %w", err)
	}
	return host, nil
}

// NodeTarget is the installation identity used to schedule a background RPC.
type NodeTarget struct {
	ID             domain.HostID
	ProviderID     domain.ProviderID
	Profile        domain.NodeProfile
	InstallationID string
}

// EnrolledNodes pages in Host ID order. Release the database connection
// before yielding to a worker that may block on its concurrency limit.
func (s *Platform) EnrolledNodes(ctx context.Context, capability domain.Capability) iter.Seq2[NodeTarget, error] {
	return func(yield func(NodeTarget, error) bool) {
		const pageSize = 200
		var after domain.HostID
		for {
			rows, err := s.db.QueryContext(ctx, `SELECT id, provider_id, profile, installation_id
				FROM hosts WHERE lifecycle = 'enrolled' AND id > ?
				  AND (? = '' OR ? = ANY(capabilities)) ORDER BY id LIMIT ?`, after, capability, capability, pageSize)
			if err != nil {
				yield(NodeTarget{}, err)
				return
			}
			page, err := collectRows(rows, pageSize, func(row scanner) (NodeTarget, error) {
				var target NodeTarget
				err := row.Scan(&target.ID, &target.ProviderID, &target.Profile, &target.InstallationID)
				return target, err
			})
			if err != nil {
				yield(NodeTarget{}, err)
				return
			}
			for _, target := range page {
				if !yield(target, nil) {
					return
				}
				after = target.ID
			}
			if len(page) < pageSize {
				return
			}
		}
	}
}

// ListHosts returns a stable, bounded ID-ordered page of pending and enrolled Hosts.
func (s *Platform) ListHosts(ctx context.Context, providerID domain.ProviderID, after domain.HostID, limit int) ([]domain.Host, error) {
	return s.ListHostsFiltered(ctx, providerID, "", after, limit)
}

// ListHostsFiltered applies placement filters before pagination. Search over
// the live connection state belongs to the Host view that owns that projection.
func (s *Platform) ListHostsFiltered(ctx context.Context, providerID domain.ProviderID,
	zoneID domain.AvailabilityZoneID, after domain.HostID, limit int) ([]domain.Host, error) {
	if limit < 1 || limit > 200 {
		return nil, fmt.Errorf("%w: host page size must be between 1 and 200", ErrInvalid)
	}
	query := hostSelect + ` WHERE id > ? AND lifecycle <> 'removed'`
	args := []any{after}
	if providerID != "" {
		query += ` AND provider_id = ?`
		args = append(args, providerID)
	}
	if zoneID != "" {
		query += ` AND availability_zone_id = ?`
		args = append(args, zoneID)
	}
	query += ` ORDER BY id LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list hosts: %w", err)
	}
	defer rows.Close()
	hosts := make([]domain.Host, 0, limit)
	for rows.Next() {
		host, err := scanPlatformHost(rows)
		if err != nil {
			return nil, fmt.Errorf("scan host: %w", err)
		}
		hosts = append(hosts, host)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list hosts: %w", err)
	}
	return hosts, nil
}

// RecordInitialHostKey stores a probed public key for explicit confirmation.
func (tx *PlatformTx) RecordInitialHostKey(ctx context.Context, id domain.HostID, authorizedKey string) (domain.Host, error) {
	key, fingerprint, err := parseEd25519Key(authorizedKey)
	if err != nil {
		return domain.Host{}, err
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE hosts SET
		host_key_state = 'pending_confirmation', pending_ssh_host_key = ?,
		pending_host_key_fingerprint = ?, updated_at = ?
		WHERE id = ? AND lifecycle = 'pending' AND ssh_host_key = ''
		  AND host_key_state IN ('unprobed', 'pending_confirmation')`,
		key, fingerprint, databaseTime(tx.now), id)
	if err != nil {
		return domain.Host{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.Host{}, fmt.Errorf("%w: host is not awaiting its initial key", ErrConflict)
	}
	return tx.GetHost(ctx, id)
}

// ConfirmInitialHostKey pins the exact key previously shown to the administrator.
func (tx *PlatformTx) ConfirmInitialHostKey(ctx context.Context, id domain.HostID, fingerprint string) (domain.Host, error) {
	result, err := tx.rw.ExecContext(ctx, `UPDATE hosts SET
		ssh_host_key = pending_ssh_host_key,
		host_key_fingerprint = pending_host_key_fingerprint,
		host_key_state = 'confirmed',
		pending_ssh_host_key = '', pending_host_key_fingerprint = '',
		address_verified_at = ?, updated_at = ?
		WHERE id = ? AND lifecycle = 'pending'
		  AND host_key_state = 'pending_confirmation'
		  AND pending_host_key_fingerprint = ?`,
		databaseTime(tx.now), databaseTime(tx.now), id, fingerprint)
	if err != nil {
		return domain.Host{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.Host{}, fmt.Errorf("%w: pending host key does not match", ErrConflict)
	}
	return tx.GetHost(ctx, id)
}

// ChangePendingHostEndpoint replaces the editable SSH bootstrap target and
// discards trust and identities created by the unfinished enrollment attempt.
func (tx *PlatformTx) ChangePendingHostEndpoint(ctx context.Context, id domain.HostID,
	address string, port uint16) (domain.Host, error) {
	current, err := tx.GetHost(ctx, id)
	if err != nil {
		return domain.Host{}, err
	}
	return tx.changePendingHostEnrollment(ctx, current, current.ProviderProfile, address, port)
}

// ChangePendingHostEnrollment updates the uninstalled Host's target and driver
// together, keeping its Host and Provider identities stable.
func (tx *PlatformTx) ChangePendingHostEnrollment(ctx context.Context, id domain.HostID,
	profile domain.ProviderProfile, address string, port uint16) (domain.Host, error) {
	current, err := tx.GetHost(ctx, id)
	if err != nil {
		return domain.Host{}, err
	}
	return tx.changePendingHostEnrollment(ctx, current, profile, address, port)
}

func (tx *PlatformTx) changePendingHostEnrollment(ctx context.Context, current domain.Host,
	profile domain.ProviderProfile, address string, port uint16) (domain.Host, error) {
	if profile.ProviderKind() == "" {
		return domain.Host{}, fmt.Errorf("%w: provider profile is invalid", ErrInvalid)
	}
	address, err := canonicalSSHAddress(address)
	if err != nil {
		return domain.Host{}, err
	}
	if port == 0 {
		return domain.Host{}, fmt.Errorf("%w: SSH port must be between 1 and 65535", ErrInvalid)
	}
	if current.Lifecycle != domain.HostLifecyclePending || current.InstallationID != "" {
		return domain.Host{}, fmt.Errorf("%w: Host enrollment is already complete", ErrConflict)
	}
	if current.SSHAddress == address && current.SSHPort == port && current.ProviderProfile == profile {
		return current, nil
	}
	if current.ProviderProfile != profile {
		result, err := tx.rw.ExecContext(ctx, `UPDATE providers SET kind = ?, profile = ?, updated_at = ?
			WHERE id = ? AND state = 'disabled'
			AND NOT EXISTS (SELECT 1 FROM hosts WHERE provider_id = providers.id
				AND (id <> ? OR native_machine_id <> '' OR pve_cluster_identity <> ''))`,
			profile.ProviderKind(), profile, databaseTime(tx.now), current.ProviderID, current.ID)
		if err != nil {
			return domain.Host{}, dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return domain.Host{}, fmt.Errorf("%w: Host source is already in use", ErrConflict)
		}
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE hosts SET
		profile = ?, ssh_address = ?, ssh_port = ?, ssh_host_key = '', host_key_fingerprint = '',
		host_key_state = 'unprobed', pending_ssh_host_key = '', pending_host_key_fingerprint = '',
		pending_ssh_address = '', pending_ssh_port = NULL, address_verified_at = NULL, updated_at = ?
		WHERE id = ? AND lifecycle = 'pending' AND installation_id = ''`,
		profile.NodeProfile(), address, port, databaseTime(tx.now), current.ID)
	if err != nil {
		return domain.Host{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.Host{}, fmt.Errorf("%w: Host enrollment changed", ErrConflict)
	}
	if err := tx.RevokeHostIdentities(ctx, current.ID); err != nil {
		return domain.Host{}, err
	}
	if err := tx.RevokeHostControlIdentities(ctx, current.ID); err != nil {
		return domain.Host{}, err
	}
	return tx.GetHost(ctx, current.ID)
}

// ChangeEnrolledHostEndpoint activates a reachable SSH target that presents
// the pinned Host key. An outbound-only Host pins its first explicit target.
func (tx *PlatformTx) ChangeEnrolledHostEndpoint(ctx context.Context, id domain.HostID,
	address string, port uint16, authorizedKey string) (domain.Host, error) {
	address, err := canonicalSSHAddress(address)
	if err != nil {
		return domain.Host{}, err
	}
	if port == 0 {
		return domain.Host{}, fmt.Errorf("%w: SSH port must be between 1 and 65535", ErrInvalid)
	}
	key, fingerprint, err := parseEd25519Key(authorizedKey)
	if err != nil {
		return domain.Host{}, err
	}
	current, err := tx.GetHost(ctx, id)
	if err != nil {
		return domain.Host{}, err
	}
	if current.Lifecycle != domain.HostLifecycleEnrolled || current.InstallationID == "" {
		return domain.Host{}, fmt.Errorf("%w: Host is not enrolled", ErrConflict)
	}
	if current.SSHHostKey != "" &&
		(current.SSHHostKey != key || current.HostKeyFingerprint != fingerprint) {
		return domain.Host{}, fmt.Errorf("%w: SSH target does not match the pinned Host key", ErrConflict)
	}
	if current.SSHAddress == address && current.SSHPort == port &&
		current.SSHHostKey == key && current.HostKeyFingerprint == fingerprint &&
		current.HostKeyState == domain.HostKeyConfirmed {
		return current, nil
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE hosts SET
		ssh_address = ?, ssh_port = ?, ssh_host_key = ?, host_key_fingerprint = ?,
		host_key_state = 'confirmed', pending_ssh_host_key = '', pending_host_key_fingerprint = '',
		pending_ssh_address = '', pending_ssh_port = NULL, address_verified_at = ?, updated_at = ?
		WHERE id = ? AND lifecycle = 'enrolled' AND installation_id = ?`,
		address, port, key, fingerprint, databaseTime(tx.now), databaseTime(tx.now), id, current.InstallationID)
	if err != nil {
		return domain.Host{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.Host{}, fmt.Errorf("%w: Host endpoint changed", ErrConflict)
	}
	return tx.GetHost(ctx, id)
}

// CreateHostIdentity encrypts one generated Ed25519 private key for a Host.
func (tx *PlatformTx) CreateHostIdentity(ctx context.Context, hostID domain.HostID, publicKey string, privateKey []byte) (domain.HostIdentity, error) {
	if len(privateKey) == 0 {
		return domain.HostIdentity{}, fmt.Errorf("%w: host private key is required", ErrInvalid)
	}
	canonicalPublic, _, err := parseEd25519Key(publicKey)
	if err != nil {
		return domain.HostIdentity{}, err
	}
	parsedPrivate, err := ssh.ParseRawPrivateKey(privateKey)
	if err != nil {
		return domain.HostIdentity{}, fmt.Errorf("%w: host private key is invalid", ErrInvalid)
	}
	privateSigner, err := ssh.NewSignerFromKey(parsedPrivate)
	if err != nil || privateSigner.PublicKey().Type() != ssh.KeyAlgoED25519 {
		return domain.HostIdentity{}, fmt.Errorf("%w: host private key must be Ed25519", ErrInvalid)
	}
	derivedPublic := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(privateSigner.PublicKey())))
	if derivedPublic != canonicalPublic {
		return domain.HostIdentity{}, fmt.Errorf("%w: host public and private keys do not match", ErrInvalid)
	}
	if _, err := tx.GetHost(ctx, hostID); err != nil {
		return domain.HostIdentity{}, err
	}
	id, err := newID("host_identity")
	if err != nil {
		return domain.HostIdentity{}, err
	}
	var generation uint32
	if err := tx.rw.QueryRowContext(ctx, `SELECT COALESCE(MAX(generation), 0) + 1 FROM host_identities WHERE host_id = ?`, hostID).Scan(&generation); err != nil {
		return domain.HostIdentity{}, fmt.Errorf("allocate host identity version: %w", err)
	}
	envelope, err := tx.keyring.Seal("host-ssh-identity", []string{fmt.Sprint(hostID), id, fmt.Sprint(generation)}, privateKey)
	if err != nil {
		return domain.HostIdentity{}, err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO host_identities (
		id, host_id, public_key, private_key_ciphertext, cipher_version,
		generation, key_version, state, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, 'pending', ?)`,
		id, hostID, canonicalPublic, envelope.Ciphertext, envelope.CipherVersion,
		generation, envelope.KeyVersion, databaseTime(tx.now))
	if err != nil {
		return domain.HostIdentity{}, dbError(err)
	}
	return domain.HostIdentity{
		ID:                   id,
		HostID:               hostID,
		PublicKey:            canonicalPublic,
		PrivateKeyCiphertext: envelope.Ciphertext,
		CipherVersion:        envelope.CipherVersion,
		Generation:           generation,
		KeyVersion:           envelope.KeyVersion,
		State:                domain.HostIdentityPending,
		CreatedAt:            tx.now,
	}, nil
}

// ActivateHostIdentity atomically retires the previous identity and activates a pending one.
func (tx *PlatformTx) ActivateHostIdentity(ctx context.Context, hostID domain.HostID, identityID string) error {
	var state domain.HostIdentityState
	if err := tx.rw.QueryRowContext(ctx, `SELECT state FROM host_identities
		WHERE id = ? AND host_id = ?`, identityID, hostID).Scan(&state); err != nil {
		if errorsIsNoRows(err) {
			return fmt.Errorf("%w: Host identity not found", ErrConflict)
		}
		return err
	}
	if state == domain.HostIdentityActive {
		return nil
	}
	if state != domain.HostIdentityPending {
		return fmt.Errorf("%w: Host identity cannot be activated from %s", ErrConflict, state)
	}
	now := databaseTime(tx.now)
	result, err := tx.rw.ExecContext(ctx, `UPDATE host_identities
		SET state = 'retiring' WHERE host_id = ? AND state = 'active'`, hostID)
	if err != nil {
		return dbError(err)
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if changed == 0 {
		var lifecycle domain.HostLifecycle
		if err := tx.rw.QueryRowContext(ctx, `SELECT lifecycle FROM hosts WHERE id = ?`, hostID).Scan(&lifecycle); err != nil {
			return err
		}
		if lifecycle != domain.HostLifecyclePending {
			return fmt.Errorf("%w: active Host identity not found", ErrConflict)
		}
	}
	result, err = tx.rw.ExecContext(ctx, `UPDATE host_identities
		SET state = 'active', activated_at = ?, revoked_at = NULL
		WHERE id = ? AND host_id = ? AND state = 'pending'`, now, identityID, hostID)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: pending host identity not found", ErrConflict)
	}
	return nil
}

// RevokeHostIdentity removes encrypted private material after Node key removal is confirmed.
func (tx *PlatformTx) RevokeHostIdentity(ctx context.Context, hostID domain.HostID, identityID string) error {
	var state domain.HostIdentityState
	if err := tx.rw.QueryRowContext(ctx, `SELECT state FROM host_identities
		WHERE id = ? AND host_id = ?`, identityID, hostID).Scan(&state); err != nil {
		if errorsIsNoRows(err) {
			return ErrNotFound
		}
		return err
	}
	if state == domain.HostIdentityRevoked {
		return nil
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE host_identities SET
		state = 'revoked', private_key_ciphertext = decode('', 'hex'), revoked_at = ?
		WHERE id = ? AND host_id = ? AND state IN ('pending', 'active', 'retiring')`,
		databaseTime(tx.now), identityID, hostID)
	if err != nil {
		return dbError(err)
	}
	return requireChanged(result)
}

// RevokeHostIdentities removes every usable Manager SSH identity for a Host.
func (tx *PlatformTx) RevokeHostIdentities(ctx context.Context, hostID domain.HostID) error {
	if hostID <= 0 {
		return fmt.Errorf("%w: Host identity is invalid", ErrInvalid)
	}
	_, err := tx.rw.ExecContext(ctx, `UPDATE host_identities SET
		state = 'revoked', private_key_ciphertext = decode('', 'hex'), revoked_at = ?
		WHERE host_id = ? AND state IN ('pending', 'active', 'retiring')`,
		databaseTime(tx.now), hostID)
	return dbError(err)
}

// DiscardHostSSHBootstrap removes uninstalled SSH trust when a pending Host
// completes enrollment through another trust path.
func (tx *PlatformTx) DiscardHostSSHBootstrap(ctx context.Context, hostID domain.HostID) error {
	if hostID <= 0 {
		return fmt.Errorf("%w: Host is invalid", ErrInvalid)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE hosts SET
		ssh_address = '', ssh_port = 0, ssh_host_key = '', host_key_fingerprint = '',
		host_key_state = 'unprobed', pending_ssh_host_key = '', pending_host_key_fingerprint = '',
		pending_ssh_address = '', pending_ssh_port = NULL, address_verified_at = NULL, updated_at = ?
		WHERE id = ? AND lifecycle = 'pending'`, databaseTime(tx.now), hostID)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: Host SSH bootstrap cannot be discarded", ErrConflict)
	}
	_, err = tx.rw.ExecContext(ctx, `UPDATE host_identities SET
		state = 'revoked', private_key_ciphertext = decode('', 'hex'), revoked_at = ?
		WHERE host_id = ? AND state = 'pending'`, databaseTime(tx.now), hostID)
	return dbError(err)
}

// HostIdentityPrivateKey returns one exact non-revoked identity and a caller-owned
// plaintext copy for staged authentication.
func (s *Platform) HostIdentityPrivateKey(ctx context.Context, hostID domain.HostID,
	identityID string) (domain.HostIdentity, []byte, error) {
	return s.hostIdentityPrivateKey(ctx, hostID, identityID, "")
}

func (s *Platform) hostIdentityPrivateKey(ctx context.Context, hostID domain.HostID,
	identityID string, requiredState domain.HostIdentityState) (domain.HostIdentity, []byte, error) {
	var identity domain.HostIdentity
	var ciphertext []byte
	var created time.Time
	var activated, revoked sql.NullTime
	query := `SELECT id, host_id, public_key, private_key_ciphertext, cipher_version,
		generation, key_version, state, created_at, activated_at, revoked_at
		FROM host_identities WHERE host_id = ? AND id = ? AND state <> 'revoked'`
	args := []any{hostID, identityID}
	if requiredState != "" {
		query += ` AND state = ?`
		args = append(args, requiredState)
	}
	err := s.db.QueryRowContext(ctx, query, args...).Scan(
		&identity.ID, &identity.HostID, &identity.PublicKey, &ciphertext,
		&identity.CipherVersion, &identity.Generation, &identity.KeyVersion,
		&identity.State, &created, &activated, &revoked)
	if errorsIsNoRows(err) {
		return domain.HostIdentity{}, nil, ErrNotFound
	}
	if err != nil {
		return domain.HostIdentity{}, nil, fmt.Errorf("read Host identity: %w", err)
	}
	identity.CreatedAt, err = readTime(created)
	if err != nil {
		return domain.HostIdentity{}, nil, err
	}
	identity.ActivatedAt, err = timePtr(activated)
	if err != nil {
		return domain.HostIdentity{}, nil, err
	}
	identity.RevokedAt, err = timePtr(revoked)
	if err != nil {
		return domain.HostIdentity{}, nil, err
	}
	privateKey, err := s.keyring.Open(credential.Envelope{
		CipherVersion: identity.CipherVersion, KeyVersion: identity.KeyVersion, Ciphertext: ciphertext,
	}, "host-ssh-identity", []string{fmt.Sprint(hostID), identity.ID, fmt.Sprint(identity.Generation)})
	if err != nil {
		return domain.HostIdentity{}, nil, err
	}
	return identity, privateKey, nil
}

// ActiveHostIdentity returns public metadata for the sole active key.
func (s *Platform) ActiveHostIdentity(ctx context.Context, hostID domain.HostID) (domain.HostIdentity, error) {
	var identity domain.HostIdentity
	var created time.Time
	var activated, revoked sql.NullTime
	err := s.db.QueryRowContext(ctx, `SELECT id, host_id, public_key, cipher_version,
		generation, key_version, state, created_at, activated_at, revoked_at
		FROM host_identities WHERE host_id = ? AND state = 'active'`, hostID).Scan(
		&identity.ID, &identity.HostID, &identity.PublicKey, &identity.CipherVersion,
		&identity.Generation, &identity.KeyVersion, &identity.State,
		&created, &activated, &revoked)
	if errorsIsNoRows(err) {
		return domain.HostIdentity{}, ErrNotFound
	}
	if err != nil {
		return domain.HostIdentity{}, fmt.Errorf("read active Host identity: %w", err)
	}
	identity.CreatedAt, err = readTime(created)
	if err != nil {
		return domain.HostIdentity{}, err
	}
	identity.ActivatedAt, err = timePtr(activated)
	if err != nil {
		return domain.HostIdentity{}, err
	}
	identity.RevokedAt, err = timePtr(revoked)
	return identity, err
}

// EnrollmentHostIdentity returns the newest dedicated identity for a pending
// Host. The decrypted copy is owned by the caller and must be cleared.
func (s *Platform) EnrollmentHostIdentity(ctx context.Context, hostID domain.HostID) (domain.HostIdentity, []byte, error) {
	var identity domain.HostIdentity
	var ciphertext []byte
	var activated, revoked sql.NullTime
	var created time.Time
	err := s.db.QueryRowContext(ctx, `SELECT hi.id, hi.host_id, hi.public_key,
		hi.private_key_ciphertext, hi.cipher_version, hi.generation, hi.key_version,
		hi.state, hi.created_at, hi.activated_at, hi.revoked_at
		FROM host_identities hi
		JOIN hosts h ON h.id = hi.host_id
		WHERE hi.host_id = ? AND h.lifecycle = 'pending'
		  AND hi.state IN ('pending', 'active')
		ORDER BY hi.generation DESC LIMIT 1`, hostID).Scan(
		&identity.ID, &identity.HostID, &identity.PublicKey, &ciphertext,
		&identity.CipherVersion, &identity.Generation, &identity.KeyVersion,
		&identity.State, &created, &activated, &revoked)
	if errorsIsNoRows(err) {
		return domain.HostIdentity{}, nil, ErrNotFound
	}
	if err != nil {
		return domain.HostIdentity{}, nil, fmt.Errorf("read enrollment Host identity: %w", err)
	}
	identity.CreatedAt, err = readTime(created)
	if err != nil {
		return domain.HostIdentity{}, nil, err
	}
	identity.ActivatedAt, err = timePtr(activated)
	if err != nil {
		return domain.HostIdentity{}, nil, err
	}
	identity.RevokedAt, err = timePtr(revoked)
	if err != nil {
		return domain.HostIdentity{}, nil, err
	}
	privateKey, err := s.keyring.Open(credential.Envelope{
		CipherVersion: identity.CipherVersion, KeyVersion: identity.KeyVersion, Ciphertext: ciphertext,
	}, "host-ssh-identity", []string{fmt.Sprint(hostID), identity.ID, fmt.Sprint(identity.Generation)})
	if err != nil {
		return domain.HostIdentity{}, nil, err
	}
	return identity, privateKey, nil
}

// markHostEnrolled records Node identity only as the final step of a
// profile-specific enrollment transaction.
func (tx *PlatformTx) markHostEnrolled(ctx context.Context, id domain.HostID, hello nodeproto.HelloResponse, probe nodeproto.ProviderProbeResponse) (domain.Host, error) {
	if hello.InstallationID == "" || !validHostTarget(hello.OperatingSystem, hello.Architecture) || hello.Version == "" || !validSHA256Digest(hello.ReleaseDigest) {
		return domain.Host{}, fmt.Errorf("%w: installation id and signed Node release are required", ErrInvalid)
	}
	if err := probe.Capabilities.Validate(); err != nil {
		return domain.Host{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if err := probe.RepositorySupport.Validate(); err != nil {
		return domain.Host{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	var machineID, clusterIdentity, nodeName string
	switch probe.Profile {
	case domain.NodeProfileNativeQEMU:
		machineID = probe.Native.HostIdentity
	case domain.NodeProfilePVE:
		clusterIdentity, nodeName = probe.PVE.ClusterIdentity, probe.PVE.NodeName
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE hosts SET
		installation_id = ?, operating_system = ?, architecture = ?, version = ?,
		native_machine_id = ?, pve_cluster_identity = ?, pve_node_name = ?,
		release_digest = ?,
		capabilities = ?, object_drivers = ?, pbs_supported = ?, lifecycle = 'enrolled',
		host_key_state = CASE
			WHEN ssh_host_key <> '' AND host_key_fingerprint <> '' THEN 'confirmed'
			ELSE 'unprobed'
		END,
		pending_ssh_host_key = '', pending_host_key_fingerprint = '',
		pending_ssh_address = '', pending_ssh_port = NULL,
		maintenance = FALSE, last_seen_at = ?, updated_at = ?
		WHERE id = ? AND lifecycle = 'pending'`,
		hello.InstallationID, hello.OperatingSystem, hello.Architecture, hello.Version,
		machineID, clusterIdentity, nodeName, hello.ReleaseDigest,
		textArray(probe.Capabilities), textArray(probe.RepositorySupport.ObjectDrivers), probe.RepositorySupport.PBS,
		databaseTime(tx.now), databaseTime(tx.now), id)
	if err != nil {
		return domain.Host{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.Host{}, fmt.Errorf("%w: Host trust establishment is incomplete", ErrConflict)
	}
	return tx.GetHost(ctx, id)
}

// RecordHostHeartbeat updates only the exact enrolled installation; a copied
// key or reinstalled Node cannot silently take over an existing Host record.
func (tx *PlatformTx) RecordHostHeartbeat(ctx context.Context, id domain.HostID, installationID, operatingSystem, architecture, version, releaseDigest string, supportedCapabilities domain.CapabilitySet) error {
	if installationID == "" || !validHostTarget(operatingSystem, architecture) || version == "" || !validSHA256Digest(releaseDigest) {
		return fmt.Errorf("%w: installation id and signed Node release are required", ErrInvalid)
	}
	if err := supportedCapabilities.Validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	host, err := tx.GetHost(ctx, id)
	if err != nil {
		return err
	}
	capabilities := intersectCapabilities(host.Capabilities, supportedCapabilities)
	result, err := tx.rw.ExecContext(ctx, `UPDATE hosts SET
		version = ?, release_digest = ?, capabilities = ?, last_seen_at = ?, updated_at = ?
		WHERE id = ? AND installation_id = ? AND operating_system = ? AND architecture = ?
		  AND lifecycle = 'enrolled'`,
		version, releaseDigest, textArray(capabilities), databaseTime(tx.now), databaseTime(tx.now),
		id, installationID, operatingSystem, architecture)
	if err != nil {
		return dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: Host installation identity changed", ErrConflict)
	}
	return nil
}

func validHostTarget(operatingSystem, architecture string) bool {
	return operatingSystem == "linux" && (architecture == "amd64" || architecture == "arm64")
}

// SetHostMaintenance changes only the reversible operator intent. Enrollment,
// health and removal remain separate facts.
func (tx *PlatformTx) SetHostMaintenance(ctx context.Context, id domain.HostID, maintenance bool) (domain.Host, error) {
	result, err := tx.rw.ExecContext(ctx, `UPDATE hosts SET maintenance = ?, updated_at = ?
		WHERE id = ? AND lifecycle = 'enrolled' AND maintenance <> ?
		AND NOT EXISTS (SELECT 1 FROM operation_resources resource JOIN operations operation ON operation.id = resource.operation_id
			WHERE resource.resource_kind = 'host' AND resource.resource_id = CAST(hosts.id AS TEXT)
			AND operation.type = 'host.remove' AND operation.state NOT IN ('succeeded', 'failed', 'cancelled'))`,
		maintenance, databaseTime(tx.now), id, maintenance)
	if err != nil {
		return domain.Host{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.Host{}, fmt.Errorf("%w: Host maintenance state did not change", ErrConflict)
	}
	host, err := tx.GetHost(ctx, id)
	if err == nil && !maintenance {
		err = tx.refreshEmergencyBlocks(ctx, id)
	}
	return host, err
}

// RemoveHost releases management records after the Host has no instances.
func (tx *PlatformTx) RemoveHost(ctx context.Context, id domain.HostID) (domain.Host, error) {
	var pending bool
	if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM server_preallocations WHERE host_id = ? AND operation_id IS NULL)`, id).Scan(&pending); err != nil {
		return domain.Host{}, err
	}
	if pending {
		return domain.Host{}, fmt.Errorf("%w: cancel pending Server installations before removing this Host", ErrConflict)
	}
	if err := tx.retireHostStorage(ctx, id); err != nil {
		return domain.Host{}, err
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE hosts SET
		lifecycle = 'removed', enabled = FALSE, maintenance = FALSE, updated_at = ?
		WHERE id = ? AND lifecycle IN ('pending', 'enrolled')`,
		databaseTime(tx.now), id)
	if err != nil {
		return domain.Host{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.Host{}, fmt.Errorf("%w: Host removal is blocked", ErrConflict)
	}
	if err := tx.releaseHostAddresses(ctx, id); err != nil {
		return domain.Host{}, err
	}
	if err := tx.closeHostMeterSources(ctx, id); err != nil {
		return domain.Host{}, err
	}
	if _, err := tx.rw.ExecContext(ctx, `DELETE FROM network_host_bindings WHERE host_id = ?`, id); err != nil {
		return domain.Host{}, dbError(err)
	}
	return tx.GetHost(ctx, id)
}

const hostSelect = `SELECT
		id, provider_id, availability_zone_id,
		(SELECT name FROM availability_zones WHERE id = hosts.availability_zone_id),
		name, guest_timezone, ssh_address, ssh_port, data_plane_address,
	ssh_host_key, host_key_fingerprint, host_key_state,
	pending_ssh_address, pending_ssh_port, pending_host_key_fingerprint,
		installation_id, operating_system, architecture,
		pve_cluster_identity, pve_node_name,
		profile, (SELECT profile FROM providers WHERE id = hosts.provider_id),
			lifecycle, enabled, maintenance,
		ksm_enabled, ksm_override, ksm_revision, ksm_source_revision,
		vcpu_limit, memory_limit_bytes, storage_limit_bytes, capacity_policy_revision,
	virtualization_defaults_json, virtualization_overrides_json, virtualization_defaults_revision,
	virtualization_defaults_source_revision,
	traffic_policy_json, traffic_policy_overrides_json, traffic_policy_revision, traffic_policy_source_revision,
	version,
	release_digest, capabilities, object_drivers, pbs_supported,
	address_verified_at, last_seen_at, created_at, updated_at
	FROM hosts`

func scanPlatformHost(scanner scanner) (domain.Host, error) {
	var host domain.Host
	var pendingAddress string
	var pendingPort sql.NullInt64
	var virtualizationDefaultsJSON string
	var virtualizationOverridesJSON string
	var trafficPolicyJSON string
	var trafficPolicyOverridesJSON string
	var memoryLimit, storageLimit databaseBytes
	var addressVerified sql.NullTime
	var lastSeen sql.NullTime
	var createdAt time.Time
	var updatedAt time.Time
	var ksmOverride sql.NullBool
	if err := scanner.Scan(
		&host.ID, &host.ProviderID, &host.AvailabilityZoneID, &host.AvailabilityZoneName,
		&host.Name, &host.GuestTimezone, &host.SSHAddress, &host.SSHPort,
		&host.DataPlaneAddress, &host.SSHHostKey, &host.HostKeyFingerprint,
		&host.HostKeyState, &pendingAddress, &pendingPort, &host.PendingFingerprint,
		&host.InstallationID, &host.OperatingSystem, &host.Architecture,
		&host.PVEClusterIdentity, &host.PVENodeName,
		&host.Profile, &host.ProviderProfile, &host.Lifecycle, &host.Enabled, &host.Maintenance,
		&host.KSM.Enabled, &ksmOverride, &host.KSM.Revision, &host.KSM.SourceRevision,
		&host.CapacityLimits.VCPUs, &memoryLimit, &storageLimit, &host.CapacityPolicyRevision,
		&virtualizationDefaultsJSON, &virtualizationOverridesJSON, &host.VirtualizationDefaultsRevision,
		&host.VirtualizationDefaultsSourceRevision,
		&trafficPolicyJSON, &trafficPolicyOverridesJSON, &host.TrafficPolicyRevision, &host.TrafficPolicySourceRevision,
		&host.Version,
		&host.ReleaseDigest,
		scanTextArray(&host.Capabilities), scanTextArray(&host.RepositorySupport.ObjectDrivers), &host.RepositorySupport.PBS,
		&addressVerified, &lastSeen, &createdAt, &updatedAt,
	); err != nil {
		return domain.Host{}, err
	}
	if host.ProviderProfile.NodeProfile() != host.Profile {
		return domain.Host{}, fmt.Errorf("stored Host Provider profile is invalid")
	}
	if ksmOverride.Valid {
		host.KSM.Override = new(ksmOverride.Bool)
	}
	if err := host.KSM.Validate(); err != nil {
		return domain.Host{}, err
	}
	memoryBytes, err := readDBBytes(memoryLimit)
	if err != nil {
		return domain.Host{}, err
	}
	host.CapacityLimits.MemoryBytes = memoryBytes
	storageBytes, err := readDBBytes(storageLimit)
	if err != nil {
		return domain.Host{}, err
	}
	host.CapacityLimits.StorageBytes = storageBytes
	if err := host.CapacityLimits.Validate(); err != nil {
		return domain.Host{}, err
	}
	if pendingAddress != "" && pendingPort.Valid {
		host.PendingSSHAddress = &domain.SSHAddress{Host: pendingAddress, Port: uint16(pendingPort.Int64)}
	}
	if err := host.Capabilities.Validate(); err != nil {
		return domain.Host{}, fmt.Errorf("validate host capabilities: %w", err)
	}
	if err := json.Unmarshal([]byte(virtualizationDefaultsJSON), &host.VirtualizationDefaults); err != nil ||
		host.VirtualizationDefaults.Validate() != nil {
		return domain.Host{}, fmt.Errorf("decode Host virtualization defaults")
	}
	if json.Unmarshal([]byte(virtualizationOverridesJSON), &host.VirtualizationOverrides) != nil ||
		host.VirtualizationOverrides.Validate() != nil {
		return domain.Host{}, fmt.Errorf("decode Host virtualization overrides")
	}
	if err := json.Unmarshal([]byte(trafficPolicyJSON), &host.TrafficPolicy); err != nil ||
		host.TrafficPolicy.Validate() != nil {
		return domain.Host{}, fmt.Errorf("decode Host traffic policy")
	}
	if json.Unmarshal([]byte(trafficPolicyOverridesJSON), &host.TrafficPolicyOverrides) != nil ||
		host.TrafficPolicyOverrides.Validate() != nil {
		return domain.Host{}, fmt.Errorf("decode Host traffic policy overrides")
	}
	if err := host.RepositorySupport.Validate(); err != nil {
		return domain.Host{}, fmt.Errorf("validate Host Repository support: %w", err)
	}
	host.AddressVerifiedAt, err = timePtr(addressVerified)
	if err != nil {
		return domain.Host{}, err
	}
	host.LastSeenAt, err = timePtr(lastSeen)
	if err != nil {
		return domain.Host{}, err
	}
	host.CreatedAt, err = readTime(createdAt)
	if err != nil {
		return domain.Host{}, err
	}
	host.UpdatedAt, err = readTime(updatedAt)
	return host, err
}

func parseEd25519Key(raw string) (canonical string, fingerprint string, err error) {
	key, _, _, trailing, err := ssh.ParseAuthorizedKey([]byte(raw))
	if err != nil || len(strings.TrimSpace(string(trailing))) != 0 {
		return "", "", fmt.Errorf("%w: SSH host key is invalid", ErrInvalid)
	}
	if key.Type() != ssh.KeyAlgoED25519 {
		return "", "", fmt.Errorf("%w: only Ed25519 SSH keys are accepted", ErrInvalid)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))), ssh.FingerprintSHA256(key), nil
}

func canonicalSSHAddress(raw string) (string, error) {
	if raw == "" || strings.TrimSpace(raw) != raw || len(raw) > 253 || strings.ContainsAny(raw, "/@?#") {
		return "", fmt.Errorf("%w: SSH address must be a host name or IP address", ErrInvalid)
	}
	if address, err := netip.ParseAddr(raw); err == nil {
		return address.String(), nil
	}
	hostname := strings.TrimSuffix(strings.ToLower(raw), ".")
	labels := strings.Split(hostname, ".")
	for _, label := range labels {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", fmt.Errorf("%w: SSH host name is invalid", ErrInvalid)
		}
		for _, character := range label {
			if character != '-' && (character < 'a' || character > 'z') && (character < '0' || character > '9') {
				return "", fmt.Errorf("%w: SSH host name is invalid", ErrInvalid)
			}
		}
	}
	return hostname, nil
}

func (s *Platform) pendingHostOperations(ctx context.Context, kind domain.OperationType, limit int) ([]domain.OperationID, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM operations operation
		WHERE type = ? AND `+activeOperationSQL+` AND state <> 'cancel_requested'
		ORDER BY created_at, id LIMIT ?`, kind, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := make([]domain.OperationID, 0, limit)
	for rows.Next() {
		var id domain.OperationID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
