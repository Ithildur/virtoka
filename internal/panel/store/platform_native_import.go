package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/bits"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

const nativeImportCandidateLifetime = 15 * time.Minute

// NativeImportCandidate pins one immutable, read-only libvirt observation.
// It contains typed facts only; the protected Provider artifact remains on
// the Node and is referenced by digest.
type NativeImportCandidate struct {
	ID                      domain.NativeImportCandidateID  `json:"id"`
	InventoryID             string                          `json:"inventory_id"`
	ProviderID              domain.ProviderID               `json:"provider_id"`
	HostID                  domain.HostID                   `json:"host_id"`
	DomainUUID              string                          `json:"domain_uuid"`
	ConfigurationDigest     string                          `json:"configuration_digest"`
	LiveConfigurationDigest string                          `json:"live_configuration_digest,omitempty"`
	ArtifactSetDigest       string                          `json:"artifact_set_digest"`
	Observation             domain.NativeBackendObservation `json:"observation"`
	State                   string                          `json:"state"`
	OperationID             domain.OperationID              `json:"operation_id,omitempty"`
	CreatedAt               time.Time                       `json:"created_at"`
	ExpiresAt               time.Time                       `json:"expires_at"`
	UpdatedAt               time.Time                       `json:"updated_at"`
}

// CreateNativeImportCandidate snapshots one fresh unclaimed Native inventory
// row. Ordinary inventory reconciliation never calls this method.
func (s *Platform) CreateNativeImportCandidate(ctx context.Context, inventoryID string) (NativeImportCandidate, error) {
	var candidate NativeImportCandidate
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		candidate, err = tx.createNativeImportCandidate(ctx, inventoryID)
		return err
	})
	return candidate, err
}

func (tx *PlatformTx) createNativeImportCandidate(ctx context.Context, inventoryID string) (NativeImportCandidate, error) {
	if inventoryID == "" || len(inventoryID) > 160 {
		return NativeImportCandidate{}, fmt.Errorf("%w: Native inventory identity is invalid", ErrInvalid)
	}
	if _, err := tx.rw.ExecContext(ctx, `UPDATE native_import_candidates
		SET state = 'expired', updated_at = ?
		WHERE state = 'prepared' AND expires_at <= ?`, databaseTime(tx.now), databaseTime(tx.now)); err != nil {
		return NativeImportCandidate{}, dbError(err)
	}
	var providerID domain.ProviderID
	var hostID domain.HostID
	var kind domain.ServerKind
	var backendRef, markerServer, markerIncarnation, classification, digest, raw string
	var observedAt time.Time
	var markerGeneration uint64
	if err := tx.rw.QueryRowContext(ctx, `SELECT provider_id, host_id, backend_kind, backend_ref,
		marker_server_id, marker_generation, marker_incarnation_id, classification,
		config_revision, observed_json, observed_at
		FROM backend_inventory WHERE id = ?`, inventoryID).Scan(&providerID, &hostID, &kind, &backendRef,
		&markerServer, &markerGeneration, &markerIncarnation, &classification, &digest, &raw, &observedAt); err != nil {
		if errorsIsNoRows(err) {
			return NativeImportCandidate{}, ErrNotFound
		}
		return NativeImportCandidate{}, err
	}
	observedTime, err := readTime(observedAt)
	if err != nil {
		return NativeImportCandidate{}, err
	}
	if kind != domain.ServerKindNativeQEMU || classification != string(domain.BackendUnclaimed) ||
		markerServer != "" || markerGeneration != 0 || markerIncarnation != "" ||
		tx.now.Sub(observedTime) > 2*time.Minute || observedTime.After(tx.now.Add(time.Minute)) || !validDigest(digest) {
		return NativeImportCandidate{}, fmt.Errorf("%w: backend is not a fresh unclaimed Native Server", ErrConflict)
	}
	var observed domain.NativeBackendObservation
	if json.Unmarshal([]byte(raw), &observed) != nil || observed.DomainUUID != backendRef ||
		observed.ConfigurationDigest != digest || !validDigest(observed.ArtifactSetDigest) ||
		observed.MarkerState != domain.MarkerStateAbsent || observed.Marker != nil {
		return NativeImportCandidate{}, fmt.Errorf("stored Native inventory is invalid")
	}
	provider, err := tx.GetProvider(ctx, providerID)
	if err != nil {
		return NativeImportCandidate{}, err
	}
	if provider.Profile == domain.ProviderProfileVirtFusion {
		if err := validateVirtFusionImport(observed); err != nil {
			return NativeImportCandidate{}, err
		}
	} else if observed.VirtFusionNativeFilters || observed.VirtFusionRulesUnsupported ||
		slices.ContainsFunc(observed.NICs, func(nic domain.NativeNICObservation) bool { return len(nic.VirtFusionIPs) != 0 }) {
		return NativeImportCandidate{}, domain.ErrVirtFusionNativeFilters
	}
	if existing, err := getCurrentNativeImportCandidate(ctx, tx.rw, inventoryID, digest); err == nil {
		if existing.State != "prepared" || existing.Observation.VirtFusionVersion == observed.VirtFusionVersion &&
			existing.Observation.VirtFusionRulesReadable == observed.VirtFusionRulesReadable &&
			slices.EqualFunc(existing.Observation.NICs, observed.NICs, func(a, b domain.NativeNICObservation) bool {
				return a.VirtFusionPolicyDigest == b.VirtFusionPolicyDigest && slices.EqualFunc(a.VirtFusionIPs, b.VirtFusionIPs, domain.VirtFusionIP.Equal)
			}) {
			return existing, nil
		}
		if _, err := tx.rw.ExecContext(ctx, `UPDATE native_import_candidates SET state = 'expired', updated_at = ? WHERE id = ?`,
			databaseTime(tx.now), existing.ID); err != nil {
			return NativeImportCandidate{}, dbError(err)
		}
	} else if !errors.Is(err, ErrNotFound) {
		return NativeImportCandidate{}, err
	}
	id, err := newID("native-import")
	if err != nil {
		return NativeImportCandidate{}, err
	}
	expires := tx.now.Add(nativeImportCandidateLifetime)
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO native_import_candidates (
		id, inventory_id, provider_id, host_id, domain_uuid, configuration_digest,
		live_configuration_digest, artifact_set_digest, observed_json, state,
		created_at, expires_at, updated_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'prepared', ?, ?, ?)`, id, inventoryID, providerID,
		hostID, backendRef, digest, observed.LiveConfigurationDigest, observed.ArtifactSetDigest, raw,
		databaseTime(tx.now), databaseTime(expires), databaseTime(tx.now)); err != nil {
		return NativeImportCandidate{}, dbError(err)
	}
	return getNativeImportCandidate(ctx, tx.rw, domain.NativeImportCandidateID(id))
}

func validateVirtFusionImport(observed domain.NativeBackendObservation) error {
	if err := domain.CheckVirtFusionImportVersion(observed.VirtFusionVersion); err != nil {
		return err
	}
	if observed.VirtFusionRulesUnsupported {
		return domain.ErrVirtFusionNativeFilters
	}
	if !observed.VirtFusionRulesReadable {
		return domain.ErrVirtFusionRulesUnavailable
	}
	return nil
}

func (s *Platform) GetNativeImportCandidate(ctx context.Context,
	id domain.NativeImportCandidateID) (NativeImportCandidate, error) {
	return getNativeImportCandidate(ctx, s.db, id)
}

func getCurrentNativeImportCandidate(ctx context.Context, queryer sqlQueryer,
	inventoryID, digest string) (NativeImportCandidate, error) {
	var id domain.NativeImportCandidateID
	if err := queryer.QueryRowContext(ctx, `SELECT id FROM native_import_candidates
		WHERE inventory_id = ? AND configuration_digest = ? AND state = 'prepared'
		ORDER BY created_at DESC LIMIT 1`, inventoryID, digest).Scan(&id); err != nil {
		if errorsIsNoRows(err) {
			return NativeImportCandidate{}, ErrNotFound
		}
		return NativeImportCandidate{}, err
	}
	return getNativeImportCandidate(ctx, queryer, id)
}

func getNativeImportCandidate(ctx context.Context, queryer sqlQueryer,
	id domain.NativeImportCandidateID) (NativeImportCandidate, error) {
	var candidate NativeImportCandidate
	var raw string
	var createdAt, expiresAt, updatedAt time.Time
	var operation sql.NullString
	if id == "" {
		return NativeImportCandidate{}, fmt.Errorf("%w: Native import candidate identity is required", ErrInvalid)
	}
	if err := queryer.QueryRowContext(ctx, `SELECT id, inventory_id, provider_id, host_id, domain_uuid,
		configuration_digest, live_configuration_digest, artifact_set_digest, observed_json,
		state, operation_id, created_at, expires_at, updated_at
		FROM native_import_candidates WHERE id = ?`, id).Scan(&candidate.ID, &candidate.InventoryID,
		&candidate.ProviderID, &candidate.HostID, &candidate.DomainUUID, &candidate.ConfigurationDigest,
		&candidate.LiveConfigurationDigest, &candidate.ArtifactSetDigest, &raw, &candidate.State,
		&operation, &createdAt, &expiresAt, &updatedAt); err != nil {
		if errorsIsNoRows(err) {
			return NativeImportCandidate{}, ErrNotFound
		}
		return NativeImportCandidate{}, err
	}
	if json.Unmarshal([]byte(raw), &candidate.Observation) != nil ||
		candidate.Observation.DomainUUID != candidate.DomainUUID ||
		candidate.Observation.ConfigurationDigest != candidate.ConfigurationDigest ||
		candidate.Observation.ArtifactSetDigest != candidate.ArtifactSetDigest {
		return NativeImportCandidate{}, fmt.Errorf("stored Native import candidate is invalid")
	}
	if operation.Valid {
		candidate.OperationID = domain.OperationID(operation.String)
	}
	var err error
	candidate.CreatedAt, err = readTime(createdAt)
	if err != nil {
		return NativeImportCandidate{}, err
	}
	candidate.ExpiresAt, err = readTime(expiresAt)
	if err != nil {
		return NativeImportCandidate{}, err
	}
	candidate.UpdatedAt, err = readTime(updatedAt)
	return candidate, err
}

// NativeImportIntentCreate combines one candidate with explicit platform
// ownership and commercial mappings.
type NativeImportIntentCreate struct {
	Intent             domain.NativeImportServerIntent
	Actor              domain.PrincipalRef
	Idempotency        domain.OperationIdempotency
	RequestID          string
	CapacityFreshAfter time.Time
}

type NativeImportIntentResult struct {
	Operation domain.Operation `json:"operation"`
	Server    domain.Server    `json:"server"`
	Reused    bool             `json:"reused"`
}

// ImportBackendKind returns the immutable Provider kind selected by one
// explicit import Operation. Dispatch uses it only to choose the typed Driver.
func (s *Platform) ImportBackendKind(ctx context.Context,
	operationID domain.OperationID) (domain.ServerKind, error) {
	var kind domain.ServerKind
	var operationType domain.OperationType
	if err := s.db.QueryRowContext(ctx, `SELECT intent.backend_kind, operation.type
		FROM binding_intents intent JOIN operations operation ON operation.id = intent.operation_id
		WHERE intent.operation_id = ?`, operationID).Scan(&kind, &operationType); err != nil {
		if errorsIsNoRows(err) {
			return "", ErrNotFound
		}
		return "", err
	}
	if operationType != domain.OperationTypeServerImport ||
		(kind != domain.ServerKindPVEQEMU && kind != domain.ServerKindPVELXC &&
			kind != domain.ServerKindNativeQEMU) {
		return "", fmt.Errorf("%w: import backend kind is invalid", ErrConflict)
	}
	return kind, nil
}

func (s *Platform) CreateNativeImportIntent(ctx context.Context,
	input NativeImportIntentCreate) (NativeImportIntentResult, error) {
	var result NativeImportIntentResult
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		result, err = tx.createNativeImportIntent(ctx, input)
		return err
	})
	return result, err
}

func (tx *PlatformTx) createNativeImportIntent(ctx context.Context,
	input NativeImportIntentCreate) (NativeImportIntentResult, error) {
	if validateOperationActor(input.Actor) != nil || input.RequestID == "" || input.Idempotency.Method == "" ||
		input.Idempotency.ResourceScope == "" || !input.Idempotency.ExpiresAt.After(tx.now) ||
		input.CapacityFreshAfter.IsZero() {
		return NativeImportIntentResult{}, fmt.Errorf("%w: Native import request identity is invalid", ErrInvalid)
	}
	intent, err := canonicalNativeImportIntent(input.Intent)
	if err != nil {
		return NativeImportIntentResult{}, err
	}
	if intent.CreatedAt.After(tx.now.Add(time.Minute)) {
		return NativeImportIntentResult{}, fmt.Errorf("%w: imported Server creation time is in the future", ErrInvalid)
	}
	input.Intent = intent
	rawInput, err := json.Marshal(intent)
	if err != nil {
		return NativeImportIntentResult{}, err
	}
	canonicalInput, digest, err := canonicalOperationInput(rawInput)
	if err != nil {
		return NativeImportIntentResult{}, err
	}
	if existingID, existingDigest, found, err := tx.idempotentOperation(ctx, input.Actor.ID, input.Idempotency); err != nil {
		return NativeImportIntentResult{}, err
	} else if found {
		if existingDigest != digest {
			return NativeImportIntentResult{}, fmt.Errorf("%w: idempotency key was already used with different input", ErrConflict)
		}
		operation, err := tx.GetOperation(ctx, existingID)
		if err != nil {
			return NativeImportIntentResult{}, err
		}
		if operation.Type != domain.OperationTypeServerImport {
			return NativeImportIntentResult{}, fmt.Errorf("stored idempotency record does not reference a Native import")
		}
		serverID, err := operationServerID(operation)
		if err != nil {
			return NativeImportIntentResult{}, err
		}
		server, err := tx.GetServer(ctx, serverID)
		return NativeImportIntentResult{Operation: operation, Server: server, Reused: true}, err
	}
	candidate, err := getNativeImportCandidate(ctx, tx.rw, intent.CandidateID)
	if err != nil {
		return NativeImportIntentResult{}, err
	}
	if candidate.State != "prepared" || !candidate.ExpiresAt.After(tx.now) ||
		candidate.Observation.MarkerState != domain.MarkerStateAbsent || candidate.Observation.Marker != nil {
		return NativeImportIntentResult{}, fmt.Errorf("%w: Native import candidate is no longer available", ErrConflict)
	}
	host, err := tx.GetHost(ctx, candidate.HostID)
	if err != nil {
		return NativeImportIntentResult{}, err
	}
	providerValue, err := tx.GetProvider(ctx, candidate.ProviderID)
	if err != nil {
		return NativeImportIntentResult{}, err
	}
	if host.ProviderID != candidate.ProviderID || host.Profile != domain.NodeProfileNativeQEMU ||
		host.Lifecycle != domain.HostLifecycleEnrolled || host.Maintenance || host.InstallationID == "" ||
		providerValue.Kind != domain.ProviderKindNativeQEMU || providerValue.State != domain.ProviderStateActive ||
		!host.Capabilities.Has(domain.CapabilityServerImport) ||
		!providerValue.Capabilities.Has(domain.CapabilityServerImport) {
		return NativeImportIntentResult{}, fmt.Errorf("%w: Provider or Host cannot import Native Servers", ErrConflict)
	}
	plan, err := tx.planRevisionAvailable(ctx, intent.PlanRevisionID)
	if err != nil {
		return NativeImportIntentResult{}, err
	}
	if err := requirePlanZone(plan.Spec, host.AvailabilityZoneID); err != nil {
		return NativeImportIntentResult{}, err
	}
	resources, err := NativeImportResourceLimits(candidate.Observation)
	if err != nil {
		return NativeImportIntentResult{}, err
	}
	if !plan.Spec.Resources.Contains(resources) || !nativeImportWithinQoS(candidate.Observation, plan.Spec.QoS) {
		return NativeImportIntentResult{}, fmt.Errorf("%w: Plan limits do not contain imported resources", ErrConflict)
	}
	if err := validateNativeImportMappings(candidate.Observation, intent); err != nil {
		return NativeImportIntentResult{}, err
	}
	incarnationID, err := newID("incarnation")
	if err != nil {
		return NativeImportIntentResult{}, err
	}
	serverValue, _, err := tx.CreateProvisioningServer(ctx, ProvisioningServerCreate{
		Name: intent.Name, Kind: domain.ServerKindNativeQEMU, AvailabilityZoneID: host.AvailabilityZoneID, OwnerID: intent.OwnerID,
		ActorID:   input.Actor.ID,
		CreatedAt: intent.CreatedAt, CreatedAtSource: intent.CreatedAtSource,
	})
	if err != nil {
		return NativeImportIntentResult{}, err
	}
	backendID := string(candidate.ProviderID) + "/native_qemu/" + candidate.DomainUUID
	operationResources := []domain.ResourceRef{
		{Kind: domain.ResourceKindProvider, ID: string(candidate.ProviderID)},
		{Kind: domain.ResourceKindHost, ID: fmt.Sprint(candidate.HostID)},
		{Kind: domain.ResourceKindServer, ID: string(serverValue.ID)},
		{Kind: domain.ResourceKindBackend, ID: backendID},
		{Kind: domain.ResourceKindPlanRevision, ID: string(plan.ID)},
	}
	operation, reused, err := tx.CreateOperation(ctx, domain.OperationCreate{
		Type: domain.OperationTypeServerImport, Actor: input.Actor, Input: canonicalInput,
		BindingGeneration: 1,
		Resources:         operationResources,
		Locks: []domain.OperationLock{
			{Resource: domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(serverValue.ID)}, Generation: 1},
			{Resource: domain.ResourceRef{Kind: domain.ResourceKindBackend, ID: backendID}, Generation: 1},
		},
		CancellationAllowed: false, RetryAllowed: false, Idempotency: input.Idempotency,
		RequestID: input.RequestID,
	})
	if err != nil {
		return NativeImportIntentResult{}, err
	}
	if reused {
		return NativeImportIntentResult{}, fmt.Errorf("idempotency changed during one write transaction")
	}
	binding := domain.BindingIntent{OperationID: operation.ID, ServerID: serverValue.ID,
		ProviderID: candidate.ProviderID, HostID: candidate.HostID, Generation: 1,
		IncarnationID: incarnationID, BackendKind: domain.ServerKindNativeQEMU,
		NativeDomainUUID: candidate.DomainUUID, State: domain.BindingIntentReserved,
		CreatedAt: tx.now, UpdatedAt: tx.now}
	if err := tx.insertBindingIntent(ctx, binding); err != nil {
		return NativeImportIntentResult{}, err
	}
	if _, err := tx.reserveHostResources(ctx, operation.ID, candidate.ProviderID, candidate.HostID,
		serverValue.ID, resources, input.CapacityFreshAfter); err != nil {
		return NativeImportIntentResult{}, err
	}
	vf := providerValue.Profile == domain.ProviderProfileVirtFusion
	if vf && len(candidate.Observation.NICs) != len(plan.Spec.Networks) {
		return NativeImportIntentResult{}, fmt.Errorf("%w: VirtFusion NIC count does not match the selected Plan", ErrConflict)
	}
	for _, observed := range candidate.Observation.NICs {
		mapping := nativeImportNetworkMapping(intent.NetworkMappings, observed.DeviceIndex)
		nic, err := tx.reserveObservedNIC(ctx, operation.ID, serverValue.ID, candidate.HostID, 1,
			mapping.NetworkID, observedNIC{DeviceIndex: observed.DeviceIndex, MAC: observed.MAC,
				Bridge: observed.Bridge, VLANID: observed.VLANID, Rate: observed.Rate})
		if err != nil {
			return NativeImportIntentResult{}, err
		}
		if vf {
			if int(nic.DeviceIndex) >= len(plan.Spec.Networks) {
				return NativeImportIntentResult{}, fmt.Errorf("%w: imported NIC is outside the Plan", ErrConflict)
			}
			err := tx.reserveVirtFusionIPs(ctx, operation.ID, host.AvailabilityZoneID, nic, observed.VirtFusionIPs, plan.Spec.Networks[nic.DeviceIndex])
			if err != nil {
				return NativeImportIntentResult{}, err
			}
		}
	}
	dataIndex := uint8(0)
	for _, mapping := range intent.DiskMappings {
		observed, _ := nativeImportDisk(candidate.Observation.Disks, mapping.Device)
		deviceIndex := uint8(0)
		if mapping.Role == "data" {
			dataIndex++
			deviceIndex = dataIndex
		}
		volume, err := tx.reserveNativeImportedVolume(ctx, operation.ID, serverValue.ID,
			candidate.ProviderID, candidate.HostID, observed, mapping.Role, deviceIndex)
		if err != nil {
			return NativeImportIntentResult{}, err
		}
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO native_import_volumes (
			operation_id, device, volume_id
		) VALUES (?, ?, ?)`, operation.ID, observed.Device, volume.ID); err != nil {
			return NativeImportIntentResult{}, dbError(err)
		}
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE native_import_candidates
		SET state = 'adopting', operation_id = ?, updated_at = ?
		WHERE id = ? AND state = 'prepared' AND operation_id IS NULL AND expires_at > ?`,
		operation.ID, databaseTime(tx.now), candidate.ID, databaseTime(tx.now))
	if err != nil {
		return NativeImportIntentResult{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return NativeImportIntentResult{}, fmt.Errorf("%w: Native import candidate changed", ErrConflict)
	}
	return NativeImportIntentResult{Operation: operation, Server: serverValue}, nil
}

func canonicalNativeImportIntent(intent domain.NativeImportServerIntent) (domain.NativeImportServerIntent, error) {
	if intent.CandidateID == "" || domain.ValidateServerName(intent.Name) != nil || intent.OwnerID == "" ||
		intent.PlanRevisionID == "" || len(intent.DiskMappings) == 0 ||
		intent.CreatedAt.IsZero() || intent.CreatedAtSource != domain.ServerCreatedAtAdministratorConfirmed ||
		len(intent.DiskMappings) > 33 || len(intent.NetworkMappings) == 0 || len(intent.NetworkMappings) > 8 {
		return domain.NativeImportServerIntent{}, fmt.Errorf("%w: complete Native import selection is required", ErrInvalid)
	}
	intent.CreatedAt = intent.CreatedAt.UTC()
	intent.DiskMappings = slices.Clone(intent.DiskMappings)
	intent.NetworkMappings = slices.Clone(intent.NetworkMappings)
	slices.SortFunc(intent.DiskMappings, func(left, right domain.NativeImportDiskMapping) int {
		return strings.Compare(left.Device, right.Device)
	})
	slices.SortFunc(intent.NetworkMappings, func(left, right domain.NativeImportNetworkMapping) int {
		return int(left.DeviceIndex) - int(right.DeviceIndex)
	})
	system := 0
	for index, mapping := range intent.DiskMappings {
		if mapping.Device == "" || len(mapping.Device) > 32 ||
			(mapping.Role != "system" && mapping.Role != "data") ||
			index > 0 && intent.DiskMappings[index-1].Device == mapping.Device {
			return domain.NativeImportServerIntent{}, fmt.Errorf("%w: Native import disk mapping is invalid", ErrInvalid)
		}
		if mapping.Role == "system" {
			system++
		}
	}
	if system != 1 {
		return domain.NativeImportServerIntent{}, fmt.Errorf("%w: Native import requires exactly one system disk", ErrInvalid)
	}
	for index, mapping := range intent.NetworkMappings {
		if mapping.NetworkID == "" || mapping.DeviceIndex >= 8 ||
			index > 0 && intent.NetworkMappings[index-1].DeviceIndex == mapping.DeviceIndex {
			return domain.NativeImportServerIntent{}, fmt.Errorf("%w: Native import Network mapping is invalid", ErrInvalid)
		}
	}
	return intent, nil
}

// NativeImportResourceLimits counts configured CPUs, excluding empty hotplug slots.
func NativeImportResourceLimits(observation domain.NativeBackendObservation) (domain.ResourceLimits, error) {
	resources := domain.ResourceLimits{VCPUs: observation.Observed.Resources.VCPUsCurrent,
		MemoryBytes: observation.Observed.Resources.MemoryMaximumBytes, NICs: uint16(len(observation.NICs))}
	var storage uint64
	for _, disk := range observation.Disks {
		if disk.CapacityBytes == 0 {
			return domain.ResourceLimits{}, fmt.Errorf("%w: imported Native disk capacity is unavailable", ErrConflict)
		}
		next, carry := bits.Add64(storage, uint64(disk.CapacityBytes), 0)
		if carry != 0 {
			return domain.ResourceLimits{}, fmt.Errorf("%w: imported storage exceeds uint64", ErrInvalid)
		}
		storage = next
	}
	resources.StorageBytes = domain.Bytes(storage)
	if resources.VCPUs == 0 || resources.MemoryBytes == 0 || resources.StorageBytes == 0 || resources.NICs == 0 {
		return domain.ResourceLimits{}, fmt.Errorf("%w: imported Native resources are incomplete", ErrConflict)
	}
	return resources, nil
}

func nativeImportWithinQoS(observation domain.NativeBackendObservation, limits domain.QoSLimits) bool {
	for _, disk := range observation.Disks {
		if !disk.QoS.Within(limits.BlockIO) {
			return false
		}
	}
	for _, nic := range observation.NICs {
		if !nic.Rate.Within(limits.NIC) {
			return false
		}
	}
	return true
}

func validateNativeImportMappings(observation domain.NativeBackendObservation,
	intent domain.NativeImportServerIntent) error {
	if len(observation.Disks) != len(intent.DiskMappings) || len(observation.NICs) != len(intent.NetworkMappings) {
		return fmt.Errorf("%w: Native import mappings are incomplete", ErrConflict)
	}
	for _, mapping := range intent.DiskMappings {
		disk, found := nativeImportDisk(observation.Disks, mapping.Device)
		if !found || disk.LocationID == "" || disk.ObjectPath == "" || disk.CapacityBytes == 0 ||
			(disk.Format != "qcow2" && disk.Format != "raw") || disk.SourceKind != "file" {
			return fmt.Errorf("%w: Native disk is not mapped to a supported StorageLocation", ErrConflict)
		}
	}
	for _, mapping := range intent.NetworkMappings {
		nic, found := nativeImportNIC(observation.NICs, mapping.DeviceIndex)
		mac, err := net.ParseMAC(nic.MAC)
		if !found || nic.SourceKind != "bridge" || nic.Bridge == "" || err != nil || len(mac) != 6 ||
			net.HardwareAddr(mac).String() != nic.MAC {
			return fmt.Errorf("%w: Native NIC is not mapped to a supported bridge", ErrConflict)
		}
	}
	return nil
}

func nativeImportDisk(disks []domain.NativeDiskObservation, device string) (domain.NativeDiskObservation, bool) {
	for _, disk := range disks {
		if disk.Device == device {
			return disk, true
		}
	}
	return domain.NativeDiskObservation{}, false
}

func nativeImportNIC(nics []domain.NativeNICObservation, index uint8) (domain.NativeNICObservation, bool) {
	for _, nic := range nics {
		if nic.DeviceIndex == index {
			return nic, true
		}
	}
	return domain.NativeNICObservation{}, false
}

func nativeImportNetworkMapping(mappings []domain.NativeImportNetworkMapping,
	index uint8) domain.NativeImportNetworkMapping {
	position, found := slices.BinarySearchFunc(mappings, index,
		func(mapping domain.NativeImportNetworkMapping, target uint8) int {
			return int(mapping.DeviceIndex) - int(target)
		})
	if !found {
		return domain.NativeImportNetworkMapping{}
	}
	return mappings[position]
}

// Preserve the original guest network settings. A filter grant alone never
// establishes ownership of an address or a delegated subnet.
func (tx *PlatformTx) reserveVirtFusionIPs(ctx context.Context, operationID domain.OperationID, zone domain.AvailabilityZoneID,
	nic domain.ServerNIC, ips []domain.VirtFusionIP, entitlement domain.NICEntitlement) error {
	item := planNIC{index: int(nic.DeviceIndex)}
	var v4, v6 []netip.Addr
	var units []netip.Prefix
	var ipv4, ipv6 domain.VirtFusionIP
	for _, ip := range ips {
		addr := ip.Address.Addr()
		if !ip.Address.IsValid() || addr.Is4In6() || !addr.IsGlobalUnicast() ||
			ip.Delegation.IsValid() && (!addr.Is6() || !ip.Delegation.Addr().Is6() || ip.Delegation != ip.Delegation.Masked()) {
			return fmt.Errorf("%w: invalid VirtFusion address on NIC %d", ErrConflict, nic.DeviceIndex)
		}
		for _, guest := range ip.RoutedIPv6 {
			if !ip.Delegation.Contains(guest) || !guest.IsGlobalUnicast() || guest.Is4In6() {
				return fmt.Errorf("%w: invalid address in IPv6 delegation on NIC %d", ErrConflict, nic.DeviceIndex)
			}
		}
		if addr.Is6() {
			ipv6 = ip
			v6 = append(v6, addr)
			item.ipv6Length = ip.Address.Bits()
			continue
		}
		prefix := ip.Address.Masked()
		if entitlement.IPv424Units != 0 {
			if prefix.Bits() != 24 || ip.Gateway != prefix.Addr().Next() {
				return fmt.Errorf("%w: VirtFusion IPv4 settings differ from the /24 gateway", ErrConflict)
			}
			if !slices.Contains(units, prefix) {
				units = append(units, prefix)
			}
		} else if len(v4) > 0 && (prefix != ipv4.Address.Masked() || ip.Gateway != ipv4.Gateway) {
			return fmt.Errorf("%w: VirtFusion NIC spans multiple IPv4 pools", ErrConflict)
		}
		ipv4 = ip
		v4 = append(v4, addr)
	}
	item.ipv4Count, item.ipv6Count = len(v4), len(v6)
	if len(units) > 0 {
		item.blockCount, item.blockUnits = 1, len(units)
	}
	if ipv6.Delegation.IsValid() {
		item.delegationCount, item.delegationLength = 1, ipv6.Delegation.Bits()
	}
	if !item.matches(entitlement) {
		return fmt.Errorf("%w: VirtFusion addresses on NIC %d do not match the selected Plan", ErrConflict, nic.DeviceIndex)
	}
	if len(v4) > 0 {
		prefix, err := tx.importAddressPool(ctx, zone, nic.NetworkID, ipv4, len(units) > 0)
		if err != nil {
			return err
		}
		if len(units) > 0 {
			block, err := tx.reserveIPv4Units(ctx, operationID, nic.ID, prefix, entitlement.IPv424Units, "", units, nil)
			if err != nil {
				return err
			}
			if err := tx.retainIPv4BlockAddresses(ctx, block.ID, v4); err != nil {
				return err
			}
		} else if err := tx.reserveExactIPs(ctx, operationID, nic.ID, nic.NetworkID, prefix, v4); err != nil {
			return err
		}
	}
	if len(v6) > 0 {
		prefix, err := tx.importAddressPool(ctx, zone, nic.NetworkID, ipv6, false)
		if err != nil {
			return err
		}
		if err := tx.reserveExactIPs(ctx, operationID, nic.ID, nic.NetworkID, prefix, v6); err != nil {
			return err
		}
		if subnet := ipv6.Delegation; subnet.IsValid() {
			var pool string
			err = tx.rw.QueryRowContext(ctx, `SELECT id FROM network_prefix_options
				WHERE network_id = ? AND availability_zone_id = ? AND deleted_at IS NULL
				  AND allocation_mode = 'prefix_delegation' AND delegated_prefix_length = ?
				  AND prefix >>= ?::cidr FOR UPDATE`, nic.NetworkID, zone, subnet.Bits(), subnet.String()).Scan(&pool)
			if errorsIsNoRows(err) {
				return fmt.Errorf("%w: no matching pool for delegated subnet %s", ErrConflict, subnet)
			}
			if err != nil {
				return err
			}
			if _, err := tx.insertPrefixDelegation(ctx, operationID, nic.ID, nic.NetworkID, pool, subnet); err != nil {
				return err
			}
			if len(ipv6.RoutedIPv6) != 0 {
				return tx.insertIPAssignments(ctx, operationID, nic.ID, nic.NetworkID, pool, "", addressStrings(ipv6.RoutedIPv6))
			}
		}
	}
	return nil
}

func (tx *PlatformTx) importAddressPool(ctx context.Context, zone domain.AvailabilityZoneID, network domain.NetworkID,
	ip domain.VirtFusionIP, whole24 bool) (string, error) {
	var id string
	err := tx.rw.QueryRowContext(ctx, `SELECT id FROM network_prefix_options
		WHERE network_id = ? AND availability_zone_id = ? AND deleted_at IS NULL AND allocation_mode = 'address'
		AND ((? AND address_assignment_mode = 'whole_24' AND prefix >>= ?::cidr)
		  OR (NOT ? AND address_assignment_mode = 'individual' AND prefix = ?::cidr AND gateway IS NOT DISTINCT FROM ?::inet))
		FOR UPDATE`, network, zone, whole24, ip.Address.Masked().String(), whole24, ip.Address.Masked().String(), addrOrNil(ip.Gateway)).Scan(&id)
	if errorsIsNoRows(err) {
		return "", fmt.Errorf("%w: no matching address pool and gateway for %s", ErrConflict, ip.Address)
	}
	return id, err
}

func (tx *PlatformTx) reserveNativeImportedVolume(ctx context.Context, operationID domain.OperationID,
	serverID domain.ServerID, providerID domain.ProviderID, hostID domain.HostID,
	observed domain.NativeDiskObservation, role string, deviceIndex uint8) (domain.Volume, error) {
	if err := tx.requireOperationResourceLock(ctx, operationID, domain.ResourceKindServer, string(serverID)); err != nil {
		return domain.Volume{}, err
	}
	if observed.LocationID == "" || observed.ObjectPath == "" || observed.CapacityBytes == 0 ||
		(observed.Format != "qcow2" && observed.Format != "raw") ||
		(role != "system" && role != "data") || (role == "data") != (deviceIndex > 0) {
		return domain.Volume{}, fmt.Errorf("%w: imported Native Volume is invalid", ErrInvalid)
	}
	var count int
	if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM storage_locations
		WHERE id = ? AND provider_id = ? AND host_id = ? AND lifecycle = 'active'`,
		observed.LocationID, providerID, hostID).Scan(&count); err != nil {
		return domain.Volume{}, err
	}
	if count != 1 {
		return domain.Volume{}, fmt.Errorf("%w: imported Native StorageLocation is unavailable", ErrConflict)
	}
	if err := tx.requireStorageCapacity(ctx, domain.StorageRef{LocationID: observed.LocationID}, observed.CapacityBytes); err != nil {
		return domain.Volume{}, err
	}
	id, err := newID("volume")
	if err != nil {
		return domain.Volume{}, err
	}
	marker, err := newID("volume-marker")
	if err != nil {
		return domain.Volume{}, err
	}
	backing, err := json.Marshal(nonNilVolumeBacking(observed.BackingChain))
	if err != nil {
		return domain.Volume{}, err
	}
	bitmaps, err := json.Marshal(nonNilVolumeBitmaps(observed.Bitmaps))
	if err != nil {
		return domain.Volume{}, err
	}
	volume := domain.Volume{ID: id, ServerID: serverID,
		Storage: domain.StorageRef{LocationID: observed.LocationID}, SourceKind: domain.VolumeSourceFile,
		ObjectPath: observed.ObjectPath, OwnershipMarker: marker, Format: observed.Format,
		Role: role, DeviceIndex: deviceIndex, SizeBytes: observed.CapacityBytes,
		AllocatedBytes: observed.AllocationBytes, BackingState: observed.BackingState,
		BackingChain: slices.Clone(observed.BackingChain), Bitmaps: slices.Clone(observed.Bitmaps),
		Lifecycle: domain.VolumeLifecycleReserved, OperationID: operationID,
		CreatedAt: tx.now, UpdatedAt: tx.now}
	if volume.ValidateObjectFacts() != nil {
		return domain.Volume{}, fmt.Errorf("%w: imported Native Volume storage facts are invalid", ErrInvalid)
	}
	now := databaseTime(tx.now)
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO volumes (
		id, server_id, storage_location_id, binding_generation, backend_object_id, object_path,
		source_kind, ownership_marker, format, role, device_index, size_bytes, allocated_bytes,
		backing_state, backing_chain_json, bitmaps_json, lifecycle, operation_id,
		created_at, updated_at
	) VALUES (?, ?, ?, 0, '', ?, 'file', ?, ?, ?, ?, ?, ?, ?, ?, ?, 'reserved', ?, ?, ?)`, id, serverID,
		observed.LocationID, observed.ObjectPath, marker, observed.Format, role, deviceIndex,
		dbBytes(observed.CapacityBytes), dbBytes(observed.AllocationBytes), observed.BackingState,
		string(backing), string(bitmaps), operationID, now, now); err != nil {
		return domain.Volume{}, dbError(err)
	}
	return volume, nil
}
