package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
)

// ProvisioningIntentCreate supplies request-scoped metadata around the typed
// immutable provisioning selection.
type ProvisioningIntentCreate struct {
	Intent             domain.ProvisionServerIntent
	Actor              domain.PrincipalRef
	Idempotency        domain.OperationIdempotency
	RequestID          string
	CapacityFreshAfter time.Time

	existingServerID       domain.ServerID
	reservationOperationID domain.OperationID
	requireReplay          bool
}

// ProvisioningIntentResult identifies the durable aggregate created before a
// Provider call. Reservation details remain normalized platform facts.
type ProvisioningIntentResult struct {
	Operation domain.Operation `json:"operation"`
	Server    domain.Server    `json:"server"`
	Reused    bool             `json:"reused"`
}

type provisionOperationInput struct {
	domain.ProvisionServerIntent
	Delivery          domain.ProvisioningProfileSpec `json:"delivery"`
	InitialCredential *struct {
		Username string `json:"username"`
	} `json:"initial_credential,omitempty"`
	SSHAccess *domain.GuestSSHAccess `json:"ssh_access,omitzero"`
}

type volumeReservation struct {
	id          string
	marker      string
	deviceIndex uint8
	size        domain.Bytes
}

type provisionVolume struct {
	volumeReservation
	role   string
	format string
}

// CreateProvisioningIntent atomically fixes the commercial and delivery
// revisions, creates Server identity/Owner, reserves compute/network/storage,
// and writes the durable Operation. It performs no Provider call.
func (s *Platform) CreateProvisioningIntent(ctx context.Context, input ProvisioningIntentCreate) (ProvisioningIntentResult, error) {
	var result ProvisioningIntentResult
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		result, err = tx.createProvisioningIntent(ctx, input)
		return err
	})
	return result, err
}

func (tx *PlatformTx) createProvisioningIntent(ctx context.Context, input ProvisioningIntentCreate) (ProvisioningIntentResult, error) {
	if input.Intent.OwnerID == "" || input.Intent.PlanRevisionID == "" || input.Intent.HostID <= 0 || input.Intent.ImageID == "" {
		return ProvisioningIntentResult{}, fmt.Errorf("%w: complete provisioning selection is required", ErrInvalid)
	}
	if err := validateOperationActor(input.Actor); err != nil {
		return ProvisioningIntentResult{}, err
	}
	if input.RequestID == "" || input.Idempotency.Method == "" || input.Idempotency.ResourceScope == "" ||
		!input.Idempotency.ExpiresAt.After(tx.now) {
		return ProvisioningIntentResult{}, fmt.Errorf("%w: request ID and unexpired idempotency contract are required", ErrInvalid)
	}
	requestedInput, err := json.Marshal(input.Intent)
	if err != nil {
		return ProvisioningIntentResult{}, fmt.Errorf("encode provisioning intent: %w", err)
	}
	canonicalRequest, requestDigest, err := canonicalOperationInput(requestedInput)
	if err != nil {
		return ProvisioningIntentResult{}, err
	}
	if existingID, existingDigest, found, err := tx.idempotentOperation(ctx, input.Actor.ID, input.Idempotency); err != nil {
		return ProvisioningIntentResult{}, err
	} else if found {
		if existingDigest != requestDigest {
			return ProvisioningIntentResult{}, fmt.Errorf("%w: idempotency key was already used with different input", ErrConflict)
		}
		operation, err := tx.GetOperation(ctx, existingID)
		if err != nil {
			return ProvisioningIntentResult{}, err
		}
		if operation.Type != domain.OperationTypeServerProvision {
			return ProvisioningIntentResult{}, fmt.Errorf("stored idempotency record references the wrong Operation type")
		}
		serverID, err := operationServerID(operation)
		if err != nil {
			return ProvisioningIntentResult{}, err
		}
		server, err := tx.GetServer(ctx, serverID)
		if err != nil {
			return ProvisioningIntentResult{}, err
		}
		return ProvisioningIntentResult{Operation: operation, Server: server, Reused: true}, nil
	}
	if input.requireReplay {
		return ProvisioningIntentResult{}, fmt.Errorf("%w: installation has already been submitted", ErrConflict)
	}

	var plan domain.PlanRevision
	if input.existingServerID != "" {
		plan.ID = input.Intent.PlanRevisionID
		var raw string
		if err := tx.rw.QueryRowContext(ctx, `SELECT spec_json FROM plan_revisions WHERE id = ?`, plan.ID).Scan(&raw); err != nil {
			return ProvisioningIntentResult{}, err
		}
		if json.Unmarshal([]byte(raw), &plan.Spec) != nil || plan.Spec.Validate() != nil {
			return ProvisioningIntentResult{}, fmt.Errorf("stored Plan revision is invalid")
		}
	} else {
		plan, err = tx.planRevisionAvailable(ctx, input.Intent.PlanRevisionID)
	}
	if err != nil {
		return ProvisioningIntentResult{}, err
	}
	intent := input.Intent
	delivery, host, err := tx.installationDelivery(ctx, intent, plan.Spec)
	if err != nil {
		return ProvisioningIntentResult{}, err
	}
	intent.ProviderID = host.ProviderID
	intent.AvailabilityZoneID = host.AvailabilityZoneID
	if err := requirePlanInstallation(ctx, tx.rw, plan.Spec, intent.AvailabilityZoneID, delivery.ImageRevision); err != nil {
		return ProvisioningIntentResult{}, err
	}
	requested := delivery.Resources()
	if !plan.Spec.Resources.Contains(requested) || !delivery.WithinQoS(plan.Spec.QoS) {
		return ProvisioningIntentResult{}, fmt.Errorf("%w: Plan limits do not contain the requested resources", ErrConflict)
	}
	imageCopy, err := tx.profilePlacement(ctx, delivery, host.ID)
	if err != nil {
		return ProvisioningIntentResult{}, err
	}
	networkAllocations, err := tx.profileNetworkAllocations(ctx, plan.Spec, delivery)
	if err != nil {
		return ProvisioningIntentResult{}, err
	}
	if err := tx.requireHostProvisionReady(ctx, intent.HostID, input.CapacityFreshAfter); err != nil {
		return ProvisioningIntentResult{}, err
	}
	if err := tx.requireProvisionCapabilities(ctx, host); err != nil {
		return ProvisioningIntentResult{}, err
	}
	imageContract := imageCopy.Guest
	intent.Timezone, err = guestTimezone(intent.Timezone, host.GuestTimezone)
	if err != nil {
		return ProvisioningIntentResult{}, err
	}
	if imageContract.Family == domain.GuestOSWindows && len(intent.SSHKeyIDs) != 0 {
		return ProvisioningIntentResult{}, fmt.Errorf("%w: Windows provisioning does not accept SSH keys", ErrInvalid)
	}
	if delivery.Server.Kind == domain.ServerKindPVELXC && len(intent.SSHKeyIDs) != 0 {
		return ProvisioningIntentResult{}, fmt.Errorf("%w: PVE LXC clone provisioning does not accept SSH keys", ErrInvalid)
	}
	credentialUser := imageContract.CredentialUser
	sshAccess, err := selectedGuestSSHAccess(ctx, tx.rw, intent.OwnerID,
		credentialUser, intent.SSHKeyIDs)
	if err != nil {
		return ProvisioningIntentResult{}, err
	}
	volumes, err := newProvisionVolumes(delivery)
	if err != nil {
		return ProvisioningIntentResult{}, err
	}
	incarnationID, err := newID("incarnation")
	if err != nil {
		return ProvisioningIntentResult{}, err
	}
	bindingIntent := domain.BindingIntent{
		ProviderID: intent.ProviderID, HostID: intent.HostID,
		Generation: 1, IncarnationID: incarnationID, BackendKind: delivery.Server.Kind,
		State: domain.BindingIntentReserved, CreatedAt: tx.now, UpdatedAt: tx.now,
	}
	switch delivery.Server.Kind {
	case domain.ServerKindPVEQEMU:
		bindingIntent.PVEGuestType = domain.PVEGuestTypeQEMU
	case domain.ServerKindPVELXC:
		bindingIntent.PVEGuestType = domain.PVEGuestTypeLXC
	case domain.ServerKindNativeQEMU:
		bindingIntent.NativeDomainUUID, err = newUUID()
		if err != nil {
			return ProvisioningIntentResult{}, err
		}
	}
	var server domain.Server
	if input.existingServerID != "" {
		server, err = tx.GetServer(ctx, input.existingServerID)
	} else {
		server, _, err = tx.CreateProvisioningServer(ctx, ProvisioningServerCreate{
			Name: intent.Name, Kind: delivery.Server.Kind, allowGeneratedHostname: true,
			AvailabilityZoneID: intent.AvailabilityZoneID, OwnerID: input.Intent.OwnerID, ActorID: input.Actor.ID,
		})
	}
	if err != nil {
		return ProvisioningIntentResult{}, err
	}
	intent.Name = server.Name
	resources := provisioningResources(intent, server.ID, delivery, volumes)
	resources = append(resources, domain.ResourceRef{Kind: domain.ResourceKindImageRevision, ID: string(delivery.ImageRevision)})
	operationInput := provisionOperationInput{ProvisionServerIntent: intent, SSHAccess: sshAccess, Delivery: delivery}
	if sshAccess == nil {
		operationInput.InitialCredential = &struct {
			Username string `json:"username"`
		}{Username: credentialUser}
	}
	resolvedInput, err := json.Marshal(operationInput)
	if err != nil {
		return ProvisioningIntentResult{}, fmt.Errorf("encode resolved provisioning intent: %w", err)
	}
	operation, reused, err := tx.CreateOperation(ctx, domain.OperationCreate{
		Type:              domain.OperationTypeServerProvision,
		Actor:             input.Actor,
		Input:             resolvedInput,
		IdempotencyInput:  canonicalRequest,
		BindingGeneration: 1,
		Resources:         resources,
		Locks: []domain.OperationLock{{
			Resource:   domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(server.ID)},
			Generation: 1,
		}},
		CancellationAllowed: true,
		Idempotency:         input.Idempotency,
		RequestID:           input.RequestID,
	})
	if err != nil {
		return ProvisioningIntentResult{}, err
	}
	if reused {
		return ProvisioningIntentResult{}, fmt.Errorf("idempotency changed during one write transaction")
	}
	if sshAccess == nil {
		if err := tx.createGuestCredential(ctx, operation.ID, server.ID, 1,
			domain.OperationSecretInitialCredential, credentialUser, tx.now, time.Time{}, nil); err != nil {
			return ProvisioningIntentResult{}, err
		}
	}
	bindingIntent.OperationID = operation.ID
	bindingIntent.ServerID = server.ID
	if err := tx.insertBindingIntent(ctx, bindingIntent); err != nil {
		return ProvisioningIntentResult{}, err
	}
	if input.reservationOperationID != "" {
		err = tx.beginPreallocationInstall(ctx, operation.ID, input.reservationOperationID, server.ID, intent, delivery)
	} else {
		err = tx.reserveProvisioningResources(ctx, operation.ID, server.ID, intent, delivery,
			networkAllocations, input.CapacityFreshAfter)
	}
	if err != nil {
		return ProvisioningIntentResult{}, err
	}
	storage := delivery.StorageRef()
	if input.reservationOperationID == "" {
		if err := tx.requireStorageCapacity(ctx, storage, provisionStorageBytes(delivery)); err != nil {
			return ProvisioningIntentResult{}, err
		}
	}
	for _, volume := range volumes {
		if _, err := tx.insertReservedVolume(ctx, operation.ID, server.ID, storage, volume.id, volume.marker,
			volume.format, volume.role, volume.deviceIndex, volume.size); err != nil {
			return ProvisioningIntentResult{}, err
		}
	}
	if imageCopy.ID == "" {
		copy, err := tx.ensureImageCopy(ctx, operation, delivery.ImageRevision,
			storage, intent.ProviderID, intent.HostID)
		if err != nil {
			return ProvisioningIntentResult{}, err
		}
		imageCopy.ID = copy.ID
	}
	if err := tx.LinkReservedVolumeImage(ctx, operation.ID, volumes[0].id, imageCopy.ID); err != nil {
		return ProvisioningIntentResult{}, err
	}
	return ProvisioningIntentResult{Operation: operation, Server: server}, nil
}

func newProvisionVolumes(spec domain.ProvisioningProfileSpec) ([]provisionVolume, error) {
	systemFormat := "qcow2"
	if spec.ProviderKind == domain.ProviderKindPVE {
		systemFormat = "pve_managed"
	}
	volumes := []provisionVolume{{role: "system", format: systemFormat, volumeReservation: volumeReservation{size: spec.SystemDiskSize}}}
	for index, disk := range spec.DataDisks {
		volumes = append(volumes, provisionVolume{role: "data", format: "qcow2",
			volumeReservation: volumeReservation{deviceIndex: uint8(index + 1), size: disk.SizeBytes}})
	}
	if spec.ProviderKind == domain.ProviderKindNativeQEMU {
		volumes = append(volumes, provisionVolume{role: "cloud_init", format: "raw",
			volumeReservation: volumeReservation{deviceIndex: 32, size: domain.NativeCloudInitVolumeSize}})
	}
	for index := range volumes {
		volume := &volumes[index]
		var err error
		volume.id, err = newID("volume")
		if err != nil {
			return nil, err
		}
		volume.marker, err = newID("volume-marker")
		if err != nil {
			return nil, err
		}
	}
	return volumes, nil
}

func provisionStorageBytes(spec domain.ProvisioningProfileSpec) domain.Bytes {
	size := spec.Resources().StorageBytes
	if spec.ProviderKind == domain.ProviderKindNativeQEMU {
		size += domain.NativeCloudInitVolumeSize
	}
	return size
}

func provisioningResources(intent domain.ProvisionServerIntent, serverID domain.ServerID, spec domain.ProvisioningProfileSpec,
	volumes []provisionVolume) []domain.ResourceRef {
	resources := []domain.ResourceRef{
		{Kind: domain.ResourceKindProvider, ID: string(intent.ProviderID)},
		{Kind: domain.ResourceKindAvailabilityZone, ID: string(intent.AvailabilityZoneID)},
		{Kind: domain.ResourceKindHost, ID: fmt.Sprint(intent.HostID)},
		{Kind: domain.ResourceKindServer, ID: string(serverID)},
		{Kind: domain.ResourceKindPlanRevision, ID: string(intent.PlanRevisionID)},
		storageResource(spec.StorageRef()),
	}
	for _, volume := range volumes {
		resources = append(resources, domain.ResourceRef{Kind: domain.ResourceKindVolume, ID: volume.id})
	}
	for _, attachment := range spec.Networks {
		resources = append(resources, domain.ResourceRef{Kind: domain.ResourceKindNetwork, ID: string(attachment.NetworkID)})
	}
	return resources
}

func (tx *PlatformTx) reserveProvisioningResources(ctx context.Context, operationID domain.OperationID,
	serverID domain.ServerID, intent domain.ProvisionServerIntent, spec domain.ProvisioningProfileSpec,
	networks []provisionNetworkAllocation, freshAfter time.Time) error {
	if _, err := tx.reserveHostResources(ctx, operationID, intent.ProviderID, intent.HostID,
		serverID, spec.Resources(), freshAfter); err != nil {
		return err
	}
	for index, attachment := range spec.Networks {
		nic, err := tx.ReserveServerNIC(ctx, operationID, serverID, attachment.NetworkID, uint8(index),
			attachment.Firewall, attachment.Rate)
		if err != nil {
			return err
		}
		if err := tx.reserveNICPlacement(ctx, operationID, nic.ID, attachment.NetworkID, intent.HostID, 1); err != nil {
			return err
		}
		if err := tx.reserveNICIPs(ctx, operationID, nic.ID, attachment, networks[index]); err != nil {
			return err
		}
	}
	return nil
}

func (tx *PlatformTx) requireProvisionCapabilities(ctx context.Context, host domain.Host) error {
	providerValue, err := tx.GetProvider(ctx, host.ProviderID)
	if err != nil {
		return err
	}
	if host.Lifecycle != domain.HostLifecycleEnrolled || !host.Enabled || host.Maintenance ||
		host.InstallationID == "" || providerValue.State != domain.ProviderStateActive {
		return fmt.Errorf("%w: provisioning Provider or Host is unavailable", ErrConflict)
	}
	if !host.Capabilities.Has(domain.CapabilityServerProvision) ||
		!providerValue.Capabilities.Has(domain.CapabilityServerProvision) {
		return fmt.Errorf("%w: provisioning requires %s", ErrConflict, domain.CapabilityServerProvision)
	}
	return nil
}

func nodeProfileForProvider(kind domain.ProviderKind) domain.NodeProfile {
	if kind == domain.ProviderKindPVE {
		return domain.NodeProfilePVE
	}
	if kind == domain.ProviderKindNativeQEMU {
		return domain.NodeProfileNativeQEMU
	}
	return ""
}

type provisionImageCopy struct {
	Guest            domain.GuestImageContract
	ID               string
	Format           string
	PVEGuestType     domain.PVEGuestType
	PVETemplateVMID  uint32
	PVESystemDisk    string
	NativeObjectPath string
}

func provisioningImageOnHost(ctx context.Context, reader sqlRowsQueryer, intent domain.ProvisionServerIntent,
	spec domain.ProvisioningProfileSpec) (provisionImageCopy, error) {
	copies, err := provisioningImagesOnHost(ctx, reader, intent, spec, []domain.ImageRevisionID{spec.ImageRevision})
	if err != nil {
		return provisionImageCopy{}, err
	}
	if len(copies) == 0 {
		return provisionImageCopy{}, fmt.Errorf("%w: Provider, Host, storage, or image source is unavailable", ErrConflict)
	}
	return copies[spec.ImageRevision], nil
}

func provisioningImagesOnHost(ctx context.Context, reader sqlRowsQueryer, intent domain.ProvisionServerIntent,
	spec domain.ProvisioningProfileSpec, revisions []domain.ImageRevisionID) (map[domain.ImageRevisionID]provisionImageCopy, error) {
	query := `SELECT revision.id, host.profile, revision.format, revision.contract_json, copy.id,
		copy.pve_guest_type, copy.pve_template_vmid, copy.pve_system_disk, copy.native_object_path,
		source.revision_id IS NOT NULL
		FROM providers provider
		JOIN hosts host ON host.provider_id = provider.id
		%s
		JOIN image_revisions revision ON revision.id = ANY(?::text[]) AND revision.retired_at IS NULL
		JOIN catalog_images image ON image.id = revision.image_id
		  AND image.lifecycle = 'active' AND image.enabled = TRUE
		LEFT JOIN image_revision_sources source ON source.revision_id = revision.id
		LEFT JOIN image_copies copy ON copy.revision_id = revision.id AND %s AND copy.state = 'ready'
		WHERE provider.id = ? AND provider.kind = ? AND provider.state = 'active'
		  AND host.id = ? AND host.lifecycle = 'enrolled' AND host.maintenance = FALSE
		  AND (CASE host.architecture WHEN 'amd64' THEN 'x86_64' WHEN 'arm64' THEN 'aarch64' ELSE host.architecture END)
		      = revision.contract_json -> 'guest' ->> 'architecture'
		  AND 'server.provision' = ANY(host.capabilities)
		  AND 'server.provision' = ANY(provider.capabilities)
		  AND (copy.backend_kind IN ('pve_template', 'native_base') OR copy.id IS NULL AND source.revision_id IS NOT NULL AND
		    'image.import' = ANY(host.capabilities) AND
		    'image.import' = ANY(provider.capabilities))
		  AND %s AND storage.lifecycle = 'active'`
	var storageJoin, copyJoin, hostScope string
	var storageID any
	switch spec.ProviderKind {
	case domain.ProviderKindPVE:
		storageJoin = `JOIN storage_pools storage ON storage.id = ? AND storage.provider_id = provider.id`
		copyJoin = `copy.storage_pool_id = storage.id`
		hostScope = `(storage.shared = TRUE OR storage.host_id = host.id)`
		storageID = spec.StoragePool
	case domain.ProviderKindNativeQEMU:
		storageJoin = `JOIN storage_locations storage ON storage.id = ? AND storage.provider_id = provider.id`
		copyJoin = `copy.storage_location_id = storage.id`
		hostScope = `storage.host_id = host.id AND storage.active`
		storageID = spec.StorageLocation
	default:
		return nil, fmt.Errorf("%w: Profile Provider is invalid", ErrInvalid)
	}
	rows, err := reader.QueryContext(ctx, fmt.Sprintf(query, storageJoin, copyJoin, hostScope),
		storageID, textArray(revisions), intent.ProviderID, spec.ProviderKind, intent.HostID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	copies := make(map[domain.ImageRevisionID]provisionImageCopy, len(revisions))
	for rows.Next() {
		copy, err := scanProvisioningImage(rows, &spec)
		if len(revisions) > 1 && imageUnavailable(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		copies[spec.ImageRevision] = copy
	}
	return copies, rows.Err()
}

func scanProvisioningImage(row scanner, spec *domain.ProvisioningProfileSpec) (provisionImageCopy, error) {
	var imageCopy provisionImageCopy
	var copyID, pveType, pveDisk, nativeObject sql.NullString
	var pveVMID sql.NullInt64
	var hostProfile domain.NodeProfile
	var rawGuest string
	var hasSource bool
	if err := row.Scan(&spec.ImageRevision, &hostProfile, &imageCopy.Format, &rawGuest, &copyID,
		&pveType, &pveVMID, &pveDisk, &nativeObject, &hasSource); err != nil {
		return provisionImageCopy{}, err
	}
	if err := validateProvisioningImage(spec.ProviderKind, imageCopy.Format); err != nil {
		return provisionImageCopy{}, err
	}
	guest, err := decodeProvisioningGuest(imageCopy.Format, rawGuest)
	if err != nil {
		return provisionImageCopy{}, err
	}
	imageCopy.Guest = guest
	if hostProfile.ProviderKind() != spec.ProviderKind {
		return provisionImageCopy{}, fmt.Errorf("%w: Host profile does not match Provisioning Profile", ErrConflict)
	}
	if copyID.Valid {
		imageCopy.ID = copyID.String
	}
	if pveType.Valid {
		imageCopy.PVEGuestType = domain.PVEGuestType(pveType.String)
		imageCopy.PVETemplateVMID = uint32(pveVMID.Int64)
		imageCopy.PVESystemDisk = pveDisk.String
	}
	if nativeObject.Valid {
		imageCopy.NativeObjectPath = nativeObject.String
	}
	if imageCopy.ID == "" {
		if !hasSource {
			return provisionImageCopy{}, fmt.Errorf("%w: ImageRevision source is unavailable", ErrConflict)
		}
		switch spec.Server.Kind {
		case domain.ServerKindPVEQEMU:
			imageCopy.PVEGuestType = domain.PVEGuestTypeQEMU
		case domain.ServerKindPVELXC:
			return provisionImageCopy{}, fmt.Errorf("%w: PVE LXC requires an existing template copy", ErrConflict)
		case domain.ServerKindNativeQEMU:
			imageCopy.NativeObjectPath = nativeCatalogObjectID(spec.ImageRevision, imageCopy.Format)
		}
	}
	if spec.Server.Kind == domain.ServerKindPVEQEMU && imageCopy.PVEGuestType != domain.PVEGuestTypeQEMU ||
		spec.Server.Kind == domain.ServerKindPVELXC && imageCopy.PVEGuestType != domain.PVEGuestTypeLXC ||
		spec.Server.Kind == domain.ServerKindNativeQEMU && imageCopy.NativeObjectPath == "" {
		return provisionImageCopy{}, fmt.Errorf("%w: image copy does not match Server kind", ErrConflict)
	}
	return imageCopy, nil
}

func requireServerNetwork(ctx context.Context, queryer sqlQueryer, providerID domain.ProviderID, hostID domain.HostID, networkID domain.NetworkID) error {
	var available bool
	if err := queryer.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT FROM server_networks network JOIN network_host_bindings binding ON binding.network_id = network.id
		WHERE network.id = ? AND network.provider_id = ? AND binding.host_id = ?
	)`, networkID, providerID, hostID).Scan(&available); err != nil {
		return err
	}
	if !available {
		return fmt.Errorf("%w: Network %s is unavailable on Host %d", ErrConflict, networkID, hostID)
	}
	return nil
}

func validateProvisioningImage(kind domain.ProviderKind, format string) error {
	switch kind {
	case domain.ProviderKindPVE:
		if format != "qcow2" && format != "raw" {
			return fmt.Errorf("%w: PVE provisioning requires a disk image revision", ErrConflict)
		}
	case domain.ProviderKindNativeQEMU:
		if format != "qcow2" && format != "raw" {
			return fmt.Errorf("%w: Native QEMU provisioning requires a disk image revision", ErrConflict)
		}
	default:
		return fmt.Errorf("%w: Provider kind is invalid", ErrInvalid)
	}
	return nil
}

func operationServerID(operation domain.Operation) (domain.ServerID, error) {
	var serverID domain.ServerID
	for _, resource := range operation.Resources {
		if resource.Kind != domain.ResourceKindServer {
			continue
		}
		if serverID != "" {
			return "", fmt.Errorf("Operation contains multiple Server resources")
		}
		serverID = domain.ServerID(resource.ID)
	}
	if serverID == "" {
		return "", fmt.Errorf("Operation contains no Server resource")
	}
	return serverID, nil
}
