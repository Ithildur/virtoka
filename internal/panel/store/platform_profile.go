package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// CreateProvisioningProfile creates a stable profile and first validated draft.
func (tx *PlatformTx) CreateProvisioningProfile(ctx context.Context, name string, spec domain.ProvisioningProfileSpec, actorID string) (domain.ProvisioningProfile, domain.ProvisioningProfileDraft, error) {
	if err := validateDisplayName(name, "provisioning profile name"); err != nil {
		return domain.ProvisioningProfile{}, domain.ProvisioningProfileDraft{}, err
	}
	if err := spec.Validate(); err != nil {
		return domain.ProvisioningProfile{}, domain.ProvisioningProfileDraft{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if actorID == "" {
		return domain.ProvisioningProfile{}, domain.ProvisioningProfileDraft{}, fmt.Errorf("%w: actor id is required", ErrInvalid)
	}
	id, err := newID("profile")
	if err != nil {
		return domain.ProvisioningProfile{}, domain.ProvisioningProfileDraft{}, err
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		return domain.ProvisioningProfile{}, domain.ProvisioningProfileDraft{}, err
	}
	now := databaseTime(tx.now)
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO provisioning_profiles (id, name, lifecycle, created_at, updated_at)
		VALUES (?, ?, 'active', ?, ?)`, id, name, now, now); err != nil {
		return domain.ProvisioningProfile{}, domain.ProvisioningProfileDraft{}, dbError(err)
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO provisioning_profile_drafts (
		profile_id, spec_json, revision, updated_at, updated_by
	) VALUES (?, ?, 1, ?, ?)`, id, string(raw), now, actorID); err != nil {
		return domain.ProvisioningProfile{}, domain.ProvisioningProfileDraft{}, dbError(err)
	}
	return domain.ProvisioningProfile{
		ID: domain.ProvisioningProfileID(id), Name: name,
		Lifecycle: domain.ProvisioningProfileLifecycleActive, CreatedAt: tx.now, UpdatedAt: tx.now,
	}, domain.ProvisioningProfileDraft{
		ProfileID: domain.ProvisioningProfileID(id), Spec: spec,
		Revision: 1, UpdatedAt: tx.now, UpdatedBy: actorID,
	}, nil
}

// UpdateProvisioningProfileDraft uses optimistic revision control.
func (tx *PlatformTx) UpdateProvisioningProfileDraft(ctx context.Context, profileID domain.ProvisioningProfileID, expected uint64, spec domain.ProvisioningProfileSpec, actorID string) (domain.ProvisioningProfileDraft, error) {
	if expected == 0 || actorID == "" {
		return domain.ProvisioningProfileDraft{}, fmt.Errorf("%w: expected revision and actor are required", ErrInvalid)
	}
	if err := spec.Validate(); err != nil {
		return domain.ProvisioningProfileDraft{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		return domain.ProvisioningProfileDraft{}, err
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE provisioning_profile_drafts SET
		spec_json = ?, revision = revision + 1, updated_at = ?, updated_by = ?
		WHERE profile_id = ? AND revision = ?
		  AND EXISTS (SELECT 1 FROM provisioning_profiles WHERE id = provisioning_profile_drafts.profile_id AND lifecycle = 'active')`,
		string(raw), databaseTime(tx.now), actorID, profileID, expected)
	if err != nil {
		return domain.ProvisioningProfileDraft{}, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.ProvisioningProfileDraft{}, fmt.Errorf("%w: provisioning profile draft revision changed", ErrConflict)
	}
	return domain.ProvisioningProfileDraft{ProfileID: profileID, Spec: spec, Revision: expected + 1, UpdatedAt: tx.now, UpdatedBy: actorID}, nil
}

// PublishProvisioningProfile snapshots a draft after all referenced catalog resources exist.
func (tx *PlatformTx) PublishProvisioningProfile(ctx context.Context, profileID domain.ProvisioningProfileID, expectedDraft uint64, actorID string) (domain.ProvisioningProfileRevision, error) {
	if expectedDraft == 0 || actorID == "" {
		return domain.ProvisioningProfileRevision{}, fmt.Errorf("%w: expected draft revision and actor are required", ErrInvalid)
	}
	var raw string
	if err := tx.rw.QueryRowContext(ctx, `SELECT draft.spec_json
		FROM provisioning_profile_drafts draft
		JOIN provisioning_profiles profile ON profile.id = draft.profile_id
		WHERE draft.profile_id = ? AND draft.revision = ? AND profile.lifecycle = 'active'`, profileID, expectedDraft).Scan(&raw); err != nil {
		if errorsIsNoRows(err) {
			return domain.ProvisioningProfileRevision{}, fmt.Errorf("%w: provisioning profile draft revision changed or profile is retired", ErrConflict)
		}
		return domain.ProvisioningProfileRevision{}, err
	}
	var spec domain.ProvisioningProfileSpec
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		return domain.ProvisioningProfileRevision{}, fmt.Errorf("decode provisioning profile draft: %w", err)
	}
	if err := spec.Validate(); err != nil {
		return domain.ProvisioningProfileRevision{}, fmt.Errorf("%w: stored provisioning profile is invalid: %v", ErrInvalid, err)
	}
	if _, err := tx.profilePlacement(ctx, spec, 0); err != nil {
		return domain.ProvisioningProfileRevision{}, err
	}
	var number uint64
	if err := tx.rw.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision_number), 0) + 1
		FROM provisioning_profile_revisions WHERE profile_id = ?`, profileID).Scan(&number); err != nil {
		return domain.ProvisioningProfileRevision{}, err
	}
	id, err := newID("profile_revision")
	if err != nil {
		return domain.ProvisioningProfileRevision{}, err
	}
	_, err = tx.rw.ExecContext(ctx, `INSERT INTO provisioning_profile_revisions (
		id, profile_id, revision_number, source_draft_revision, provider_kind,
		server_kind, image_revision_id, storage_pool_id, storage_location_id,
		spec_json, published_at, published_by
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, profileID, number, expectedDraft, spec.ProviderKind, spec.Server.Kind,
		spec.ImageRevision, nullStoragePoolID(spec.StoragePool), nullStorageLocationID(spec.StorageLocation),
		raw, databaseTime(tx.now), actorID)
	if err != nil {
		return domain.ProvisioningProfileRevision{}, dbError(err)
	}
	for position, attachment := range spec.Networks {
		rawRate, err := encodeNICRatePolicy(attachment.Rate)
		if err != nil {
			return domain.ProvisioningProfileRevision{}, err
		}
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO provisioning_profile_revision_networks (
			revision_id, network_id, ipv4_prefix_id, ipv6_prefix_id, ipv6_delegation_prefix_id,
			firewall_enabled, rate_policy_json, position
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, id, attachment.NetworkID,
			nullString(attachment.IPv4PrefixID), nullString(attachment.IPv6PrefixID),
			nullString(attachment.IPv6DelegationPrefixID),
			attachment.Firewall, rawRate, position); err != nil {
			return domain.ProvisioningProfileRevision{}, dbError(err)
		}
	}
	return domain.ProvisioningProfileRevision{
		ID: domain.ProvisioningProfileRevisionID(id), ProfileID: profileID,
		Number: number, Spec: spec, PublishedAt: tx.now,
	}, nil
}

// RetireProvisioningProfileRevision prevents new create/reinstall use.
func (tx *PlatformTx) RetireProvisioningProfileRevision(ctx context.Context, revisionID domain.ProvisioningProfileRevisionID, actorID string, reason string) error {
	if actorID == "" || reason == "" {
		return fmt.Errorf("%w: actor and retirement reason are required", ErrInvalid)
	}
	_, err := tx.rw.ExecContext(ctx, `INSERT INTO provisioning_profile_revision_retirements (
		revision_id, retired_at, retired_by, reason
	) VALUES (?, ?, ?, ?)`, revisionID, databaseTime(tx.now), actorID, reason)
	return dbError(err)
}

// GetProvisioningProfileDraft returns the mutable delivery draft and its
// optimistic revision without exposing any published revision as editable.
func (s *Platform) GetProvisioningProfileDraft(ctx context.Context, profileID domain.ProvisioningProfileID) (domain.ProvisioningProfileDraft, error) {
	var draft domain.ProvisioningProfileDraft
	var raw string
	var updatedAt time.Time
	if err := s.db.QueryRowContext(ctx, `SELECT profile_id, spec_json, revision, updated_at, updated_by
		FROM provisioning_profile_drafts WHERE profile_id = ?`, profileID).Scan(
		&draft.ProfileID, &raw, &draft.Revision, &updatedAt, &draft.UpdatedBy,
	); err != nil {
		if errorsIsNoRows(err) {
			return domain.ProvisioningProfileDraft{}, ErrNotFound
		}
		return domain.ProvisioningProfileDraft{}, fmt.Errorf("read Provisioning Profile draft: %w", err)
	}
	if err := json.Unmarshal([]byte(raw), &draft.Spec); err != nil {
		return domain.ProvisioningProfileDraft{}, fmt.Errorf("decode Provisioning Profile draft: %w", err)
	}
	var err error
	draft.UpdatedAt, err = readTime(updatedAt)
	return draft, err
}

const profileRevisionSelect = `SELECT revision.id, revision.profile_id, revision.revision_number,
	revision.spec_json, revision.published_at, retirement.retired_at
	FROM provisioning_profile_revisions revision
	LEFT JOIN provisioning_profile_revision_retirements retirement ON retirement.revision_id = revision.id`

// GetProvisioningProfileRevision returns immutable delivery content.
func (s *Platform) GetProvisioningProfileRevision(ctx context.Context, id domain.ProvisioningProfileRevisionID) (domain.ProvisioningProfileRevision, error) {
	return scanProvisioningProfileRevision(s.db.QueryRowContext(ctx, profileRevisionSelect+" WHERE revision.id = ?", id))
}

func scanProvisioningProfileRevision(row scanner) (domain.ProvisioningProfileRevision, error) {
	var revision domain.ProvisioningProfileRevision
	var raw []byte
	var publishedAt time.Time
	var retiredAt sql.NullTime
	if err := row.Scan(&revision.ID, &revision.ProfileID, &revision.Number, &raw, &publishedAt, &retiredAt); err != nil {
		if errorsIsNoRows(err) {
			return domain.ProvisioningProfileRevision{}, ErrNotFound
		}
		return domain.ProvisioningProfileRevision{}, fmt.Errorf("read provisioning profile revision: %w", err)
	}
	if err := json.Unmarshal(raw, &revision.Spec); err != nil {
		return domain.ProvisioningProfileRevision{}, err
	}
	var err error
	revision.PublishedAt, err = readTime(publishedAt)
	if err != nil {
		return domain.ProvisioningProfileRevision{}, err
	}
	revision.RetiredAt, err = timePtr(retiredAt)
	return revision, err
}

// Publishing only requires a compatible Host. An installation must match the
// selected, enabled Host, including every NIC and prefix on that same Host.
func (tx *PlatformTx) profilePlacement(ctx context.Context, spec domain.ProvisioningProfileSpec, target domain.HostID) (provisionImageCopy, error) {
	var image provisionImageCopy
	var cpuType string
	if spec.Server.PVEQEMU != nil {
		cpuType = spec.Server.PVEQEMU.QEMU.CPUType
	}
	if spec.StoragePool != "" {
		if err := requirePVEProfileStorageContent(ctx, tx.rw, spec.StoragePool, spec.Server.Kind); err != nil {
			return image, err
		}
	}
	networks, err := json.Marshal(spec.Networks)
	if err != nil {
		return image, err
	}
	var intent domain.ProvisionServerIntent
	var qualification, machines []byte
	err = tx.rw.QueryRowContext(ctx, `SELECT h.id, h.provider_id, location.qualification_json, facts.machine_capabilities_json
		FROM hosts h
		LEFT JOIN storage_pools pool ON pool.id = ? AND pool.provider_id = h.provider_id
		LEFT JOIN storage_locations location ON location.id = ? AND location.host_id = h.id
		LEFT JOIN native_host_facts facts ON facts.host_id = location.host_id
		WHERE h.lifecycle = 'enrolled' AND NOT h.maintenance AND h.profile = ?
		  AND (? = 0 OR h.id = ? AND h.enabled)
		  AND (pool.shared OR pool.host_id = h.id OR location.active)
		  AND (? = '' OR EXISTS (SELECT FROM pve_host_facts f WHERE f.host_id = h.id AND ? = ANY(f.cpu_types)))
		  AND NOT EXISTS (
			SELECT FROM jsonb_to_recordset(?::jsonb) a(network_id text, firewall boolean,
				ipv4_prefix_id text, ipv6_prefix_id text, ipv6_delegation_prefix_id text)
			LEFT JOIN provisioning_network_hosts n ON n.host_id = h.id AND n.network_id = a.network_id
			WHERE n.host_id IS NULL OR (h.profile = 'pve' AND NOT a.firewall)
			   OR (a.ipv6_delegation_prefix_id IS NOT NULL AND n.topology <> 'routed')
			   OR EXISTS (
				SELECT FROM (VALUES (a.ipv4_prefix_id, 4, 'address'), (a.ipv6_prefix_id, 6, 'address'),
					(a.ipv6_delegation_prefix_id, 6, 'prefix_delegation')) wanted(id, family, mode)
				LEFT JOIN network_prefix_options p ON p.id = wanted.id AND p.network_id = a.network_id
					AND p.family = wanted.family AND p.allocation_mode = wanted.mode
					AND p.availability_zone_id = h.availability_zone_id AND p.deleted_at IS NULL
				WHERE wanted.id IS NOT NULL AND p.id IS NULL
			   )
		  )
		LIMIT 1`, spec.StoragePool, spec.StorageLocation, spec.ProviderKind, target, target, cpuType, cpuType, string(networks)).
		Scan(&intent.HostID, &intent.ProviderID, &qualification, &machines)
	if errorsIsNoRows(err) {
		return image, fmt.Errorf("%w: storage, CPU and Networks have no common provisioning Host", ErrInvalid)
	}
	if err != nil {
		return image, err
	}
	image, err = provisioningImageOnHost(ctx, tx.rw, intent, spec)
	if imageUnavailable(err) {
		return image, fmt.Errorf("%w: image revision has no usable source or copy on Host", ErrInvalid)
	}
	if err != nil {
		return image, err
	}
	if err := validateTemplateGuest(spec.Server, image.Guest); err != nil {
		return image, err
	}
	if native := spec.Server.NativeQEMU; native != nil {
		err = validateNativePlacement(*native, image.Guest.Firmware, qualification, machines)
	}
	return image, err
}

func validateNativePlacement(spec domain.NativeQEMUSpec, firmware domain.GuestFirmwareContract, qualification, machines []byte) error {
	var storage domain.StorageQualification
	if json.Unmarshal(qualification, &storage) != nil || !storage.SupportsDiskPolicy(spec.Hardware.SystemDisk.IOPolicy()) {
		return fmt.Errorf("%w: StorageLocation has not qualified the selected Native disk policy", ErrInvalid)
	}
	capabilities, err := decodeNativeMachineCapabilities(machines)
	if err != nil {
		return err
	}
	if !nativeProfileSupported(capabilities, spec, firmware) {
		return fmt.Errorf("%w: no eligible Host supports the exact Native machine ABI", ErrInvalid)
	}
	return nil
}

func validateTemplateGuest(server domain.ServerTemplate, guest domain.GuestImageContract) error {
	switch server.Kind {
	case domain.ServerKindPVEQEMU:
		hardware := server.PVEQEMU.Hardware
		if hardware == nil ||
			guest.Architecture == "x86_64" && hardware.MachineFamily == "virt" ||
			guest.Architecture == "aarch64" && hardware.MachineFamily != "virt" ||
			guest.Architecture == "aarch64" && server.PVEQEMU.QEMU.CPUType == domain.CPUTypePortableV2AES ||
			guest.Firmware.TPMModel != "" ||
			!guest.GuestAgent || !server.PVEQEMU.QEMU.GuestAgent {
			return fmt.Errorf("%w: image OS contract does not match the PVE QEMU profile", ErrInvalid)
		}
	case domain.ServerKindPVELXC:
		if guest.Family != domain.GuestOSLinux || guest.CredentialUser != "root" {
			return fmt.Errorf("%w: LXC image must use the Linux guest contract", ErrInvalid)
		}
	case domain.ServerKindNativeQEMU:
		if guest.Architecture != server.NativeQEMU.Architecture ||
			!guest.GuestAgent || !server.NativeQEMU.QEMU.GuestAgent {
			return fmt.Errorf("%w: image OS contract does not match the Native profile", ErrInvalid)
		}
	}
	return nil
}

func nativeHostSupportsProfile(ctx context.Context, queryer sqlReadWriter, hostID domain.HostID,
	spec domain.NativeQEMUSpec, firmware domain.GuestFirmwareContract) (bool, error) {
	capabilities, err := nativeHostMachineCapabilities(ctx, queryer, hostID)
	if err != nil {
		return false, err
	}
	return nativeProfileSupported(capabilities, spec, firmware), nil
}

func nativeProfileSupported(capabilities []domain.NativeMachineCapability, spec domain.NativeQEMUSpec, firmware domain.GuestFirmwareContract) bool {
	for _, capability := range capabilities {
		if capability.Architecture == spec.Architecture && capability.Machine == spec.Machine {
			return capability.SupportsCPU(spec.QEMU.VCPUs, spec.QEMU.CPUType, firmware.Type) &&
				capability.SupportsGuest(firmware, spec.QEMU.GuestAgent) &&
				nativeMachineFamily(spec.Machine) == spec.Hardware.MachineFamily &&
				capability.SupportsQEMUDisk(spec.Hardware.SystemDisk)
		}
	}
	return false
}

func provisioningImageContract(ctx context.Context, queryer sqlReadWriter,
	revisionID domain.ImageRevisionID) (domain.GuestImageContract, error) {
	var format, raw string
	if err := queryer.QueryRowContext(ctx, `SELECT format, contract_json
		FROM image_revisions WHERE id = ? AND retired_at IS NULL`, revisionID).Scan(&format, &raw); err != nil {
		if errorsIsNoRows(err) {
			return domain.GuestImageContract{}, fmt.Errorf("%w: provisioning ImageRevision is unavailable", ErrInvalid)
		}
		return domain.GuestImageContract{}, err
	}
	return decodeProvisioningGuest(format, raw)
}

func decodeProvisioningGuest(format, raw string) (domain.GuestImageContract, error) {
	var contract domain.ImageContract
	if json.Unmarshal([]byte(raw), &contract) != nil || contract.Validate(format) != nil ||
		contract.Purpose != domain.ImagePurposeProvisioning || contract.Guest == nil {
		return domain.GuestImageContract{}, fmt.Errorf("%w: provisioning ImageRevision contract is invalid", ErrInvalid)
	}
	return *contract.Guest, nil
}

func nativeHostMachineCapabilities(ctx context.Context, queryer sqlReadWriter,
	hostID domain.HostID) ([]domain.NativeMachineCapability, error) {
	machines, err := nativeMachineInventory(ctx, queryer, hostID)
	return slices.DeleteFunc(machines, func(machine domain.NativeMachineCapability) bool {
		return !domain.ValidNativeMachine(machine.Architecture, machine.Machine)
	}), err
}

func nativeMachineInventory(ctx context.Context, queryer sqlReadWriter,
	hostID domain.HostID) ([]domain.NativeMachineCapability, error) {
	var raw string
	if err := queryer.QueryRowContext(ctx, `SELECT machine_capabilities_json FROM native_host_facts
		WHERE host_id = ?`, hostID).Scan(&raw); err != nil {
		if errorsIsNoRows(err) {
			return nil, nil
		}
		return nil, err
	}
	return decodeNativeMachineCapabilities([]byte(raw))
}

func decodeNativeMachineCapabilities(raw []byte) ([]domain.NativeMachineCapability, error) {
	if raw == nil {
		return nil, nil
	}
	var capabilities []domain.NativeMachineCapability
	if err := json.Unmarshal(raw, &capabilities); err != nil || len(capabilities) > domain.MaxNativeMachineCapabilities {
		return nil, fmt.Errorf("stored Native Host machine capabilities are invalid")
	}
	for index, capability := range capabilities {
		if capability.Validate() != nil {
			return nil, fmt.Errorf("stored Native Host machine capability is invalid")
		}
		if index > 0 && (capabilities[index-1].Architecture > capability.Architecture ||
			capabilities[index-1].Architecture == capability.Architecture &&
				capabilities[index-1].Machine >= capability.Machine) {
			return nil, fmt.Errorf("stored Native Host machine capabilities are not canonical")
		}
	}
	return capabilities, nil
}
