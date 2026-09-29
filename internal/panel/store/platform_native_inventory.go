package store

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

func (tx *PlatformTx) checkNativeHost(ctx context.Context, providerID domain.ProviderID, hostID domain.HostID,
	installationID, machineID string) error {
	var actualProvider domain.ProviderID
	var actualInstallation, hostIdentity string
	var profile domain.NodeProfile
	if err := tx.rw.QueryRowContext(ctx, `SELECT host.provider_id, host.installation_id,
		host.profile, host.native_machine_id FROM hosts host
		WHERE host.id = ? AND host.lifecycle = 'enrolled'`, hostID).Scan(
		&actualProvider, &actualInstallation, &profile, &hostIdentity); err != nil {
		if errorsIsNoRows(err) {
			return fmt.Errorf("%w: Native Host identity is unavailable", ErrConflict)
		}
		return err
	}
	if actualProvider != providerID || actualInstallation != installationID ||
		profile != domain.NodeProfileNativeQEMU || hostIdentity != machineID {
		return fmt.Errorf("%w: Native inventory Host identity changed", ErrConflict)
	}
	return nil
}

// RecordNativeStatus updates power only for the last verified configuration.
// A partial poll cannot clear stale state, renew inventory or adjust reservations.
func (tx *PlatformTx) RecordNativeStatus(ctx context.Context, host domain.Host, at time.Time, status nodeproto.NativeStatus) error {
	response := nodeproto.InventoryResponse{Profile: domain.NodeProfileNativeQEMU, CapturedAt: at, NativeStatus: &status}
	if err := response.Validate(); err != nil || at.After(tx.now.Add(2*time.Minute)) {
		return fmt.Errorf("%w: Native status is invalid", ErrInvalid)
	}
	if err := tx.checkNativeHost(ctx, host.ProviderID, host.ID, host.InstallationID, status.HostIdentity); err != nil {
		return err
	}
	bindings, err := tx.nativeSnapshotBindings(ctx, host.ProviderID, host.ID, nil)
	if err != nil {
		return err
	}
	claims := make(map[domain.OwnershipMarker]int, len(status.Domains))
	for _, guest := range status.Domains {
		claims[guest.Marker]++
	}
	type sample struct {
		ID         domain.ServerID   `json:"id"`
		Generation uint64            `json:"generation"`
		Power      domain.PowerState `json:"power,omitempty"`
	}
	samples := make([]sample, 0, len(bindings))
	for _, guest := range status.Domains {
		binding, ok := bindings[guest.DomainUUID]
		if !ok || claims[guest.Marker] != 1 || binding.marker != guest.Marker || binding.revision != guest.ConfigurationDigest {
			continue
		}
		samples = append(samples, sample{guest.Marker.ServerID, guest.Marker.Generation, guest.Power})
		delete(bindings, guest.DomainUUID)
	}
	// An unmatched Binding has no trusted power sample in this pass.
	for _, binding := range bindings {
		samples = append(samples, sample{ID: binding.marker.ServerID, Generation: binding.marker.Generation})
	}
	for batch := range slices.Chunk(samples, telemetryBatchSize) {
		raw, err := json.Marshal(batch)
		if err != nil {
			return err
		}
		_, err = tx.rw.ExecContext(ctx, `UPDATE observed_servers o
			SET power_state = COALESCE(s.power, o.power_state),
			    stale = s.power IS NULL,
			    observed_at = CASE WHEN s.power IS NULL THEN o.observed_at ELSE ? END
			FROM jsonb_to_recordset(?::jsonb) AS s(id text, generation bigint, power text)
			WHERE o.server_id = s.id AND o.binding_generation = s.generation
			  AND NOT o.stale AND o.observed_at <= ?`, databaseTime(at), string(raw), databaseTime(at))
		if err != nil {
			return dbError(err)
		}
	}
	return nil
}

// ReconcileNativeInventorySnapshot stores one complete local libvirt view. It
// never creates ownership; provision/adopt are the only Binding writers.
func (tx *PlatformTx) ReconcileNativeInventorySnapshot(
	ctx context.Context,
	providerID domain.ProviderID,
	hostID domain.HostID,
	installationID string,
	observedAt time.Time,
	inventory nodeproto.NativeInventory,
) error {
	response := nodeproto.InventoryResponse{Profile: domain.NodeProfileNativeQEMU,
		CapturedAt: observedAt, Native: &inventory}
	if err := response.Validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if err := tx.checkNativeHost(ctx, providerID, hostID, installationID, inventory.Host.HostIdentity); err != nil {
		return err
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE native_host_facts SET security_driver = ?,
		qemu_user = ?, qemu_user_verified = ?, privileged_qemu = ?, observed_at = ?
		WHERE host_id = ? AND provider_id = ?`, inventory.Host.SecurityDriver, inventory.Host.QEMUUser,
		inventory.Host.QEMUUserVerified, inventory.Host.PrivilegedQEMU, databaseTime(observedAt),
		hostID, providerID); err != nil {
		return err
	}
	rawHost, err := json.Marshal(inventory.Host)
	if err != nil {
		return err
	}
	revision := sha256.Sum256(rawHost)
	if _, err := tx.RecordHostCapacity(ctx, domain.HostCapacity{
		HostID: hostID, InstallationID: installationID, BootID: inventory.Host.BootID,
		PhysicalVCPUs: inventory.Host.VCPUs, PhysicalMemoryBytes: inventory.Host.MemoryTotalBytes,
		ZFSARC:         inventory.Host.ZFSARC,
		SourceRevision: "sha256:" + hex.EncodeToString(revision[:]), ObservedAt: observedAt,
	}); err != nil {
		return err
	}
	var locationCount int
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM storage_locations
		WHERE provider_id = ? AND host_id = ? AND lifecycle = 'active'`,
		providerID, hostID).Scan(&locationCount); err != nil {
		return err
	}
	if locationCount != len(inventory.Storages) {
		return fmt.Errorf("%w: Native storage inventory is incomplete", ErrConflict)
	}
	for _, storage := range inventory.Storages {
		result, err := tx.rw.ExecContext(ctx, `UPDATE storage_locations SET active = ?,
			capacity_bytes = ?, used_bytes = ?, available_bytes = ?, observed_at = ?, updated_at = ?
			WHERE id = ? AND provider_id = ? AND host_id = ? AND mount_identity = ?
			  AND lifecycle = 'active'`, storage.Active, dbBytes(storage.CapacityBytes),
			dbBytes(storage.UsedBytes), dbBytes(storage.AvailableBytes), databaseTime(observedAt),
			databaseTime(tx.now), storage.LocationID, providerID, hostID, storage.MountIdentity)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: Native StorageLocation identity changed", ErrConflict)
		}
	}
	if inventory.NetworkIncluded {
		if _, err := tx.rw.ExecContext(ctx, `DELETE FROM native_network_inventory
			WHERE provider_id = ? AND host_id = ?`, providerID, hostID); err != nil {
			return err
		}
		for _, network := range inventory.Networks {
			members, err := json.Marshal(append([]string{}, network.Members...))
			if err != nil {
				return err
			}
			addresses, err := json.Marshal(append([]string{}, network.Addresses...))
			if err != nil {
				return err
			}
			if _, err := tx.rw.ExecContext(ctx, `INSERT INTO native_network_inventory (
				provider_id, host_id, bridge_name, active, observed_at,
				interface_kind, members_json, addresses_json, vlan_aware
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, providerID, hostID, network.Name,
				network.Active, databaseTime(observedAt), network.Kind, string(members), string(addresses), network.VLANAware); err != nil {
				return dbError(err)
			}
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE native_host_facts SET network_observed_at = ?
			WHERE host_id = ? AND provider_id = ?`, databaseTime(observedAt), hostID, providerID)
		if err != nil {
			return err
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: Native Host identity is unavailable", ErrConflict)
		}
	}
	return tx.reconcileNativeDomains(ctx, providerID, hostID, observedAt, inventory.Domains)
}

func (tx *PlatformTx) reconcileNativeDomains(ctx context.Context, providerID domain.ProviderID, hostID domain.HostID,
	observedAt time.Time, domains []domain.NativeBackendObservation) error {
	previous, err := tx.previousNativeInventory(ctx, providerID, hostID, observedAt)
	if err != nil {
		return err
	}
	refs := make([]string, len(domains))
	for i := range domains {
		refs[i] = domains[i].DomainUUID
	}
	bindings, err := tx.nativeSnapshotBindings(ctx, providerID, hostID, refs)
	if err != nil {
		return err
	}
	pending, err := tx.pendingNativeClaims(ctx, providerID, hostID, domains, bindings)
	if err != nil {
		return err
	}
	conflicts, err := tx.nativeMarkerConflicts(ctx, providerID, domains)
	if err != nil {
		return err
	}
	volumes, err := tx.nativeSnapshotVolumes(ctx, hostID)
	if err != nil {
		return err
	}

	var suspended, resumed []domain.ServerID
	var reservations []nativeComputeReservation
	var facts []nodeproto.NativeVolumeFact
	var observations, backends []any
	var unchanged []string
	for i := range domains {
		guest := &domains[i]
		binding, bound := bindings[guest.DomainUUID]
		var classification domain.BackendClassification
		drift := make([]domain.BackendDriftKind, 0, 2)
		switch {
		case guest.MarkerState == domain.MarkerStateConflict || conflicts[guest.DomainUUID]:
			classification = domain.BackendConflict
		case !bound && (guest.Marker == nil || pending[guest.DomainUUID]):
			classification = domain.BackendUnclaimed
		case !bound || guest.Marker == nil || *guest.Marker != binding.marker:
			classification = domain.BackendConflict
		case binding.hostID != hostID:
			classification = domain.BackendDrift
			drift = append(drift, domain.BackendDriftPlacement)
		default:
			id := binding.marker.ServerID
			if guest.Suspended {
				suspended = append(suspended, id)
			} else {
				resumed = append(resumed, id)
			}
			if binding.revision != "" && binding.revision != guest.ConfigurationDigest {
				drift = append(drift, nativeConfigurationDriftKind(*guest))
			}
			disks, storageDrift := matchNativeVolumes(volumes[id], guest.Disks)
			facts = append(facts, disks...)
			if storageDrift {
				drift = append(drift, domain.BackendDriftStorageObject)
			}
			classification = domain.BackendBound
			if len(drift) > 0 {
				classification = domain.BackendDrift
			}
		}
		row, err := nativeInventoryRow(providerID, hostID, observedAt, guest, classification, drift, previous[guest.DomainUUID])
		if err != nil {
			return err
		}
		if row == nil {
			unchanged = append(unchanged, guest.DomainUUID)
		} else {
			backends = append(backends, row)
		}
		if classification != domain.BackendBound {
			continue
		}
		delete(bindings, guest.DomainUUID)
		row, err = observationRow(domain.ObservedServer{
			ServerID: binding.marker.ServerID, BindingGeneration: binding.marker.Generation,
			Power: guest.Power, ProviderRevision: guest.ConfigurationDigest, ObservedAt: observedAt,
		}, ObservedResources{Name: guest.Name, VCPUs: guest.VCPUs, MemoryBytes: guest.MemoryBytes})
		if err != nil {
			return err
		}
		observations = append(observations, row)
		if reservation, ok := nativeReservation(guest); ok {
			reservations = append(reservations, reservation)
		}
	}

	var stale []domain.ServerID
	for _, binding := range bindings {
		if binding.hostID == hostID {
			stale = append(stale, binding.marker.ServerID)
		}
	}
	if err := tx.refreshNativeVolumeFacts(ctx, facts); err != nil {
		return err
	}
	if err := tx.applyInventoryStates(ctx, stale, suspended, resumed); err != nil {
		return err
	}
	if len(unchanged) > 0 {
		if _, err := tx.rw.ExecContext(ctx, `UPDATE backend_inventory SET observed_at = ?
			WHERE provider_id = ? AND host_id = ? AND backend_kind = 'native_qemu' AND backend_ref IN ?`,
			databaseTime(observedAt), providerID, hostID, unchanged); err != nil {
			return err
		}
	}
	for batch := range slices.Chunk(backends, telemetryBatchSize) {
		if _, err := tx.rw.ExecContext(ctx, nativeInventoryUpsert(batch), batch...); err != nil {
			return dbError(err)
		}
	}
	for batch := range slices.Chunk(observations, telemetryBatchSize) {
		if err := tx.upsertObservations(ctx, batch); err != nil {
			return err
		}
	}
	if err := tx.syncNativeReservations(ctx, hostID, observedAt, reservations); err != nil {
		return err
	}
	return tx.markMissingInventory(ctx, providerID, hostID, observedAt, refs)
}

type nativeInventoryRecord struct {
	classification domain.BackendClassification
	hash           []byte
}

func (tx *PlatformTx) previousNativeInventory(ctx context.Context, providerID domain.ProviderID,
	hostID domain.HostID, at time.Time) (map[string]nativeInventoryRecord, error) {
	rows, err := tx.rw.QueryContext(ctx, `SELECT backend_ref, classification,
		CASE WHEN drift_kinds_json = '[]' THEN native_observation_hash END, observed_at
		FROM backend_inventory WHERE provider_id = ? AND host_id = ? AND backend_kind = 'native_qemu'`, providerID, hostID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	previous := make(map[string]nativeInventoryRecord)
	for rows.Next() {
		var ref string
		var record nativeInventoryRecord
		var last time.Time
		if err := rows.Scan(&ref, &record.classification, &record.hash, &last); err != nil {
			return nil, err
		}
		if at.Before(last) {
			return nil, fmt.Errorf("%w: Native inventory snapshot is older than stored facts", ErrConflict)
		}
		previous[ref] = record
	}
	return previous, rows.Err()
}

type nativeSnapshotBinding struct {
	marker   domain.OwnershipMarker
	hostID   domain.HostID
	revision string
}

// Local Bindings detect missing guests. A UUID bound elsewhere proves placement drift.
func (tx *PlatformTx) nativeSnapshotBindings(ctx context.Context, providerID domain.ProviderID, hostID domain.HostID,
	refs []string) (map[string]nativeSnapshotBinding, error) {
	rows, err := tx.rw.QueryContext(ctx, `SELECT b.native_domain_uuid, b.host_id, b.server_id, b.generation,
		b.incarnation_id, COALESCE(o.provider_revision, '')
		FROM server_bindings b
		LEFT JOIN observed_servers o ON o.server_id = b.server_id AND o.binding_generation = b.generation
		WHERE b.provider_id = ? AND b.backend_kind = 'native_qemu' AND b.unbound_at IS NULL
		  AND b.host_id = ?`, providerID, hostID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	bindings := make(map[string]nativeSnapshotBinding, len(refs))
	for rows.Next() {
		var ref string
		var b nativeSnapshotBinding
		if err := rows.Scan(&ref, &b.hostID, &b.marker.ServerID, &b.marker.Generation, &b.marker.IncarnationID, &b.revision); err != nil {
			return nil, err
		}
		bindings[ref] = b
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var unknown []string
	for _, ref := range refs {
		if _, local := bindings[ref]; !local {
			unknown = append(unknown, ref)
		}
	}
	if len(unknown) == 0 {
		return bindings, nil
	}
	remote, err := tx.rw.QueryContext(ctx, `SELECT native_domain_uuid, host_id, server_id, generation, incarnation_id
		FROM server_bindings WHERE provider_id = ? AND backend_kind = 'native_qemu'
		  AND unbound_at IS NULL AND native_domain_uuid IN ?`, providerID, unknown)
	if err != nil {
		return nil, err
	}
	defer remote.Close()
	for remote.Next() {
		var ref string
		var b nativeSnapshotBinding
		if err := remote.Scan(&ref, &b.hostID, &b.marker.ServerID, &b.marker.Generation, &b.marker.IncarnationID); err != nil {
			return nil, err
		}
		bindings[ref] = b
	}
	return bindings, remote.Err()
}

type nativeDomainClaim struct {
	domain.OwnershipMarker
	UUID string `json:"uuid"`
}

// Check all claims before updating inventory so conflicts do not depend on domain order.
func (tx *PlatformTx) nativeMarkerConflicts(ctx context.Context, providerID domain.ProviderID,
	domains []domain.NativeBackendObservation) (map[string]bool, error) {
	claims := make(map[domain.OwnershipMarker]string)
	conflicts := make(map[string]bool)
	var candidates []nativeDomainClaim
	for i := range domains {
		guest := &domains[i]
		if guest.Marker == nil {
			continue
		}
		marker := *guest.Marker
		if ref, duplicate := claims[marker]; duplicate {
			conflicts[ref], conflicts[guest.DomainUUID] = true, true
		} else {
			claims[marker] = guest.DomainUUID
			candidates = append(candidates, nativeDomainClaim{marker, guest.DomainUUID})
		}
	}
	if len(candidates) == 0 {
		return conflicts, nil
	}
	raw, err := json.Marshal(candidates)
	if err != nil {
		return nil, err
	}
	rows, err := tx.rw.QueryContext(ctx, `SELECT c.uuid
		FROM jsonb_to_recordset(?::jsonb) AS c(uuid text, server_id text, generation bigint, incarnation_id text)
		CROSS JOIN LATERAL (
		    SELECT 1 FROM backend_inventory i
		    WHERE i.provider_id = ? AND i.marker_server_id = c.server_id
		      AND i.marker_generation = c.generation AND i.marker_incarnation_id = c.incarnation_id
		      AND i.marker_server_id <> '' AND i.classification <> 'missing'
		      AND (i.backend_kind <> 'native_qemu' OR i.backend_ref <> c.uuid)
		    LIMIT 1
		) conflict`, string(raw), providerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var ref string
		if err := rows.Scan(&ref); err != nil {
			return nil, err
		}
		conflicts[ref] = true
	}
	return conflicts, rows.Err()
}

// A marker without a current backend is only expected for the next
// generation. Active servers also require an exact pending Binding intent.
func (tx *PlatformTx) pendingNativeClaims(ctx context.Context, providerID domain.ProviderID, hostID domain.HostID,
	domains []domain.NativeBackendObservation, bindings map[string]nativeSnapshotBinding) (map[string]bool, error) {
	var claims []nativeDomainClaim
	for i := range domains {
		guest := &domains[i]
		if _, bound := bindings[guest.DomainUUID]; !bound && guest.Marker != nil {
			claims = append(claims, nativeDomainClaim{*guest.Marker, guest.DomainUUID})
		}
	}
	if len(claims) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(claims)
	if err != nil {
		return nil, err
	}
	rows, err := tx.rw.QueryContext(ctx, `SELECT c.uuid
		FROM jsonb_to_recordset(?::jsonb) AS c(uuid text, server_id text, generation bigint, incarnation_id text)
		JOIN servers s ON s.id = c.server_id
		LEFT JOIN binding_intents i ON i.server_id = c.server_id AND i.generation = c.generation
		    AND i.provider_id = ? AND i.host_id = ? AND i.backend_kind = 'native_qemu'
		    AND i.native_domain_uuid = c.uuid AND i.incarnation_id = c.incarnation_id
		    AND i.state IN ('reserved', 'uncertain')
		WHERE c.generation = 1 + COALESCE((SELECT MAX(generation) FROM server_bindings WHERE server_id = s.id), 0)
		  AND (s.lifecycle IN ('provisioning', 'error', 'destroying')
		       OR (s.lifecycle = 'active' AND i.operation_id IS NOT NULL))`, string(raw), providerID, hostID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	pending := make(map[string]bool)
	for rows.Next() {
		var ref string
		if err := rows.Scan(&ref); err != nil {
			return nil, err
		}
		pending[ref] = true
	}
	return pending, rows.Err()
}

type nativeComputeReservation struct {
	ServerID domain.ServerID `json:"server_id"`
	VCPUs    uint32          `json:"vcpus"`
	Memory   domain.Bytes    `json:"memory_bytes"`
	Digest   string          `json:"digest"`
}

// Capacity covers both the saved configuration and the still-running QEMU.
func nativeReservation(guest *domain.NativeBackendObservation) (nativeComputeReservation, bool) {
	cpus, memory := guest.VCPUs, guest.MemoryBytes
	if guest.Power != domain.PowerStateStopped {
		if guest.Live == nil {
			return nativeComputeReservation{}, false
		}
		live := guest.Live.Observed.Resources
		cpus = max(cpus, live.VCPUsCurrent)
		memory = max(memory, live.MemoryCurrentBytes)
	}
	return nativeComputeReservation{guest.Marker.ServerID, cpus, memory, guest.ConfigurationDigest}, true
}

// Only a fresh, matching inventory may release a previous larger allocation.
func (tx *PlatformTx) syncNativeReservations(ctx context.Context, hostID domain.HostID, at time.Time,
	reservations []nativeComputeReservation) error {
	for batch := range slices.Chunk(reservations, telemetryBatchSize) {
		raw, err := json.Marshal(batch)
		if err != nil {
			return err
		}
		_, err = tx.rw.ExecContext(ctx, `UPDATE resource_reservations r
			SET vcpus = sample.vcpus, memory_bytes = sample.memory_bytes, updated_at = ?
			FROM jsonb_to_recordset(?::jsonb) AS sample(server_id text, vcpus bigint, memory_bytes bigint, digest text)
			JOIN native_config_heads h ON h.server_id = sample.server_id AND h.committed_provider_digest = sample.digest
			WHERE r.host_id = ? AND r.server_id = sample.server_id AND r.state = 'allocated' AND r.updated_at <= ?
			  AND (r.vcpus, r.memory_bytes) <> (sample.vcpus, sample.memory_bytes)
			  AND NOT EXISTS (SELECT 1 FROM operation_locks l
			                  WHERE l.resource_kind = 'server' AND l.resource_id = r.server_id)`,
			databaseTime(tx.now), string(raw), hostID, databaseTime(at))
		if err != nil {
			return dbError(err)
		}
	}
	return nil
}

type nativeSnapshotVolume struct {
	id              string
	location        domain.StorageLocationID
	object, format  string
	size, allocated domain.Bytes
	lifecycle       domain.VolumeLifecycle
	backing         domain.VolumeBackingState
	hasBitmaps      bool
}

func (tx *PlatformTx) nativeSnapshotVolumes(ctx context.Context, hostID domain.HostID) (map[domain.ServerID][]nativeSnapshotVolume, error) {
	rows, err := tx.rw.QueryContext(ctx, `SELECT v.server_id, v.id, v.storage_location_id, v.object_path,
		v.format, v.size_bytes, v.lifecycle, v.allocated_bytes, v.backing_state, v.bitmaps_json <> '[]'
		FROM server_bindings b
		JOIN volumes v ON v.server_id = b.server_id AND v.binding_generation = b.generation
		WHERE b.host_id = ? AND b.unbound_at IS NULL AND b.backend_kind = 'native_qemu'
		  AND v.source_kind = 'file' AND v.role IN ('system', 'data')
		  AND v.lifecycle IN ('active', 'detached', 'uncertain')`, hostID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	volumes := make(map[domain.ServerID][]nativeSnapshotVolume)
	for rows.Next() {
		var id domain.ServerID
		var v nativeSnapshotVolume
		if err := rows.Scan(&id, &v.id, &v.location, &v.object, &v.format, &v.size, &v.lifecycle,
			&v.allocated, &v.backing, &v.hasBitmaps); err != nil {
			return nil, err
		}
		volumes[id] = append(volumes[id], v)
	}
	return volumes, rows.Err()
}

// A changed disk identity is drift. Refresh mutable facts on the other disks
// without adopting external changes to the platform's capacity contract.
func matchNativeVolumes(volumes []nativeSnapshotVolume, disks []domain.NativeDiskObservation) ([]nodeproto.NativeVolumeFact, bool) {
	observed := make(map[string]*domain.NativeDiskObservation, len(disks))
	for i := range disks {
		if disks[i].VolumeID != "" {
			observed[disks[i].VolumeID] = &disks[i]
		}
	}
	var facts []nodeproto.NativeVolumeFact
	var drift bool
	for _, volume := range volumes {
		disk := observed[volume.id]
		if disk == nil && volume.lifecycle == domain.VolumeLifecycleDetached {
			continue
		}
		if disk == nil || disk.LocationID != volume.location || disk.ObjectPath != volume.object ||
			disk.Format != volume.format || disk.CapacityBytes != volume.size {
			drift = true
			continue
		}
		fact := nodeproto.NativeVolumeFact{VolumeID: volume.id, LocationID: disk.LocationID,
			ObjectPath: disk.ObjectPath, Format: disk.Format, VirtualBytes: disk.CapacityBytes,
			AllocatedBytes: disk.AllocationBytes, BackingState: disk.BackingState,
			BackingChain: disk.BackingChain, Bitmaps: disk.Bitmaps}
		if fact.Validate() != nil {
			drift = true
			continue
		}
		delete(observed, volume.id)
		if volume.allocated != fact.AllocatedBytes || volume.backing != fact.BackingState ||
			volume.hasBitmaps || len(fact.Bitmaps) > 0 || len(fact.BackingChain) > 0 {
			facts = append(facts, fact)
		}
	}
	return facts, drift || len(observed) > 0
}

func (tx *PlatformTx) refreshNativeVolumeFacts(ctx context.Context, facts []nodeproto.NativeVolumeFact) error {
	for batch := range slices.Chunk(facts, telemetryBatchSize) {
		raw, err := json.Marshal(batch)
		if err != nil {
			return err
		}
		changed, err := execRows(ctx, tx.rw, `UPDATE volumes v SET allocated_bytes = f.allocated_bytes,
			backing_state = f.backing_state, backing_chain_json = COALESCE(f.backing_chain, '[]'),
			bitmaps_json = COALESCE(f.bitmaps, '[]'), updated_at = ?
			FROM jsonb_to_recordset(?::jsonb) AS f(volume_id text, location_id text, object_path text,
				format text, virtual_bytes bigint, allocated_bytes bigint, backing_state text, backing_chain jsonb, bitmaps jsonb)
			JOIN storage_locations root ON root.id = f.location_id
			WHERE v.id = f.volume_id AND v.storage_location_id = f.location_id AND v.object_path = f.object_path
			  AND v.format = f.format AND v.size_bytes = f.virtual_bytes
			  AND NOT EXISTS (
			      SELECT 1 FROM jsonb_to_recordset(f.backing_chain) AS dependency(location_id text)
			      LEFT JOIN storage_locations target ON target.id = dependency.location_id
			          AND target.provider_id = root.provider_id AND target.host_id = root.host_id AND target.lifecycle = 'active'
			      WHERE target.id IS NULL
			  )`, databaseTime(tx.now), string(raw))
		if err != nil {
			return err
		}
		if changed != int64(len(batch)) {
			return fmt.Errorf("%w: Native Volume storage fact changed or backing Location is unavailable", ErrConflict)
		}
	}
	return nil
}

func nativeInventoryRow(providerID domain.ProviderID, hostID domain.HostID, at time.Time,
	guest *domain.NativeBackendObservation, classification domain.BackendClassification,
	drift []domain.BackendDriftKind, previous nativeInventoryRecord) ([]any, error) {
	raw, err := json.Marshal(guest)
	if err != nil {
		return nil, err
	}
	// Configuration digests exclude live state and usage. Only a match on
	// the complete observation can skip replacing the JSON.
	hash := sha256.Sum256(raw)
	if previous.classification == classification && len(drift) == 0 && bytes.Equal(hash[:], previous.hash) {
		return nil, nil
	}
	// The typed protocol bounds nesting and collection sizes. Large records
	// still need the storage limits on individual strings and total size.
	if len(raw) > 16*1024 {
		if _, err := canonicalJSON(raw, 256*1024); err != nil {
			return nil, err
		}
	}
	id, err := newID("backend")
	if err != nil {
		return nil, err
	}
	var marker domain.OwnershipMarker
	if guest.Marker != nil {
		marker = *guest.Marker
	}
	kinds, err := marshalBackendDriftKinds(drift)
	if err != nil {
		return nil, err
	}
	return []any{id, providerID, hostID, domain.ServerKindNativeQEMU, guest.DomainUUID, cmp.Or(guest.Title, guest.Name),
		false, marker.ServerID, marker.Generation, marker.IncarnationID, classification, kinds,
		guest.ConfigurationDigest, string(raw), hash[:], databaseTime(at)}, nil
}

func nativeInventoryUpsert(batch []any) string {
	return `INSERT INTO backend_inventory (
		id, provider_id, host_id, backend_kind, backend_ref, display_name, template,
		marker_server_id, marker_generation, marker_incarnation_id, classification,
		drift_kinds_json, config_revision, observed_json, native_observation_hash, observed_at
	) VALUES ` + rowPlaceholders(batch) + `
	ON CONFLICT(provider_id, host_id, backend_kind, backend_ref) DO UPDATE SET
		display_name = excluded.display_name,
		marker_server_id = excluded.marker_server_id, marker_generation = excluded.marker_generation,
		marker_incarnation_id = excluded.marker_incarnation_id, classification = excluded.classification,
		drift_kinds_json = excluded.drift_kinds_json,
		config_revision = excluded.config_revision, observed_json = excluded.observed_json,
		native_observation_hash = excluded.native_observation_hash, observed_at = excluded.observed_at`
}

func nativeConfigurationDriftKind(observed domain.NativeBackendObservation) domain.BackendDriftKind {
	if observed.UnknownProviderConfig {
		return domain.BackendDriftUnknownProviderConfig
	}
	if !observed.ConfigurationSupported || nativeObservationHasNonCanonicalManagement(observed) {
		return domain.BackendDriftCompatibleConfig
	}
	return domain.BackendDriftCanonicalConfig
}

func nativeObservationHasNonCanonicalManagement(observed domain.NativeBackendObservation) bool {
	return nativeObservationManagementLevel(observed) != domain.NativeManagementCanonical
}

func nativeObservationManagementLevel(observed domain.NativeBackendObservation) domain.NativeManagementLevel {
	level := domain.NativeManagementCanonical
	include := func(management domain.NativeManagement) {
		if management.Level == domain.NativeManagementPreservedOnly {
			level = domain.NativeManagementPreservedOnly
		} else if management.Level == domain.NativeManagementCompatible && level == domain.NativeManagementCanonical {
			level = domain.NativeManagementCompatible
		}
	}
	if observed.UnknownProviderConfig {
		level = domain.NativeManagementPreservedOnly
	} else if !observed.ConfigurationSupported {
		level = domain.NativeManagementCompatible
	}
	config := observed.Observed
	for _, management := range []domain.NativeManagement{
		config.Machine.Management,
		config.CPU.Management,
		config.Resources.Management,
		config.Firmware.Management,
		config.Boot.Management,
		config.HyperV.Management,
		config.Console.Management,
		config.Security.Management,
	} {
		include(management)
	}
	for _, controller := range config.Controllers {
		include(controller.Management)
	}
	for _, disk := range observed.Disks {
		include(disk.Management)
	}
	for _, media := range observed.Media {
		include(media.Management)
	}
	for _, nic := range observed.NICs {
		include(nic.Management)
	}
	return level
}
