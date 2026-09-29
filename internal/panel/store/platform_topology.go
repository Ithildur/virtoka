package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

// EnrollPVEHost commits Node identity, PVE cluster membership, and capability
// aggregation together. A Host cannot become usable with an unknown control
// domain.
func (tx *PlatformTx) EnrollPVEHost(ctx context.Context, hostID domain.HostID, hello nodeproto.HelloResponse, probe nodeproto.ProviderProbeResponse) (domain.Host, error) {
	if hello.Profile != domain.NodeProfilePVE ||
		probe.ValidateFor(hello.Profile, hello.Capabilities) != nil {
		return domain.Host{}, fmt.Errorf("%w: PVE enrollment facts are inconsistent", ErrInvalid)
	}
	host, err := tx.GetHost(ctx, hostID)
	if err != nil {
		return domain.Host{}, err
	}
	provider, err := tx.GetProvider(ctx, host.ProviderID)
	if err != nil {
		return domain.Host{}, err
	}
	if host.Profile != domain.NodeProfilePVE || provider.Kind != domain.ProviderKindPVE ||
		provider.State != domain.ProviderStateDisabled {
		return domain.Host{}, fmt.Errorf("%w: PVE Provider must remain disabled during enrollment", ErrConflict)
	}
	var existingCluster string
	err = tx.rw.QueryRowContext(ctx, `SELECT cluster_identity FROM provider_topologies WHERE provider_id = ?`, host.ProviderID).Scan(&existingCluster)
	if err != nil && !errorsIsNoRows(err) {
		return domain.Host{}, err
	}
	if err == nil && existingCluster != probe.PVE.ClusterIdentity {
		return domain.Host{}, fmt.Errorf("%w: Host belongs to a different PVE cluster", ErrConflict)
	}
	probeRaw, err := json.Marshal(probe)
	if err != nil {
		return domain.Host{}, err
	}
	revision := sha256.Sum256(probeRaw)
	nodes, err := json.Marshal(probe.PVE.Nodes)
	if err != nil {
		return domain.Host{}, err
	}
	quorumState := "unavailable"
	if strings.HasPrefix(probe.PVE.ClusterIdentity, "standalone:") {
		quorumState = "standalone"
	} else if probe.PVE.Quorate {
		quorumState = "quorate"
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO provider_topologies (
		provider_id, cluster_identity, quorum_state, topology_revision, observed_at
	) VALUES (?, ?, ?, ?, ?)
	ON CONFLICT(provider_id) DO UPDATE SET quorum_state = excluded.quorum_state,
		topology_revision = excluded.topology_revision, observed_at = excluded.observed_at
	WHERE provider_topologies.cluster_identity = excluded.cluster_identity`,
		host.ProviderID, probe.PVE.ClusterIdentity, quorumState,
		"sha256:"+hex.EncodeToString(revision[:]), databaseTime(probe.CapturedAt))
	if err != nil {
		return domain.Host{}, dbError(err)
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO pve_host_facts (
		host_id, provider_id, pve_version, cpu_types, nodes_json, observed_at
	) VALUES (?, ?, ?, ?, ?, ?)`, hostID, host.ProviderID,
		probe.PVE.Version, textArray(probe.PVE.CPUTypes), string(nodes), databaseTime(probe.CapturedAt))
	if err != nil {
		return domain.Host{}, dbError(err)
	}
	defaults, changed, err := pveEnrollmentDefaults(host.VirtualizationDefaults,
		hello.Architecture, probe.PVE.CPUTypes)
	if err != nil {
		return domain.Host{}, err
	}
	if changed {
		global, revision, err := tx.GlobalVirtualizationDefaults(ctx)
		if err != nil {
			return domain.Host{}, err
		}
		if revision != host.VirtualizationDefaultsSourceRevision {
			return domain.Host{}, fmt.Errorf("%w: global virtualization defaults changed during enrollment", ErrConflict)
		}
		overrides := domain.VirtualizationOverridesFor(global, defaults)
		raw, err := json.Marshal(defaults)
		if err != nil {
			return domain.Host{}, err
		}
		overridesRaw, err := json.Marshal(overrides)
		if err != nil {
			return domain.Host{}, err
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE hosts SET virtualization_defaults_json = ?,
			virtualization_overrides_json = ?,
			virtualization_defaults_revision = virtualization_defaults_revision + 1, updated_at = ?
			WHERE id = ? AND lifecycle = 'pending'`, string(raw), string(overridesRaw), databaseTime(tx.now), hostID)
		if err != nil {
			return domain.Host{}, dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return domain.Host{}, fmt.Errorf("%w: PVE Host defaults changed during enrollment", ErrConflict)
		}
	}
	enrolled, err := tx.markHostEnrolled(ctx, hostID, hello, probe)
	if err != nil {
		return domain.Host{}, err
	}
	if err := tx.refreshProviderCapabilities(ctx, host.ProviderID); err != nil {
		return domain.Host{}, err
	}
	if _, err := tx.ActivateProvider(ctx, host.ProviderID); err != nil {
		return domain.Host{}, err
	}
	return tx.GetHost(ctx, enrolled.ID)
}

func pveEnrollmentDefaults(current domain.VirtualizationDefaults, architecture string,
	cpuTypes []string) (domain.VirtualizationDefaults, bool, error) {
	if architecture != "amd64" && architecture != "arm64" || len(cpuTypes) == 0 {
		return domain.VirtualizationDefaults{}, false, fmt.Errorf("%w: PVE Host architecture or CPU capability is unsupported", ErrInvalid)
	}
	updated := current
	if architecture == "arm64" {
		updated.QEMU.MachineFamily = "virt"
		updated.QEMU.CPUType = ""
		for _, candidate := range []string{"host", "cortex-a57", "max"} {
			if slices.Contains(cpuTypes, candidate) {
				updated.QEMU.CPUType = candidate
				break
			}
		}
		if updated.QEMU.CPUType == "" {
			updated.QEMU.CPUType = cpuTypes[0]
		}
	} else {
		if updated.QEMU.MachineFamily == "virt" {
			updated.QEMU.MachineFamily = "q35"
		}
		if updated.QEMU.CPUType == "kvm64" && slices.Contains(cpuTypes, domain.CPUTypePortableV2AES) {
			updated.QEMU.CPUType = domain.CPUTypePortableV2AES
		}
		if !slices.Contains(cpuTypes, updated.QEMU.CPUType) {
			updated.QEMU.CPUType = ""
			for _, candidate := range []string{domain.CPUTypePortableV2AES, "kvm64", "host"} {
				if slices.Contains(cpuTypes, candidate) {
					updated.QEMU.CPUType = candidate
					break
				}
			}
			if updated.QEMU.CPUType == "" {
				updated.QEMU.CPUType = cpuTypes[0]
			}
		}
	}
	if updated.Validate() != nil || !slices.Contains(cpuTypes, updated.QEMU.CPUType) {
		return domain.VirtualizationDefaults{}, false, fmt.Errorf("%w: PVE Host cannot supply usable virtualization defaults", ErrInvalid)
	}
	return updated, updated != current, nil
}

func nativeEnrollmentDefaults(current domain.VirtualizationDefaults, architecture string,
	machines []domain.NativeMachineCapability) (domain.VirtualizationDefaults, bool, error) {
	guestArchitecture := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[architecture]
	if guestArchitecture == "" {
		return domain.VirtualizationDefaults{}, false, fmt.Errorf("%w: Native Host architecture is unsupported", ErrInvalid)
	}
	candidates := make([]domain.NativeMachineCapability, 0, len(machines))
	for _, machine := range machines {
		if machine.Architecture == guestArchitecture && domain.ValidNativeMachine(machine.Architecture, machine.Machine) && nativeMachineHasUsableDisk(machine) {
			candidates = append(candidates, machine)
		}
	}
	if len(candidates) == 0 {
		return domain.VirtualizationDefaults{}, false, fmt.Errorf("%w: Native Host has no usable machine capability for its architecture", ErrInvalid)
	}
	for _, machine := range candidates {
		if nativeDefaultsSupported(current.QEMU, machine) {
			return current, false, nil
		}
	}
	selected := candidates[len(candidates)-1]
	for index := len(candidates) - 1; index >= 0; index-- {
		machine := candidates[index]
		if nativeMachineFamily(machine.Machine) == current.QEMU.MachineFamily &&
			machine.SupportsQEMUDisk(current.QEMU.SystemDisk) {
			selected = machine
			break
		}
	}
	updated := current
	updated.QEMU.MachineFamily = nativeMachineFamily(selected.Machine)
	if !slices.Contains(selected.CPUTypes, updated.QEMU.CPUType) {
		updated.QEMU.CPUType = selected.DefaultCPUType
		if guestArchitecture == "x86_64" && slices.Contains(selected.CPUTypes, "kvm64") {
			updated.QEMU.CPUType = "kvm64"
		}
	}
	if !slices.Contains(selected.DiskBuses, updated.QEMU.SystemDisk.Bus) {
		for _, bus := range []string{"scsi", "virtio", "sata"} {
			if slices.Contains(selected.DiskBuses, bus) {
				updated.QEMU.SystemDisk.Bus = bus
				break
			}
		}
		if !slices.Contains(selected.DiskBuses, updated.QEMU.SystemDisk.Bus) {
			updated.QEMU.SystemDisk.Bus = selected.DiskBuses[0]
		}
	}
	if updated.QEMU.SystemDisk.Bus == "virtio" {
		updated.QEMU.SystemDisk.SSD = false
	}
	if updated.QEMU.SystemDisk.Bus == "sata" {
		updated.QEMU.SystemDisk.IOThread = false
	}
	if updated.QEMU.SystemDisk.IOThread && !selected.IOThreads {
		updated.QEMU.SystemDisk.IOThread = false
	}
	if updated.QEMU.GuestAgent && !selected.GuestAgentChannel {
		updated.QEMU.GuestAgent = false
	}
	if updated.Validate() != nil || !nativeDefaultsSupported(updated.QEMU, selected) {
		return domain.VirtualizationDefaults{}, false, fmt.Errorf("%w: Native Host cannot supply usable virtualization defaults", ErrInvalid)
	}
	return updated, updated != current, nil
}

func nativeMachineHasUsableDisk(machine domain.NativeMachineCapability) bool {
	for _, bus := range []string{"scsi", "virtio", "sata"} {
		if machine.SupportsQEMUDisk(domain.QEMUDiskPolicy{Bus: bus, Cache: "none", IO: "threads"}) {
			return true
		}
	}
	return false
}

func nativeDefaultsSupported(defaults domain.QEMUDefaults, machine domain.NativeMachineCapability) bool {
	return nativeMachineFamily(machine.Machine) == defaults.MachineFamily &&
		slices.Contains(machine.CPUTypes, defaults.CPUType) &&
		machine.SupportsQEMUDisk(defaults.SystemDisk) &&
		(!defaults.GuestAgent || machine.GuestAgentChannel)
}

// EnrollNativeHost commits one independently authenticated libvirt/KVM Host
// into a Native compute pool. A machine can have only one current Host.
func (tx *PlatformTx) EnrollNativeHost(ctx context.Context, hostID domain.HostID, hello nodeproto.HelloResponse, probe nodeproto.ProviderProbeResponse) (domain.Host, error) {
	if hello.Profile != domain.NodeProfileNativeQEMU ||
		probe.ValidateFor(hello.Profile, hello.Capabilities) != nil {
		return domain.Host{}, fmt.Errorf("%w: Native enrollment facts are inconsistent", ErrInvalid)
	}
	host, err := tx.GetHost(ctx, hostID)
	if err != nil {
		return domain.Host{}, err
	}
	providerRecord, err := tx.GetProvider(ctx, host.ProviderID)
	if err != nil {
		return domain.Host{}, err
	}
	if host.Profile != domain.NodeProfileNativeQEMU || providerRecord.Kind != domain.ProviderKindNativeQEMU ||
		providerRecord.State != domain.ProviderStateDisabled {
		return domain.Host{}, fmt.Errorf("%w: Native Provider must remain disabled during enrollment", ErrConflict)
	}
	if err := tx.storeNativeHostFacts(ctx, hostID, host.ProviderID, probe); err != nil {
		return domain.Host{}, err
	}
	defaults, changed := host.VirtualizationDefaults, false
	if probe.Capabilities.Has(domain.CapabilityServerProvision) {
		defaults, changed, err = nativeEnrollmentDefaults(host.VirtualizationDefaults,
			hello.Architecture, probe.Native.Machines)
		if err != nil {
			return domain.Host{}, err
		}
	}
	if changed {
		global, revision, err := tx.GlobalVirtualizationDefaults(ctx)
		if err != nil {
			return domain.Host{}, err
		}
		if revision != host.VirtualizationDefaultsSourceRevision {
			return domain.Host{}, fmt.Errorf("%w: global virtualization defaults changed during enrollment", ErrConflict)
		}
		overrides := domain.VirtualizationOverridesFor(global, defaults)
		raw, err := json.Marshal(defaults)
		if err != nil {
			return domain.Host{}, err
		}
		overridesRaw, err := json.Marshal(overrides)
		if err != nil {
			return domain.Host{}, err
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE hosts SET virtualization_defaults_json = ?,
			virtualization_overrides_json = ?,
			virtualization_defaults_revision = virtualization_defaults_revision + 1, updated_at = ?
			WHERE id = ? AND lifecycle = 'pending'`, string(raw), string(overridesRaw), databaseTime(tx.now), hostID)
		if err != nil {
			return domain.Host{}, dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return domain.Host{}, fmt.Errorf("%w: Native Host defaults changed during enrollment", ErrConflict)
		}
	}
	enrolled, err := tx.markHostEnrolled(ctx, hostID, hello, probe)
	if err != nil {
		return domain.Host{}, err
	}
	if err := tx.refreshProviderCapabilities(ctx, host.ProviderID); err != nil {
		return domain.Host{}, err
	}
	if _, err := tx.ActivateProvider(ctx, host.ProviderID); err != nil {
		return domain.Host{}, err
	}
	return tx.GetHost(ctx, enrolled.ID)
}

// ReconcilePVEProbe updates one enrolled Host only when its immutable cluster
// and node identity still match. A topology move freezes the whole Provider;
// it is never repaired by silently moving the Host between control domains.
func (tx *PlatformTx) ReconcilePVEProbe(ctx context.Context, hostID domain.HostID, installationID string, probe nodeproto.ProviderProbeResponse) error {
	if hostID <= 0 || installationID == "" || probe.Validate() != nil ||
		probe.Profile != domain.NodeProfilePVE || probe.PVE == nil {
		return fmt.Errorf("%w: PVE probe reconciliation input is invalid", ErrInvalid)
	}
	var providerID domain.ProviderID
	var storedInstallation, storedCluster, storedNode string
	if err := tx.rw.QueryRowContext(ctx, `SELECT host.provider_id, host.installation_id,
		host.pve_cluster_identity, host.pve_node_name FROM hosts host
		WHERE host.id = ? AND host.lifecycle = 'enrolled' AND host.profile = 'pve'`, hostID).Scan(
		&providerID, &storedInstallation, &storedCluster, &storedNode,
	); err != nil {
		if errorsIsNoRows(err) {
			return fmt.Errorf("%w: enrolled PVE Host is unavailable", ErrConflict)
		}
		return err
	}
	conflict := storedInstallation != installationID || storedCluster != probe.PVE.ClusterIdentity || storedNode != probe.PVE.NodeName
	if conflict {
		if _, err := tx.MarkProviderConflict(ctx, providerID); err != nil {
			return err
		}
		return nil
	}
	raw, err := json.Marshal(probe)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(raw)
	quorumState := "unavailable"
	if strings.HasPrefix(probe.PVE.ClusterIdentity, "standalone:") {
		quorumState = "standalone"
	} else if probe.PVE.Quorate {
		quorumState = "quorate"
	}
	nodes, err := json.Marshal(probe.PVE.Nodes)
	if err != nil {
		return err
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE provider_topologies SET
		quorum_state = ?, topology_revision = ?, observed_at = ? WHERE provider_id = ?`,
		quorumState, "sha256:"+hex.EncodeToString(digest[:]), databaseTime(probe.CapturedAt), providerID); err != nil {
		return err
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE pve_host_facts SET pve_version = ?, cpu_types = ?, nodes_json = ?, observed_at = ?
		WHERE host_id = ?`, probe.PVE.Version, textArray(probe.PVE.CPUTypes), string(nodes), databaseTime(probe.CapturedAt), hostID); err != nil {
		return err
	}
	return tx.updateHostCapabilities(ctx, providerID, hostID, installationID, probe)
}

// ReconcileNativeProbe updates capabilities only while the fixed installation
// and machine identity remain unchanged.
func (tx *PlatformTx) ReconcileNativeProbe(ctx context.Context, hostID domain.HostID, installationID string, probe nodeproto.ProviderProbeResponse) error {
	if hostID <= 0 || installationID == "" || probe.Validate() != nil ||
		probe.Profile != domain.NodeProfileNativeQEMU || probe.Native == nil {
		return fmt.Errorf("%w: Native probe reconciliation input is invalid", ErrInvalid)
	}
	var providerID domain.ProviderID
	var storedInstallation, storedIdentity string
	if err := tx.rw.QueryRowContext(ctx, `SELECT host.provider_id, host.installation_id, host.native_machine_id
		FROM hosts host WHERE host.id = ? AND host.lifecycle = 'enrolled' AND host.profile = 'native_qemu'`, hostID).Scan(
		&providerID, &storedInstallation, &storedIdentity,
	); err != nil {
		if errorsIsNoRows(err) {
			return fmt.Errorf("%w: enrolled Native Host is unavailable", ErrConflict)
		}
		return err
	}
	if storedInstallation != installationID || storedIdentity != probe.Native.HostIdentity {
		if _, err := tx.MarkProviderConflict(ctx, providerID); err != nil {
			return err
		}
		return nil
	}
	if err := tx.storeNativeHostFacts(ctx, hostID, providerID, probe); err != nil {
		return err
	}
	return tx.updateHostCapabilities(ctx, providerID, hostID, installationID, probe)
}

func (tx *PlatformTx) storeNativeHostFacts(ctx context.Context, hostID domain.HostID, providerID domain.ProviderID,
	probe nodeproto.ProviderProbeResponse) error {
	host := probe.Native
	machines, err := json.Marshal(host.Machines)
	if err != nil {
		return err
	}
	cpu := host.HostCPU
	// The migration CPU digest distinguishes a missing feature list from an empty list.
	var features any
	if cpu.Features != nil {
		features = textArray(cpu.Features)
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO native_host_facts (
		host_id, provider_id, libvirt_version, qemu_version, security_driver, os_id, os_version_id,
		kvm_available, cgroup_v2, privileged_qemu, qemu_user, qemu_user_verified, time_synchronized,
		live_migration, migration_transports, cpu_model, host_cpu_architecture, host_cpu_model,
		host_cpu_vendor, host_cpu_features, machine_capabilities_json, observed_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT (host_id) DO UPDATE SET
		libvirt_version = EXCLUDED.libvirt_version, qemu_version = EXCLUDED.qemu_version,
		security_driver = EXCLUDED.security_driver, os_id = EXCLUDED.os_id, os_version_id = EXCLUDED.os_version_id,
		kvm_available = EXCLUDED.kvm_available, cgroup_v2 = EXCLUDED.cgroup_v2, privileged_qemu = EXCLUDED.privileged_qemu,
		qemu_user = EXCLUDED.qemu_user, qemu_user_verified = EXCLUDED.qemu_user_verified,
		time_synchronized = EXCLUDED.time_synchronized, live_migration = EXCLUDED.live_migration,
		migration_transports = EXCLUDED.migration_transports, cpu_model = EXCLUDED.cpu_model,
		host_cpu_architecture = EXCLUDED.host_cpu_architecture, host_cpu_model = EXCLUDED.host_cpu_model,
		host_cpu_vendor = EXCLUDED.host_cpu_vendor, host_cpu_features = EXCLUDED.host_cpu_features,
		machine_capabilities_json = EXCLUDED.machine_capabilities_json, observed_at = EXCLUDED.observed_at`,
		hostID, providerID, host.LibvirtVersion, host.QEMUVersion, host.SecurityDriver, host.OperatingSystem.ID, host.OperatingSystem.VersionID,
		host.KVMAvailable, host.CgroupV2, host.PrivilegedQEMU, host.QEMUUser, host.QEMUUserVerified, host.TimeSynchronized,
		host.Migration.Live, textArray(host.Migration.Transports), host.CPUModel, cpu.Architecture, cpu.Model,
		cpu.Vendor, features, string(machines), databaseTime(probe.CapturedAt))
	return dbError(err)
}

func (tx *PlatformTx) updateHostCapabilities(ctx context.Context, providerID domain.ProviderID,
	hostID domain.HostID, installationID string, probe nodeproto.ProviderProbeResponse) error {
	if _, err := tx.rw.ExecContext(ctx, `UPDATE hosts SET capabilities = ?, object_drivers = ?,
		pbs_supported = ?, last_seen_at = ?, updated_at = ? WHERE id = ? AND installation_id = ?`,
		textArray(probe.Capabilities), textArray(probe.RepositorySupport.ObjectDrivers), probe.RepositorySupport.PBS,
		databaseTime(probe.CapturedAt), databaseTime(tx.now), hostID, installationID); err != nil {
		return err
	}
	return tx.refreshProviderCapabilities(ctx, providerID)
}

func (tx *PlatformTx) refreshProviderCapabilities(ctx context.Context, providerID domain.ProviderID) error {
	result, err := tx.rw.ExecContext(ctx, `UPDATE providers SET capabilities = ARRAY(
		SELECT DISTINCT capability COLLATE "C"
		FROM hosts host CROSS JOIN LATERAL unnest(host.capabilities) AS capability
		WHERE host.provider_id = providers.id AND host.lifecycle = 'enrolled'
		ORDER BY 1
	), last_synced_at = ?, updated_at = ? WHERE id = ? AND state <> 'removed'`,
		databaseTime(tx.now), databaseTime(tx.now), providerID)
	if err != nil {
		return dbError(err)
	}
	return requireChanged(result)
}
