package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

const maximumPVEInventoryObjects = 20_000

// InventorySnapshot includes the PVE Binding identities captured before the Node request.
// Bindings are local provenance and never part of the Node wire protocol.
type InventorySnapshot struct {
	nodeproto.InventoryResponse
	Bindings BindingSnapshot
}

// PrepareInventory captures PVE Binding identities or supplies the verified
// Native storage roots required to map disks during a complete readback.
func (s *Platform) PrepareInventory(ctx context.Context, host domain.Host, request *nodeproto.InventoryRequest) (BindingSnapshot, error) {
	switch host.Profile {
	case domain.NodeProfilePVE:
		return s.HostBindings(ctx, host.ID)
	case domain.NodeProfileNativeQEMU:
		request.IncludePVEConfiguration = false
		if request.NativeStatusOnly {
			return nil, nil
		}
		locations, err := s.NativeStorageTargets(ctx, host.ID)
		request.NativeLocations = locations
		return nil, err
	default:
		return nil, fmt.Errorf("%w: unsupported inventory profile", ErrInvalid)
	}
}

// ReconcilePVEInventorySnapshot records Host facts and guest observations in one
// transaction. Backends whose Binding changed during collection retain their
// existing facts until observed under the current identity.
func (tx *PlatformTx) ReconcilePVEInventorySnapshot(
	ctx context.Context,
	providerID domain.ProviderID,
	hostID domain.HostID,
	installationID string,
	observedAt time.Time,
	inventory nodeproto.PVEInventory,
	requestedBindings BindingSnapshot,
) error {
	response := nodeproto.InventoryResponse{
		Profile: domain.NodeProfilePVE, CapturedAt: observedAt, PVE: &inventory,
	}
	if err := response.Validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	var nodeName string
	if err := tx.rw.QueryRowContext(ctx, `SELECT pve_node_name FROM hosts
		WHERE id = ? AND provider_id = ?`, hostID, providerID).Scan(&nodeName); err != nil {
		if errorsIsNoRows(err) {
			return fmt.Errorf("%w: PVE Host topology is unavailable", ErrConflict)
		}
		return err
	}
	if nodeName != inventory.NodeName {
		return fmt.Errorf("%w: PVE node identity changed", ErrConflict)
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE pve_host_facts SET cpu_model = ?
		WHERE host_id = ? AND provider_id = ?`, inventory.Host.CPUModel, hostID, providerID)
	if err != nil {
		return err
	}
	if err := requireChanged(result); err != nil {
		return fmt.Errorf("%w: PVE Host topology is unavailable", ErrConflict)
	}
	rawHost, err := json.Marshal(inventory.Host)
	if err != nil {
		return err
	}
	revision := sha256.Sum256(rawHost)
	if _, err := tx.RecordHostCapacity(ctx, domain.HostCapacity{
		HostID: hostID, InstallationID: installationID, BootID: inventory.Host.BootID,
		PhysicalVCPUs:       inventory.Host.VCPUs,
		PhysicalMemoryBytes: inventory.Host.MemoryTotalBytes,
		ZFSARC:              inventory.Host.ZFSARC,
		SourceRevision:      "sha256:" + hex.EncodeToString(revision[:]), ObservedAt: observedAt,
	}); err != nil {
		return err
	}
	if _, err := tx.rw.ExecContext(ctx, `DELETE FROM pve_storage_inventory
		WHERE provider_id = ? AND host_id = ?`, providerID, hostID); err != nil {
		return err
	}
	for _, storage := range inventory.Storages {
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO pve_storage_inventory (
			provider_id, host_id, storage_id, storage_kind, content,
			active, enabled, shared, total_bytes, used_bytes, available_bytes, observed_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, providerID, hostID,
			storage.ID, storage.Kind, textArray(storage.Content), storage.Active, storage.Enabled,
			storage.Shared, dbBytes(storage.TotalBytes), dbBytes(storage.UsedBytes),
			dbBytes(storage.AvailableBytes), databaseTime(observedAt)); err != nil {
			return dbError(err)
		}
	}
	if err := tx.reconcilePVEStoragePools(ctx, providerID, hostID, observedAt, inventory.Storages); err != nil {
		return err
	}
	if inventory.NetworkIncluded {
		if _, err := tx.rw.ExecContext(ctx, `DELETE FROM pve_network_inventory
			WHERE provider_id = ? AND host_id = ?`, providerID, hostID); err != nil {
			return err
		}
		for _, network := range inventory.Networks {
			ports, err := json.Marshal(network.BridgePorts)
			if err != nil {
				return err
			}
			slaves, err := json.Marshal(network.BondSlaves)
			if err != nil {
				return err
			}
			if _, err := tx.rw.ExecContext(ctx, `INSERT INTO pve_network_inventory (
				provider_id, host_id, interface_name, interface_kind, active,
				vlan_aware, bridge_ports_json, bond_slaves_json, vlan_parent,
				ipv4_cidr, ipv6_cidr, observed_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, providerID, hostID,
				network.Name, network.Kind, network.Active,
				network.VLANAware, string(ports), string(slaves),
				network.VLANParent, network.IPv4CIDR,
				network.IPv6CIDR, databaseTime(observedAt)); err != nil {
				return dbError(err)
			}
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE pve_host_facts
			SET network_observed_at = ? WHERE host_id = ? AND provider_id = ?`,
			databaseTime(observedAt), hostID, providerID)
		if err != nil {
			return err
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: PVE Host topology is unavailable", ErrConflict)
		}
	}
	return tx.ReconcilePVEInventory(ctx, providerID, hostID, installationID, observedAt,
		inventory.Guests, inventory.Templates, requestedBindings)
}

func marshalBackendDriftKinds(kinds []domain.BackendDriftKind) (string, error) {
	seen := make(map[domain.BackendDriftKind]struct{}, len(kinds))
	for _, kind := range kinds {
		if !validBackendDriftKind(kind) {
			return "", fmt.Errorf("%w: backend drift kind is invalid", ErrInvalid)
		}
		if _, exists := seen[kind]; exists {
			return "", fmt.Errorf("%w: backend drift kind is duplicated", ErrInvalid)
		}
		seen[kind] = struct{}{}
	}
	raw, err := json.Marshal(kinds)
	return string(raw), err
}

func unmarshalBackendDriftKinds(raw string) ([]domain.BackendDriftKind, error) {
	var kinds []domain.BackendDriftKind
	if err := json.Unmarshal([]byte(raw), &kinds); err != nil {
		return nil, err
	}
	if _, err := marshalBackendDriftKinds(kinds); err != nil {
		return nil, err
	}
	return kinds, nil
}

func validBackendDriftKind(kind domain.BackendDriftKind) bool {
	switch kind {
	case domain.BackendDriftPlacement, domain.BackendDriftCanonicalConfig,
		domain.BackendDriftCompatibleConfig, domain.BackendDriftUnknownProviderConfig,
		domain.BackendDriftStorageObject:
		return true
	default:
		return false
	}
}

// ListHostBackendInventory returns the same technical projection narrowed to
// one Host, so the Host page never downloads and filters a whole Provider.
func (s *Platform) ListHostBackendInventory(ctx context.Context, hostID domain.HostID,
	after string, limit int) ([]domain.BackendInventory, error) {
	if hostID <= 0 || limit < 1 || limit > 500 || len(after) > 160 {
		return nil, fmt.Errorf("%w: Host backend inventory page is invalid", ErrInvalid)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT inventory.id, inventory.provider_id, inventory.host_id,
		inventory.backend_kind, inventory.backend_ref, inventory.display_name,
		COALESCE(native.server_id, pve.server_id, ''), inventory.classification, inventory.drift_kinds_json,
		inventory.config_revision, inventory.observed_json, inventory.observed_at
		FROM backend_inventory inventory
		JOIN hosts inventory_host ON inventory_host.id = inventory.host_id
		  AND inventory_host.provider_id = inventory.provider_id
		LEFT JOIN server_bindings native ON inventory.backend_kind = 'native_qemu'
		  AND native.backend_kind = 'native_qemu' AND native.unbound_at IS NULL
		  AND native.provider_id = inventory.provider_id AND native.native_domain_uuid = inventory.backend_ref
		LEFT JOIN server_bindings pve ON pve.backend_kind = inventory.backend_kind
		  AND pve.backend_kind IN ('pve_qemu', 'pve_lxc')
		  AND pve.unbound_at IS NULL AND pve.pve_cluster_identity = inventory_host.pve_cluster_identity
		  AND pve.pve_guest_type = split_part(inventory.backend_ref, ':', 1)
		  AND pve.pve_vmid = CASE WHEN inventory.backend_kind IN ('pve_qemu', 'pve_lxc')
		      THEN split_part(inventory.backend_ref, ':', 2)::bigint END
		WHERE inventory.host_id = ? AND inventory.id > ? ORDER BY inventory.id LIMIT ?`,
		hostID, after, limit)
	if err != nil {
		return nil, err
	}
	return scanBackendInventoryPage(rows, limit)
}

func scanBackendInventoryPage(rows *sql.Rows, limit int) ([]domain.BackendInventory, error) {
	defer rows.Close()
	items := make([]domain.BackendInventory, 0, limit)
	for rows.Next() {
		var item domain.BackendInventory
		var kind domain.ServerKind
		var backendRef, driftRaw, observationRaw string
		var observedRaw time.Time
		if err := rows.Scan(&item.ID, &item.ProviderID, &item.HostID, &kind, &backendRef,
			&item.DisplayName, &item.ServerID, &item.Classification, &driftRaw, &item.ConfigurationDigest,
			&observationRaw, &observedRaw); err != nil {
			return nil, err
		}
		drift, err := unmarshalBackendDriftKinds(driftRaw)
		if err != nil {
			return nil, fmt.Errorf("stored backend drift kinds are invalid: %w", err)
		}
		item.DriftKinds = drift
		item.Kind = kind
		switch kind {
		case domain.ServerKindPVEQEMU, domain.ServerKindPVELXC:
			parts := strings.Split(backendRef, ":")
			if len(parts) != 2 {
				return nil, fmt.Errorf("stored PVE backend identity is invalid")
			}
			vmid, parseErr := strconv.ParseUint(parts[1], 10, 32)
			if parseErr != nil {
				return nil, fmt.Errorf("stored PVE backend identity is invalid")
			}
			item.PVE = &domain.PVEBindingRef{GuestType: domain.PVEGuestType(parts[0]), VMID: uint32(vmid)}
		case domain.ServerKindNativeQEMU:
			var observed domain.NativeBackendObservation
			if err := json.Unmarshal([]byte(observationRaw), &observed); err != nil ||
				observed.DomainUUID != backendRef {
				return nil, fmt.Errorf("stored Native inventory observation is invalid")
			}
			item.ManagementLevel = nativeObservationManagementLevel(observed)
			item.Native = &domain.NativeBindingRef{DomainUUID: backendRef}
		default:
			return nil, fmt.Errorf("stored backend kind is invalid")
		}
		observedAt, err := readTime(observedRaw)
		if err != nil {
			return nil, err
		}
		item.ObservedAt = observedAt
		items = append(items, item)
	}
	return items, rows.Err()
}

// BackendInventoryKind resolves only the Provider discriminator needed by a
// delivery handler. Full typed observations remain behind the import preview.
func (s *Platform) BackendInventoryKind(ctx context.Context, id string) (domain.ServerKind, error) {
	var kind domain.ServerKind
	if id == "" || len(id) > 160 {
		return "", fmt.Errorf("%w: backend inventory identity is invalid", ErrInvalid)
	}
	if err := s.db.QueryRowContext(ctx, `SELECT backend_kind FROM backend_inventory WHERE id = ?`, id).Scan(&kind); err != nil {
		if errorsIsNoRows(err) {
			return "", ErrNotFound
		}
		return "", err
	}
	if kind != domain.ServerKindPVEQEMU && kind != domain.ServerKindPVELXC && kind != domain.ServerKindNativeQEMU {
		return "", fmt.Errorf("stored backend inventory kind is invalid")
	}
	return kind, nil
}

// ReconcilePVEInventory stores one complete Host snapshot. It never creates a
// Server or Binding: provision/import are the only ownership-creating paths.
func (tx *PlatformTx) ReconcilePVEInventory(
	ctx context.Context,
	providerID domain.ProviderID,
	hostID domain.HostID,
	installationID string,
	observedAt time.Time,
	guests []domain.PVEBackendObservation,
	templates []domain.PVEBackendObservation,
	requestedBindings BindingSnapshot,
) error {
	if providerID == "" || hostID <= 0 || installationID == "" || observedAt.IsZero() ||
		len(guests)+len(templates) > maximumPVEInventoryObjects {
		return fmt.Errorf("%w: PVE inventory identity or size is invalid", ErrInvalid)
	}
	var actualProvider domain.ProviderID
	var actualInstallation string
	var profile domain.NodeProfile
	if err := tx.rw.QueryRowContext(ctx, `SELECT provider_id, installation_id, profile FROM hosts
		WHERE id = ? AND lifecycle = 'enrolled'`, hostID).Scan(
		&actualProvider, &actualInstallation, &profile,
	); err != nil {
		if errorsIsNoRows(err) {
			return fmt.Errorf("%w: Host is not enrolled", ErrConflict)
		}
		return err
	}
	if actualProvider != providerID || actualInstallation != installationID || profile != domain.NodeProfilePVE {
		return fmt.Errorf("%w: PVE inventory Host identity changed", ErrConflict)
	}
	var latest sql.NullTime
	if err := tx.rw.QueryRowContext(ctx, `SELECT MAX(observed_at) FROM backend_inventory
		WHERE provider_id = ? AND host_id = ?`, providerID, hostID).Scan(&latest); err != nil {
		return err
	}
	if latest.Valid {
		latestAt, err := readTime(latest.Time)
		if err != nil {
			return err
		}
		if observedAt.Before(latestAt) {
			return fmt.Errorf("%w: PVE inventory snapshot is older than stored facts", ErrConflict)
		}
	}
	if err := validatePVEObservations(guests, false); err != nil {
		return err
	}
	if err := validatePVEObservations(templates, true); err != nil {
		return err
	}
	bindings, changed, err := tx.pveSnapshotBindings(ctx, providerID, hostID, requestedBindings)
	if err != nil {
		return err
	}
	remote, err := tx.pvePlacementDrift(ctx, hostID, guests, bindings, changed)
	if err != nil {
		return err
	}

	// Changed backends retain their previous inventory until a fresh poll.
	seen := make([]string, 0, len(guests)+len(changed))
	for ref := range changed {
		seen = append(seen, ref)
	}
	var suspended, resumed []domain.ServerID
	observations := make([]any, 0, len(bindings))
	backends := make([]any, 0, len(guests))
	for _, guest := range guests {
		ref := pveBackendRef(guest.Type, guest.VMID)
		if changed[ref] {
			continue
		}
		seen = append(seen, ref)
		binding, local := bindings[ref]
		classification := domain.BackendUnclaimed
		switch {
		case !local && remote[ref]:
			classification = domain.BackendDrift
		case local && binding.drifted(guest.ConfigurationDigest):
			classification = domain.BackendDrift
		case local:
			classification = domain.BackendBound
			delete(bindings, ref)
			if guest.Suspended {
				suspended = append(suspended, binding.serverID)
			} else {
				resumed = append(resumed, binding.serverID)
			}
			row, err := observationRow(domain.ObservedServer{
				ServerID: binding.serverID, BindingGeneration: binding.generation,
				Power: guest.Power, ProviderRevision: guest.ConfigurationDigest, ObservedAt: observedAt,
			}, ObservedResources{Name: guest.Name, VCPUs: guest.CPUs, MemoryBytes: guest.MemoryBytes, DiskBytes: new(guest.DiskBytes)})
			if err != nil {
				return err
			}
			observations = append(observations, row)
		}
		row, err := pveInventoryRow(providerID, hostID, observedAt, guest, classification)
		if err != nil {
			return err
		}
		backends = append(backends, row)
	}
	// Only missing and drifted Bindings remain. Marking every row stale first
	// would also invalidate a newer power sample when the snapshot arrives late.
	stale := make([]domain.ServerID, 0, len(bindings))
	for _, binding := range bindings {
		stale = append(stale, binding.serverID)
	}
	if err := tx.applyInventoryStates(ctx, stale, suspended, resumed); err != nil {
		return err
	}
	for batch := range slices.Chunk(backends, telemetryBatchSize) {
		if _, err := tx.rw.ExecContext(ctx, pveInventoryUpsert(batch), batch...); err != nil {
			return dbError(err)
		}
	}
	for batch := range slices.Chunk(observations, telemetryBatchSize) {
		if err := tx.upsertObservations(ctx, batch); err != nil {
			return err
		}
	}
	if err := tx.markMissingInventory(ctx, providerID, hostID, observedAt, seen); err != nil {
		return err
	}
	return tx.upsertPVETemplates(ctx, providerID, hostID, observedAt, templates)
}

func validatePVEObservations(observations []domain.PVEBackendObservation, templates bool) error {
	seen := make(map[string]struct{}, len(observations))
	for _, observation := range observations {
		if observation.Template != templates || observation.VMID < 100 || observation.VMID > 999999999 ||
			(observation.Type != domain.PVEGuestTypeQEMU && observation.Type != domain.PVEGuestTypeLXC) ||
			len(observation.Name) > 256 || !validPowerState(observation.Power) ||
			observation.ConfigurationDigest != "" && !validPVEConfigurationDigest(observation.ConfigurationDigest) ||
			templates && observation.ConfigurationDigest != "" {
			return fmt.Errorf("%w: PVE inventory object is invalid", ErrInvalid)
		}
		key := pveBackendRef(observation.Type, observation.VMID)
		if _, duplicate := seen[key]; duplicate {
			return fmt.Errorf("%w: PVE inventory contains a duplicate backend ref", ErrConflict)
		}
		seen[key] = struct{}{}
	}
	return nil
}

type pveSnapshotBinding struct {
	serverID   domain.ServerID
	generation uint64
	revision   string
	drift      bool
}

func (b pveSnapshotBinding) drifted(digest string) bool {
	if digest == "" {
		return b.drift
	}
	return b.revision != "" && b.revision != digest
}

// Compare the two sides of the RPC by immutable Binding ID. An unbind, new
// claim or replacement must not be interpreted as a missing or moved guest.
func (tx *PlatformTx) pveSnapshotBindings(ctx context.Context, providerID domain.ProviderID, hostID domain.HostID,
	requested BindingSnapshot) (map[string]pveSnapshotBinding, map[string]bool, error) {
	rows, err := tx.rw.QueryContext(ctx, `SELECT b.id, b.server_id, b.generation, b.pve_guest_type || ':' || b.pve_vmid,
		COALESCE(o.provider_revision, ''), COALESCE(i.classification = 'drift', FALSE)
		FROM server_bindings b
		LEFT JOIN observed_servers o ON o.server_id = b.server_id AND o.binding_generation = b.generation
		LEFT JOIN backend_inventory i ON i.provider_id = b.provider_id AND i.host_id = b.host_id
			AND i.backend_kind = b.backend_kind AND i.backend_ref = b.pve_guest_type || ':' || b.pve_vmid
		WHERE b.provider_id = ? AND b.host_id = ? AND b.unbound_at IS NULL`, providerID, hostID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	stable := make(map[string]pveSnapshotBinding, len(requested))
	changed := make(map[string]bool)
	for rows.Next() {
		var id, ref string
		var binding pveSnapshotBinding
		if err := rows.Scan(&id, &binding.serverID, &binding.generation, &ref, &binding.revision, &binding.drift); err != nil {
			return nil, nil, err
		}
		if requested[ref].ID != id {
			changed[ref] = true
			continue
		}
		stable[ref] = binding
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	for ref := range requested {
		if _, ok := stable[ref]; !ok {
			changed[ref] = true
		}
	}
	return stable, changed, nil
}

// Only one matching Binding elsewhere in the same cluster proves placement
// drift. Local Bindings take precedence and ambiguous matches stay unclaimed.
func (tx *PlatformTx) pvePlacementDrift(ctx context.Context, hostID domain.HostID, guests []domain.PVEBackendObservation,
	local map[string]pveSnapshotBinding, changed map[string]bool) (map[string]bool, error) {
	var vmids []uint32
	for _, guest := range guests {
		ref := pveBackendRef(guest.Type, guest.VMID)
		if _, ok := local[ref]; !ok && !changed[ref] {
			vmids = append(vmids, guest.VMID)
		}
	}
	if len(vmids) == 0 {
		return nil, nil
	}
	rows, err := tx.rw.QueryContext(ctx, `SELECT b.pve_guest_type, b.pve_vmid
		FROM server_bindings b
		JOIN hosts candidate ON candidate.id = b.host_id
		JOIN hosts observed ON observed.pve_cluster_identity = candidate.pve_cluster_identity
		WHERE observed.id = ? AND b.host_id <> observed.id AND b.unbound_at IS NULL
		  AND b.backend_kind IN ('pve_qemu', 'pve_lxc') AND b.pve_vmid IN ?
		GROUP BY b.pve_guest_type, b.pve_vmid HAVING COUNT(*) = 1`, hostID, vmids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	drift := make(map[string]bool)
	for rows.Next() {
		var guestType domain.PVEGuestType
		var vmid uint32
		if err := rows.Scan(&guestType, &vmid); err != nil {
			return nil, err
		}
		drift[pveBackendRef(guestType, vmid)] = true
	}
	return drift, rows.Err()
}

func (tx *PlatformTx) applyInventoryStates(ctx context.Context, stale, suspended, resumed []domain.ServerID) error {
	if len(stale) > 0 {
		if _, err := tx.rw.ExecContext(ctx, `UPDATE observed_servers SET stale = TRUE
			WHERE NOT stale AND server_id IN ?`, stale); err != nil {
			return err
		}
	}
	if err := tx.setSuspended(ctx, suspended, true); err != nil {
		return err
	}
	return tx.setSuspended(ctx, resumed, false)
}

func (tx *PlatformTx) setSuspended(ctx context.Context, ids []domain.ServerID, suspended bool) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := tx.rw.ExecContext(ctx, `UPDATE servers SET suspended = ? WHERE id IN ? AND suspended <> ?`, suspended, ids, suspended)
	return err
}

func pveServerKind(guestType domain.PVEGuestType) domain.ServerKind {
	if guestType == domain.PVEGuestTypeLXC {
		return domain.ServerKindPVELXC
	}
	return domain.ServerKindPVEQEMU
}

func pveInventoryRow(providerID domain.ProviderID, hostID domain.HostID, at time.Time,
	guest domain.PVEBackendObservation, classification domain.BackendClassification) ([]any, error) {
	id, err := newID("backend")
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(guest)
	if err != nil {
		return nil, err
	}
	kind := pveServerKind(guest.Type)
	return []any{id, providerID, hostID, kind, pveBackendRef(guest.Type, guest.VMID), guest.Name,
		classification, guest.ConfigurationDigest, string(raw), databaseTime(at), false}, nil
}

func pveInventoryUpsert(batch []any) string {
	return `INSERT INTO backend_inventory (
		id, provider_id, host_id, backend_kind, backend_ref, display_name,
		classification, config_revision, observed_json, observed_at, template
	) VALUES ` + rowPlaceholders(batch) + `
	ON CONFLICT(provider_id, host_id, backend_kind, backend_ref) DO UPDATE SET
		display_name = excluded.display_name,
		template = FALSE, marker_server_id = '', marker_generation = 0,
		marker_incarnation_id = '', classification = excluded.classification,
		drift_kinds_json = '[]',
		config_revision = CASE WHEN excluded.config_revision = ''
			THEN backend_inventory.config_revision ELSE excluded.config_revision END,
		observed_json = excluded.observed_json,
		observed_at = excluded.observed_at`
}

func (tx *PlatformTx) upsertPVEBackendInventory(
	ctx context.Context,
	providerID domain.ProviderID,
	hostID domain.HostID,
	observedAt time.Time,
	guest domain.PVEBackendObservation,
	classification domain.BackendClassification,
) (domain.BackendInventory, error) {
	row, err := pveInventoryRow(providerID, hostID, observedAt, guest, classification)
	if err != nil {
		return domain.BackendInventory{}, err
	}
	batch := []any{row}
	var actualID string
	err = tx.rw.QueryRowContext(ctx, pveInventoryUpsert(batch)+" RETURNING id", batch...).Scan(&actualID)
	if err != nil {
		return domain.BackendInventory{}, dbError(err)
	}
	kind := pveServerKind(guest.Type)
	return domain.BackendInventory{
		ID: actualID, ProviderID: providerID, HostID: hostID, Kind: kind,
		PVE:         &domain.PVEBindingRef{GuestType: guest.Type, VMID: guest.VMID},
		DisplayName: guest.Name, Classification: classification,
		ConfigurationDigest: guest.ConfigurationDigest, ObservedAt: observedAt.UTC(),
	}, nil
}

func (tx *PlatformTx) markMissingInventory(ctx context.Context, providerID domain.ProviderID, hostID domain.HostID, observedAt time.Time, seen []string) error {
	query := `UPDATE backend_inventory SET classification = 'missing', drift_kinds_json = '[]', observed_at = ?
		WHERE provider_id = ? AND host_id = ? AND NOT template`
	args := []any{databaseTime(observedAt), providerID, hostID}
	if len(seen) > 0 {
		raw, err := json.Marshal(seen)
		if err != nil {
			return err
		}
		query += " AND backend_ref NOT IN (SELECT jsonb_array_elements_text(?::jsonb))"
		args = append(args, string(raw))
	}
	_, err := tx.rw.ExecContext(ctx, query, args...)
	return err
}

func (tx *PlatformTx) upsertPVETemplates(ctx context.Context, providerID domain.ProviderID, hostID domain.HostID,
	observedAt time.Time, templates []domain.PVEBackendObservation) error {
	for batch := range slices.Chunk(templates, telemetryBatchSize) {
		rows := make([]any, len(batch))
		for i, template := range batch {
			id, err := newID("media")
			if err != nil {
				return err
			}
			rows[i] = []any{id, providerID, hostID, "template", pveBackendRef(template.Type, template.VMID),
				template.Name, dbBytes(template.DiskBytes), databaseTime(observedAt)}
		}
		_, err := tx.rw.ExecContext(ctx, `INSERT INTO media_inventory (
			id, provider_id, host_id, kind, backend_ref, display_name, size_bytes, observed_at
		) VALUES `+rowPlaceholders(rows)+`
		ON CONFLICT(provider_id, backend_ref) DO UPDATE SET
			host_id = excluded.host_id, kind = 'template', display_name = excluded.display_name,
			size_bytes = excluded.size_bytes, observed_at = excluded.observed_at`, rows...)
		if err != nil {
			return dbError(err)
		}
	}
	return nil
}

func validPVEConfigurationDigest(value string) bool {
	if len(value) < 40 || len(value) > 64 {
		return false
	}
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded)*2 == len(value)
}

func pveBackendRef(guestType domain.PVEGuestType, vmid uint32) string {
	return string(guestType) + ":" + strconv.FormatUint(uint64(vmid), 10)
}

func validPowerState(state domain.PowerState) bool {
	return state == domain.PowerStateRunning || state == domain.PowerStateStopped ||
		state == domain.PowerStatePaused || state == domain.PowerStateUnknown
}
