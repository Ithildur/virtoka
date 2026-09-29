package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nativefilter"
	"github.com/Ithildur/virtoka/internal/nicpolicy"
	"github.com/Ithildur/virtoka/internal/nodeproto"
)

const nativeNormalizationPlanLifetime = 15 * time.Minute

type nativeNormalizationContent struct {
	Mode             domain.NativeNormalizationMode       `json:"mode"`
	Before           domain.NativeConfig                  `json:"before"`
	After            domain.NativeConfig                  `json:"after"`
	Changes          []domain.NativeNormalizationChange   `json:"changes"`
	Volumes          []domain.NativeNormalizationVolume   `json:"volumes,omitempty"`
	RequiredDowntime domain.NativeNormalizationDowntime   `json:"required_downtime"`
	Validation       domain.NativeNormalizationValidation `json:"validation"`
	MeterBoundary    bool                                 `json:"meter_boundary"`
	Rollback         domain.NativeNormalizationRollback   `json:"rollback"`
}

// CreateNativeNormalizationPlan persists the deterministic conversion set for
// one freshly verified Native Provider revision. It never changes the Server.
func (s *Platform) CreateNativeNormalizationPlan(ctx context.Context, serverID domain.ServerID,
	actorID, providerDigest string, selection domain.NativeNormalizationSelection) (domain.NativeNormalizationPlan, error) {
	var plan domain.NativeNormalizationPlan
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		plan, err = tx.createNativeNormalizationPlan(ctx, serverID, actorID, providerDigest, selection)
		return err
	})
	return plan, err
}

func (tx *PlatformTx) createNativeNormalizationPlan(ctx context.Context, serverID domain.ServerID,
	actorID, providerDigest string, selection domain.NativeNormalizationSelection) (domain.NativeNormalizationPlan, error) {
	if serverID == "" || actorID == "" || !validDigest(providerDigest) || selection.Validate() != nil {
		return domain.NativeNormalizationPlan{}, fmt.Errorf("%w: Native normalization identity is invalid", ErrInvalid)
	}
	binding, err := tx.CurrentBinding(ctx, serverID)
	if err != nil {
		return domain.NativeNormalizationPlan{}, err
	}
	if binding.Native == nil {
		return domain.NativeNormalizationPlan{}, fmt.Errorf("%w: Native Server is required", ErrConflict)
	}
	state, err := tx.nativeConfigState(ctx, serverID)
	if err != nil {
		return domain.NativeNormalizationPlan{}, err
	}
	if state.Pending != nil || state.Committed.BindingGeneration != binding.Generation ||
		state.CommittedProviderRev != providerDigest {
		return domain.NativeNormalizationPlan{}, fmt.Errorf("%w: Native configuration changed", ErrConflict)
	}
	host, err := tx.GetHost(ctx, binding.HostID)
	if err != nil {
		return domain.NativeNormalizationPlan{}, err
	}
	providerValue, err := tx.GetProvider(ctx, binding.ProviderID)
	if err != nil {
		return domain.NativeNormalizationPlan{}, err
	}
	if host.Profile != domain.NodeProfileNativeQEMU || host.Lifecycle != domain.HostLifecycleEnrolled ||
		host.Maintenance || providerValue.Kind != domain.ProviderKindNativeQEMU ||
		providerValue.State != domain.ProviderStateActive ||
		!host.Capabilities.Has(domain.CapabilityServerConfigure) ||
		!providerValue.Capabilities.Has(domain.CapabilityServerConfigure) {
		return domain.NativeNormalizationPlan{}, fmt.Errorf("%w: Native normalization is unavailable", ErrConflict)
	}
	hostDigest, err := nativeHostCapabilityDigest(ctx, tx.rw, host.ID)
	if err != nil {
		return domain.NativeNormalizationPlan{}, err
	}
	mode := selection.Mode
	if mode == "" {
		mode = domain.NativeNormalizationConvert
	}
	before := state.Committed.Config
	if mode == domain.NativeNormalizationConvert && !before.CanReplaceDefinition() {
		return domain.NativeNormalizationPlan{},
			fmt.Errorf("%w: Native configuration is not managed by Panel", ErrConflict)
	}
	after := before
	after.Disks = slices.Clone(before.Disks)
	after.NICs = slices.Clone(before.NICs)
	changes := make([]domain.NativeNormalizationChange, 0, len(before.Disks)+len(before.NICs)+1)
	requiredDowntime := domain.NativeNormalizationOnline
	meterBoundary := false
	if before.Console.Protocol == "vnc" && before.Console.Access == "provider_loopback" {
		after.Console.Access = "panel_proxy"
		changes = append(changes, domain.NativeNormalizationChange{
			Converter: domain.NativeNormalizeConsoleProxy, Subject: "console",
			Evidence: []domain.NativeNormalizationEvidence{
				{Kind: domain.NativeEvidenceConsoleLocal, Subject: "console", Digest: providerDigest},
				{Kind: domain.NativeEvidenceHostCapability, Subject: "host", Digest: hostDigest},
				{Kind: domain.NativeEvidenceProviderConfig, Subject: "server", Digest: providerDigest},
			},
		})
	}
	if selection.DiskPolicy != nil {
		policy := *selection.DiskPolicy
		for index, disk := range before.Disks {
			if disk.Role != "system" && disk.Role != "data" ||
				disk.Cache == selection.DiskPolicy.Cache && disk.IO == selection.DiskPolicy.IO &&
					disk.Discard == selection.DiskPolicy.Discard {
				continue
			}
			if disk.Management.Level == domain.NativeManagementPreservedOnly {
				return domain.NativeNormalizationPlan{}, fmt.Errorf("%w: Native disk %s cannot be normalized", ErrConflict, disk.VolumeID)
			}
			locationID, qualification, qualificationDigest, err := nativeNormalizationDiskStorage(ctx,
				tx.rw, serverID, binding, disk)
			if err != nil {
				return domain.NativeNormalizationPlan{}, err
			}
			if !qualification.SupportsDiskPolicy(*selection.DiskPolicy) {
				return domain.NativeNormalizationPlan{}, fmt.Errorf("%w: StorageLocation %s does not support the selected disk policy", ErrConflict, locationID)
			}
			after.Disks[index].Cache = selection.DiskPolicy.Cache
			after.Disks[index].IO = selection.DiskPolicy.IO
			after.Disks[index].Discard = selection.DiskPolicy.Discard
			changes = append(changes, domain.NativeNormalizationChange{
				Converter: domain.NativeNormalizeDiskPolicy, Subject: disk.VolumeID,
				DiskPolicy: &policy,
				Evidence: []domain.NativeNormalizationEvidence{
					{Kind: domain.NativeEvidenceHostCapability, Subject: "host", Digest: hostDigest},
					{Kind: domain.NativeEvidenceProviderConfig, Subject: "server", Digest: providerDigest},
					{Kind: domain.NativeEvidenceStorage, Subject: string(locationID), Digest: qualificationDigest},
				},
			})
			requiredDowntime = domain.NativeNormalizationCleanStop
		}
	}
	volumes := make([]domain.NativeNormalizationVolume, 0, len(before.Disks))
	additionalByLocation := make(map[domain.StorageLocationID]domain.Bytes)
	if selection.ImageFormat != "" {
		for index, disk := range before.Disks {
			if disk.Role != "system" && disk.Role != "data" || disk.Format == selection.ImageFormat {
				continue
			}
			volume, qualificationDigest, err := nativeNormalizationVolumeCurrent(ctx, tx.rw,
				serverID, binding, disk, selection.ImageFormat)
			if err != nil {
				return domain.NativeNormalizationPlan{}, err
			}
			next := additionalByLocation[volume.LocationID]
			if uint64(volume.VirtualBytes) > ^uint64(0)-uint64(next) {
				return domain.NativeNormalizationPlan{}, fmt.Errorf("%w: Native normalization capacity overflows", ErrConflict)
			}
			additionalByLocation[volume.LocationID] = next + volume.VirtualBytes
			after.Disks[index].Format = selection.ImageFormat
			changes = append(changes, domain.NativeNormalizationChange{
				Converter: domain.NativeNormalizeImageFormat, Subject: disk.VolumeID,
				ImageFormat: selection.ImageFormat,
				Evidence: []domain.NativeNormalizationEvidence{
					{Kind: domain.NativeEvidenceHostCapability, Subject: "host", Digest: hostDigest},
					{Kind: domain.NativeEvidenceProviderConfig, Subject: "server", Digest: providerDigest},
					{Kind: domain.NativeEvidenceStorage, Subject: string(volume.LocationID), Digest: qualificationDigest},
					{Kind: domain.NativeEvidenceVolume, Subject: disk.VolumeID, Digest: volume.ManifestDigest},
				},
			})
			volumes = append(volumes, volume)
			requiredDowntime = domain.NativeNormalizationCleanStop
		}
	}
	for locationID, additional := range additionalByLocation {
		if err := tx.requireStorageCapacity(ctx,
			domain.StorageRef{LocationID: locationID}, additional); err != nil {
			return domain.NativeNormalizationPlan{}, err
		}
	}
	slices.SortFunc(volumes, func(left, right domain.NativeNormalizationVolume) int {
		return strings.Compare(left.VolumeID, right.VolumeID)
	})
	for index, nic := range before.NICs {
		if nic.FilterDigest == "" {
			continue
		}
		var raw, evidenceDigest, filterDigest, bindingState string
		err := tx.rw.QueryRowContext(ctx, `SELECT policy_json, evidence_digest,
			filter_ref_digest, binding_state FROM native_nic_security_policies
			WHERE nic_id = ? AND server_id = ?`, nic.NICID, serverID).
			Scan(&raw, &evidenceDigest, &filterDigest, &bindingState)
		if errorsIsNoRows(err) {
			continue
		}
		if err != nil {
			return domain.NativeNormalizationPlan{}, err
		}
		var security domain.NICSecurityPolicy
		probe := domain.NICPolicyInput{NICID: nic.NICID, Generation: binding.Generation,
			Target: nic.Target, MAC: nic.MAC, Security: security,
			Layers: []domain.NICPolicyLayer{{Kind: domain.NICPolicyPlatform, Revision: "normalization/v1"}}}
		if json.Unmarshal([]byte(raw), &security) != nil {
			return domain.NativeNormalizationPlan{}, fmt.Errorf("stored Native NIC security policy is invalid")
		}
		probe.Security, probe.IPv4, probe.IPv6 = security,
			slices.Clone(security.IPv4Prefixes), slices.Clone(security.IPv6Prefixes)
		if bindingState != "libvirt" || filterDigest != nic.FilterDigest ||
			evidenceDigest != security.EvidenceDigest || security.Profile != domain.NICSecurityVirtFusionV1 {
			return domain.NativeNormalizationPlan{}, fmt.Errorf("%w: Native NIC security policy changed", ErrConflict)
		}
		if _, err := nicpolicy.CanonicalInput(probe); err != nil {
			return domain.NativeNormalizationPlan{}, fmt.Errorf("stored Native NIC security policy is invalid: %w", err)
		}
		after.NICs[index].FilterDigest = ""
		after.NICs[index].Management = domain.NativeManagement{Level: domain.NativeManagementCanonical}
		if !slices.ContainsFunc(after.NICs, func(candidate domain.NativeNICAttachment) bool {
			return candidate.FilterDigest != ""
		}) {
			after.Security.Isolation = "svirt_required"
			after.Security.NICPolicy = "effective_nic_policy"
		}
		changes = append(changes, domain.NativeNormalizationChange{
			Converter: domain.NativeNormalizeNICSecurity, Subject: string(nic.NICID),
			Evidence: []domain.NativeNormalizationEvidence{
				{Kind: domain.NativeEvidenceHostCapability, Subject: "host", Digest: hostDigest},
				{Kind: domain.NativeEvidenceNICSecurity, Subject: string(nic.NICID), Digest: evidenceDigest},
				{Kind: domain.NativeEvidenceProviderConfig, Subject: "server", Digest: providerDigest},
			},
		})
	}
	for index, nic := range before.NICs {
		if !nic.CanNormalizeStableTarget(mode) {
			continue
		}
		after.NICs[index].Target = domain.NativeNICTarget(nic.NICID)
		after.NICs[index].VirtFusionPolicyDigest = ""
		after.NICs[index].Management = domain.NativeManagement{Level: domain.NativeManagementCanonical}
		changes = append(changes, domain.NativeNormalizationChange{
			Converter: domain.NativeNormalizeStableNICTarget, Subject: string(nic.NICID),
			Evidence: []domain.NativeNormalizationEvidence{
				{Kind: domain.NativeEvidenceDynamicTarget, Subject: string(nic.NICID), Digest: providerDigest},
				{Kind: domain.NativeEvidenceHostCapability, Subject: "host", Digest: hostDigest},
				{Kind: domain.NativeEvidenceProviderConfig, Subject: "server", Digest: providerDigest},
			},
		})
		requiredDowntime = domain.NativeNormalizationCleanStop
		meterBoundary = true
	}
	if mode == domain.NativeNormalizationTakeover {
		if before.CanReplaceDefinition() {
			return domain.NativeNormalizationPlan{}, fmt.Errorf("%w: Native configuration is already managed by Panel", ErrConflict)
		}
		canonical, err := after.WithPlatformAuthority(before)
		if err != nil {
			return domain.NativeNormalizationPlan{}, fmt.Errorf("%w: %v", ErrConflict, err)
		}
		after = canonical
		changes = append(changes, domain.NativeNormalizationChange{
			Converter: domain.NativeTakeoverConfiguration, Subject: "server",
			Evidence: []domain.NativeNormalizationEvidence{
				{Kind: domain.NativeEvidenceHostCapability, Subject: "host", Digest: hostDigest},
				{Kind: domain.NativeEvidenceProviderConfig, Subject: "server", Digest: providerDigest},
			},
		})
		requiredDowntime = domain.NativeNormalizationCleanStop
	}
	if len(changes) == 0 {
		return domain.NativeNormalizationPlan{}, ErrNotFound
	}
	artifactDigest := ""
	if before.Unknown != nil {
		artifactDigest = before.Unknown.ArtifactSetDigest
		var exists bool
		if err := tx.rw.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM native_provider_artifacts
			WHERE server_id = ? AND binding_generation = ? AND artifact_set_digest = ?)`, serverID,
			binding.Generation, artifactDigest).Scan(&exists); err != nil {
			return domain.NativeNormalizationPlan{}, err
		}
		if !exists {
			return domain.NativeNormalizationPlan{}, fmt.Errorf("%w: protected Native Provider artifact is unavailable", ErrConflict)
		}
	}
	if artifactDigest == "" && slices.ContainsFunc(changes, func(change domain.NativeNormalizationChange) bool {
		return change.Converter == domain.NativeNormalizeNICSecurity
	}) {
		if err := tx.rw.QueryRowContext(ctx, `SELECT artifact_set_digest
			FROM native_provider_artifacts WHERE server_id = ? AND binding_generation = ?
			  AND configuration_digest = ? AND kind = 'domain'
			ORDER BY created_at DESC LIMIT 1`, serverID, binding.Generation, providerDigest).
			Scan(&artifactDigest); err != nil {
			if errorsIsNoRows(err) {
				return domain.NativeNormalizationPlan{}, fmt.Errorf("%w: protected Native filter artifact is unavailable", ErrConflict)
			}
			return domain.NativeNormalizationPlan{}, err
		}
	}
	plan := domain.NativeNormalizationPlan{
		ServerID: serverID, HostID: binding.HostID, BindingGeneration: binding.Generation,
		BaseRevisionID: state.Committed.ID, BaseConfigDigest: state.Committed.Digest,
		BaseProviderDigest: providerDigest, HostCapabilityDigest: hostDigest,
		Mode: mode, Before: before, After: after, Changes: changes, Volumes: volumes,
		RequiredDowntime: requiredDowntime,
		Validation:       domain.NativeNormalizationProviderReadback,
		MeterBoundary:    meterBoundary,
		Rollback: domain.NativeNormalizationRollback{ConfigRevisionID: state.Committed.ID,
			ConfigDigest: state.Committed.Digest, ProviderDigest: providerDigest,
			ArtifactSetDigest: artifactDigest},
		State: domain.NativeNormalizationPrepared, CreatedAt: tx.now,
		ExpiresAt: tx.now.Add(nativeNormalizationPlanLifetime), CreatedBy: actorID,
	}
	if len(volumes) != 0 {
		plan.Validation = domain.NativeNormalizationVolumeDigest
	}
	plan.Digest, err = plan.PlanDigest()
	if err != nil {
		return domain.NativeNormalizationPlan{}, err
	}
	return tx.persistNativeNormalizationPlan(ctx, plan)
}

func (tx *PlatformTx) persistNativeNormalizationPlan(ctx context.Context,
	plan domain.NativeNormalizationPlan) (domain.NativeNormalizationPlan, error) {
	var currentID domain.NativeNormalizationPlanID
	var currentDigest string
	var currentExpires time.Time
	err := tx.rw.QueryRowContext(ctx, `SELECT id, plan_digest, expires_at
		FROM native_normalization_plans WHERE server_id = ? AND state = 'prepared'`, plan.ServerID).
		Scan(&currentID, &currentDigest, &currentExpires)
	if err == nil {
		expires, parseErr := readTime(currentExpires)
		if parseErr == nil && expires.After(tx.now) && currentDigest == plan.Digest {
			return getNativeNormalizationPlan(ctx, tx.rw, currentID)
		}
		if _, updateErr := tx.rw.ExecContext(ctx, `UPDATE native_normalization_plans
			SET state = 'expired', updated_at = ? WHERE id = ? AND state = 'prepared'`,
			databaseTime(tx.now), currentID); updateErr != nil {
			return domain.NativeNormalizationPlan{}, dbError(updateErr)
		}
	} else if !errorsIsNoRows(err) {
		return domain.NativeNormalizationPlan{}, err
	}
	id, err := newID("normalization")
	if err != nil {
		return domain.NativeNormalizationPlan{}, err
	}
	plan.ID = domain.NativeNormalizationPlanID(id)
	content, err := json.Marshal(nativeNormalizationContent{Mode: plan.Mode,
		Before: plan.Before, After: plan.After,
		Changes: plan.Changes, Volumes: plan.Volumes, RequiredDowntime: plan.RequiredDowntime, Validation: plan.Validation,
		MeterBoundary: plan.MeterBoundary, Rollback: plan.Rollback})
	if err != nil || len(content) > 2<<20 {
		return domain.NativeNormalizationPlan{}, fmt.Errorf("%w: Native normalization plan is oversized", ErrInvalid)
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO native_normalization_plans (
		id, server_id, host_id, binding_generation, base_revision_id, base_config_digest,
		base_provider_digest, host_capability_digest, content_json, plan_digest, state,
		created_at, expires_at, created_by, updated_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'prepared', ?, ?, ?, ?)`, plan.ID,
		plan.ServerID, plan.HostID, plan.BindingGeneration, plan.BaseRevisionID, plan.BaseConfigDigest,
		plan.BaseProviderDigest, plan.HostCapabilityDigest, string(content), plan.Digest,
		databaseTime(plan.CreatedAt), databaseTime(plan.ExpiresAt), plan.CreatedBy, databaseTime(tx.now)); err != nil {
		return domain.NativeNormalizationPlan{}, dbError(err)
	}
	for _, volume := range plan.Volumes {
		if _, err := tx.rw.ExecContext(ctx, `INSERT INTO native_normalization_volumes (
			plan_id, volume_id, location_id, source_object_path, source_format,
			target_object_path, target_format, virtual_bytes, manifest_digest
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, plan.ID, volume.VolumeID, volume.LocationID,
			volume.SourceObjectPath, volume.SourceFormat, volume.TargetObjectPath, volume.TargetFormat,
			dbBytes(volume.VirtualBytes), volume.ManifestDigest); err != nil {
			return domain.NativeNormalizationPlan{}, dbError(err)
		}
	}
	return getNativeNormalizationPlan(ctx, tx.rw, plan.ID)
}

// GetNativeNormalizationPlan reads one immutable proposal and its submission
// link. Execution state remains on the linked Operation.
func (s *Platform) GetNativeNormalizationPlan(ctx context.Context,
	id domain.NativeNormalizationPlanID) (domain.NativeNormalizationPlan, error) {
	return getNativeNormalizationPlan(ctx, s.db, id)
}

func getNativeNormalizationPlan(ctx context.Context, queryer sqlQueryer,
	id domain.NativeNormalizationPlanID) (domain.NativeNormalizationPlan, error) {
	if id == "" {
		return domain.NativeNormalizationPlan{}, fmt.Errorf("%w: Native normalization plan ID is required", ErrInvalid)
	}
	var plan domain.NativeNormalizationPlan
	var contentRaw string
	var createdAt, expiresAt time.Time
	var operationID sql.NullString
	if err := queryer.QueryRowContext(ctx, `SELECT id, server_id, host_id, binding_generation,
		base_revision_id, base_config_digest, base_provider_digest, host_capability_digest,
		content_json, plan_digest, state, operation_id, created_at, expires_at, created_by
		FROM native_normalization_plans WHERE id = ?`, id).Scan(&plan.ID, &plan.ServerID,
		&plan.HostID, &plan.BindingGeneration, &plan.BaseRevisionID, &plan.BaseConfigDigest,
		&plan.BaseProviderDigest, &plan.HostCapabilityDigest, &contentRaw, &plan.Digest,
		&plan.State, &operationID, &createdAt, &expiresAt, &plan.CreatedBy); err != nil {
		if errorsIsNoRows(err) {
			return domain.NativeNormalizationPlan{}, ErrNotFound
		}
		return domain.NativeNormalizationPlan{}, err
	}
	var content nativeNormalizationContent
	if json.Unmarshal([]byte(contentRaw), &content) != nil {
		return domain.NativeNormalizationPlan{}, fmt.Errorf("stored Native normalization content is invalid")
	}
	plan.Mode = content.Mode
	plan.Before, plan.After, plan.Changes, plan.Volumes = content.Before, content.After, content.Changes, content.Volumes
	plan.RequiredDowntime, plan.Validation = content.RequiredDowntime, content.Validation
	plan.MeterBoundary, plan.Rollback = content.MeterBoundary, content.Rollback
	if operationID.Valid {
		plan.OperationID = domain.OperationID(operationID.String)
	}
	var err error
	plan.CreatedAt, err = readTime(createdAt)
	if err == nil {
		plan.ExpiresAt, err = readTime(expiresAt)
	}
	if err != nil || plan.Validate() != nil {
		return domain.NativeNormalizationPlan{}, fmt.Errorf("stored Native normalization plan is invalid")
	}
	if err := requireNativeNormalizationVolumeRows(ctx, queryer, plan); err != nil {
		return domain.NativeNormalizationPlan{}, err
	}
	return plan, nil
}

type NativeNormalizationSubmit struct {
	PlanID      domain.NativeNormalizationPlanID
	PlanDigest  string
	Actor       domain.PrincipalRef
	Idempotency domain.OperationIdempotency
	RequestID   string
}

// SubmitNativeNormalization confirms one exact plan and creates its durable
// operation. There is no force or stale-plan override.
func (s *Platform) SubmitNativeNormalization(ctx context.Context,
	input NativeNormalizationSubmit) (domain.Operation, bool, error) {
	var operation domain.Operation
	var reused bool
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		operation, reused, err = tx.submitNativeNormalization(ctx, input)
		return err
	})
	return operation, reused, err
}

func (tx *PlatformTx) submitNativeNormalization(ctx context.Context,
	input NativeNormalizationSubmit) (domain.Operation, bool, error) {
	if input.PlanID == "" || !validDigest(input.PlanDigest) || validateOperationActor(input.Actor) != nil ||
		input.RequestID == "" || input.Idempotency.Method == "" ||
		input.Idempotency.ResourceScope == "" || !input.Idempotency.ExpiresAt.After(tx.now) {
		return domain.Operation{}, false, fmt.Errorf("%w: Native normalization submission is invalid", ErrInvalid)
	}
	intent := domain.NativeNormalizationIntent{PlanID: input.PlanID, PlanDigest: input.PlanDigest}
	raw, err := json.Marshal(intent)
	if err != nil {
		return domain.Operation{}, false, err
	}
	canonical, inputDigest, err := canonicalOperationInput(raw)
	if err != nil {
		return domain.Operation{}, false, err
	}
	plan, err := getNativeNormalizationPlan(ctx, tx.rw, input.PlanID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if plan.Digest != input.PlanDigest {
		return domain.Operation{}, false, fmt.Errorf("%w: Native normalization plan digest changed", ErrConflict)
	}
	if existingID, existingDigest, found, err := tx.idempotentOperation(ctx, input.Actor.ID,
		input.Idempotency); err != nil {
		return domain.Operation{}, false, err
	} else if found {
		if existingDigest != inputDigest || plan.OperationID != existingID {
			return domain.Operation{}, false, fmt.Errorf("%w: idempotency key was used by another request", ErrConflict)
		}
		existing, err := tx.GetOperation(ctx, existingID)
		return existing, true, err
	}
	if plan.State != domain.NativeNormalizationPrepared || !plan.ExpiresAt.After(tx.now) {
		return domain.Operation{}, false, fmt.Errorf("%w: Native normalization plan is no longer current", ErrConflict)
	}
	current, err := tx.GetServer(ctx, plan.ServerID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if current.Lifecycle != domain.ServerLifecycleActive ||
		current.AdministrativeState != domain.AdministrativeStateEnabled || current.Suspended {
		return domain.Operation{}, false, fmt.Errorf("%w: Server cannot accept normalization", ErrConflict)
	}
	if err := tx.requireNativeNormalizationCurrent(ctx, plan); err != nil {
		return domain.Operation{}, false, err
	}
	binding, err := tx.CurrentBinding(ctx, plan.ServerID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	server := domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(plan.ServerID)}
	operation, reused, err := tx.CreateOperation(ctx, domain.OperationCreate{
		Type: domain.OperationTypeServerNormalize, Actor: input.Actor, Input: canonical,
		BindingGeneration: plan.BindingGeneration,
		Resources: []domain.ResourceRef{server,
			{Kind: domain.ResourceKindProvider, ID: string(binding.ProviderID)},
			{Kind: domain.ResourceKindHost, ID: fmt.Sprint(plan.HostID)}},
		Locks:               []domain.OperationLock{{Resource: server, Generation: plan.BindingGeneration}},
		CancellationAllowed: false, RetryAllowed: false, Idempotency: input.Idempotency,
		RequestID: input.RequestID,
	})
	if err != nil || reused {
		return operation, reused, err
	}
	result, err := tx.rw.ExecContext(ctx, `UPDATE native_normalization_plans
		SET state = 'submitted', operation_id = ?, updated_at = ?
		WHERE id = ? AND state = 'prepared' AND operation_id IS NULL AND expires_at > ?`,
		operation.ID, databaseTime(tx.now), plan.ID, databaseTime(tx.now))
	if err != nil {
		return domain.Operation{}, false, dbError(err)
	}
	if err := requireChanged(result); err != nil {
		return domain.Operation{}, false, fmt.Errorf("%w: Native normalization plan changed", ErrConflict)
	}
	return operation, false, nil
}

func (tx *PlatformTx) requireNativeNormalizationCurrent(ctx context.Context,
	plan domain.NativeNormalizationPlan) error {
	binding, err := tx.CurrentBinding(ctx, plan.ServerID)
	if err != nil {
		return err
	}
	state, err := tx.nativeConfigState(ctx, plan.ServerID)
	if err != nil {
		return err
	}
	hostDigest, err := nativeHostCapabilityDigest(ctx, tx.rw, plan.HostID)
	if err != nil {
		return err
	}
	if binding.Native == nil || binding.HostID != plan.HostID || binding.Generation != plan.BindingGeneration ||
		state.Committed.ID != plan.BaseRevisionID || state.Committed.Digest != plan.BaseConfigDigest ||
		state.CommittedProviderRev != plan.BaseProviderDigest || state.Pending != nil ||
		hostDigest != plan.HostCapabilityDigest {
		return fmt.Errorf("%w: Native normalization facts changed", ErrConflict)
	}
	for _, change := range plan.Changes {
		if change.Converter != domain.NativeNormalizeNICSecurity {
			continue
		}
		nicIndex := slices.IndexFunc(plan.Before.NICs, func(nic domain.NativeNICAttachment) bool {
			return string(nic.NICID) == change.Subject
		})
		evidenceIndex := slices.IndexFunc(change.Evidence, func(evidence domain.NativeNormalizationEvidence) bool {
			return evidence.Kind == domain.NativeEvidenceNICSecurity
		})
		if nicIndex < 0 || evidenceIndex < 0 {
			return fmt.Errorf("%w: Native NIC security evidence is invalid", ErrConflict)
		}
		var evidenceDigest, filterDigest, bindingState string
		if err := tx.rw.QueryRowContext(ctx, `SELECT evidence_digest, filter_ref_digest, binding_state
			FROM native_nic_security_policies WHERE nic_id = ? AND server_id = ?`,
			change.Subject, plan.ServerID).Scan(&evidenceDigest, &filterDigest, &bindingState); err != nil {
			if errorsIsNoRows(err) {
				return fmt.Errorf("%w: Native NIC security policy changed", ErrConflict)
			}
			return err
		}
		if bindingState != "libvirt" || filterDigest != plan.Before.NICs[nicIndex].FilterDigest ||
			evidenceDigest != change.Evidence[evidenceIndex].Digest {
			return fmt.Errorf("%w: Native NIC security policy changed", ErrConflict)
		}
	}
	return requireNativeNormalizationStorageCurrent(ctx, tx.rw, binding, plan)
}

func nativeNormalizationDiskStorage(ctx context.Context, queryer sqlQueryer, serverID domain.ServerID,
	binding domain.ServerBinding, disk domain.NativeDiskAttachment) (domain.StorageLocationID,
	domain.StorageQualification, string, error) {
	var locationID domain.StorageLocationID
	var raw string
	if err := queryer.QueryRowContext(ctx, `SELECT volume.storage_location_id, location.qualification_json
		FROM volumes volume
		JOIN storage_locations location ON location.id = volume.storage_location_id
		WHERE volume.id = ? AND volume.server_id = ? AND volume.binding_generation = ?
		  AND volume.role = ? AND volume.device_index = ? AND volume.lifecycle = 'active'
		  AND location.provider_id = ? AND location.host_id = ? AND location.active = TRUE
		  AND location.lifecycle = 'active'`, disk.VolumeID, serverID, binding.Generation,
		disk.Role, disk.DeviceIndex, binding.ProviderID, binding.HostID).Scan(&locationID, &raw); err != nil {
		if errorsIsNoRows(err) {
			return "", domain.StorageQualification{}, "",
				fmt.Errorf("%w: current Native disk storage is unavailable", ErrConflict)
		}
		return "", domain.StorageQualification{}, "", err
	}
	var qualification domain.StorageQualification
	if json.Unmarshal([]byte(raw), &qualification) != nil || qualification.Validate() != nil {
		return "", domain.StorageQualification{}, "", fmt.Errorf("stored StorageLocation qualification is invalid")
	}
	digest, err := nativeStorageQualificationDigest(qualification)
	if err != nil {
		return "", domain.StorageQualification{}, "", err
	}
	return locationID, qualification, digest, nil
}

func nativeNormalizationVolumeCurrent(ctx context.Context, queryer sqlQueryer, serverID domain.ServerID,
	binding domain.ServerBinding, disk domain.NativeDiskAttachment, targetFormat string) (
	domain.NativeNormalizationVolume, string, error) {
	var locationID domain.StorageLocationID
	var objectPath, format, marker, backingState, backingRaw, bitmapsRaw, qualificationRaw string
	var sizeRaw databaseBytes
	err := queryer.QueryRowContext(ctx, `SELECT volume.storage_location_id, volume.object_path,
		volume.format, volume.ownership_marker, volume.size_bytes, volume.backing_state,
		volume.backing_chain_json, volume.bitmaps_json, location.qualification_json
		FROM volumes volume
		JOIN storage_locations location ON location.id = volume.storage_location_id
		WHERE volume.id = ? AND volume.server_id = ? AND volume.binding_generation = ?
		  AND volume.role = ? AND volume.device_index = ? AND volume.lifecycle = 'active'
		  AND volume.source_kind = 'file' AND location.provider_id = ? AND location.host_id = ?
		  AND location.active = TRUE AND location.lifecycle = 'active'`, disk.VolumeID, serverID,
		binding.Generation, disk.Role, disk.DeviceIndex, binding.ProviderID, binding.HostID).Scan(
		&locationID, &objectPath, &format, &marker, &sizeRaw, &backingState,
		&backingRaw, &bitmapsRaw, &qualificationRaw)
	if err != nil {
		if errorsIsNoRows(err) {
			return domain.NativeNormalizationVolume{}, "",
				fmt.Errorf("%w: current Native Volume is unavailable", ErrConflict)
		}
		return domain.NativeNormalizationVolume{}, "", err
	}
	size, err := readDBBytes(sizeRaw)
	var backing []domain.VolumeBacking
	var bitmaps []domain.VolumeBitmap
	if err != nil || format != disk.Format || targetFormat == format ||
		(targetFormat != "qcow2" && targetFormat != "raw") ||
		backingState != string(domain.VolumeBackingNone) ||
		json.Unmarshal([]byte(backingRaw), &backing) != nil || len(backing) != 0 ||
		json.Unmarshal([]byte(bitmapsRaw), &bitmaps) != nil || len(bitmaps) != 0 {
		return domain.NativeNormalizationVolume{}, "",
			fmt.Errorf("%w: Native Volume has format dependencies", ErrConflict)
	}
	var qualification domain.StorageQualification
	if json.Unmarshal([]byte(qualificationRaw), &qualification) != nil || qualification.Validate() != nil {
		return domain.NativeNormalizationVolume{}, "", fmt.Errorf("stored StorageLocation qualification is invalid")
	}
	qualificationDigest, err := nativeStorageQualificationDigest(qualification)
	if err != nil {
		return domain.NativeNormalizationVolume{}, "", err
	}
	targetObject := disk.VolumeID + "." + marker + "." + targetFormat
	var occupied int
	if err := queryer.QueryRowContext(ctx, `SELECT COUNT(*) FROM volumes
		WHERE storage_location_id = ? AND object_path = ? AND id <> ? AND lifecycle <> 'deleted'`,
		locationID, targetObject, disk.VolumeID).Scan(&occupied); err != nil {
		return domain.NativeNormalizationVolume{}, "", err
	}
	if occupied != 0 {
		return domain.NativeNormalizationVolume{}, "",
			fmt.Errorf("%w: Native normalization target object is already owned", ErrConflict)
	}
	volume := domain.NativeNormalizationVolume{VolumeID: disk.VolumeID, LocationID: locationID,
		SourceObjectPath: objectPath, SourceFormat: format, TargetObjectPath: targetObject,
		TargetFormat: targetFormat, VirtualBytes: size}
	volume.ManifestDigest, err = volume.Digest()
	if err != nil || volume.Validate() != nil {
		return domain.NativeNormalizationVolume{}, "",
			fmt.Errorf("%w: Native normalization Volume manifest is invalid", ErrConflict)
	}
	return volume, qualificationDigest, nil
}

func requireNativeNormalizationVolumeRows(ctx context.Context, queryer sqlQueryer,
	plan domain.NativeNormalizationPlan) error {
	var count int
	if err := queryer.QueryRowContext(ctx, `SELECT COUNT(*) FROM native_normalization_volumes
		WHERE plan_id = ?`, plan.ID).Scan(&count); err != nil {
		return err
	}
	if count != len(plan.Volumes) {
		return fmt.Errorf("stored Native normalization Volume rows differ")
	}
	for _, expected := range plan.Volumes {
		var actual domain.NativeNormalizationVolume
		var sizeRaw databaseBytes
		if err := queryer.QueryRowContext(ctx, `SELECT volume_id, location_id, source_object_path,
			source_format, target_object_path, target_format, virtual_bytes, manifest_digest
			FROM native_normalization_volumes WHERE plan_id = ? AND volume_id = ?`,
			plan.ID, expected.VolumeID).Scan(&actual.VolumeID, &actual.LocationID,
			&actual.SourceObjectPath, &actual.SourceFormat, &actual.TargetObjectPath,
			&actual.TargetFormat, &sizeRaw, &actual.ManifestDigest); err != nil {
			return fmt.Errorf("read Native normalization Volume row: %w", err)
		}
		var err error
		actual.VirtualBytes, err = readDBBytes(sizeRaw)
		if err != nil || actual != expected {
			return fmt.Errorf("stored Native normalization Volume row differs")
		}
	}
	return nil
}

func nativeStorageQualificationDigest(qualification domain.StorageQualification) (string, error) {
	if qualification.Validate() != nil {
		return "", fmt.Errorf("StorageLocation qualification is invalid")
	}
	raw, err := json.Marshal(qualification)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

func requireNativeNormalizationStorageCurrent(ctx context.Context, queryer sqlQueryer,
	binding domain.ServerBinding, plan domain.NativeNormalizationPlan) error {
	for _, change := range plan.Changes {
		if change.Converter != domain.NativeNormalizeDiskPolicy &&
			change.Converter != domain.NativeNormalizeImageFormat {
			continue
		}
		beforeIndex := slices.IndexFunc(plan.Before.Disks, func(disk domain.NativeDiskAttachment) bool {
			return disk.VolumeID == change.Subject
		})
		storageIndex := slices.IndexFunc(change.Evidence, func(evidence domain.NativeNormalizationEvidence) bool {
			return evidence.Kind == domain.NativeEvidenceStorage
		})
		if beforeIndex < 0 || storageIndex < 0 {
			return fmt.Errorf("%w: Native normalization storage evidence is invalid", ErrConflict)
		}
		evidence := change.Evidence[storageIndex]
		if change.Converter == domain.NativeNormalizeDiskPolicy {
			locationID, qualification, digest, err := nativeNormalizationDiskStorage(ctx, queryer,
				plan.ServerID, binding, plan.Before.Disks[beforeIndex])
			if err != nil {
				return err
			}
			if change.DiskPolicy == nil || string(locationID) != evidence.Subject || digest != evidence.Digest ||
				!qualification.SupportsDiskPolicy(*change.DiskPolicy) {
				return fmt.Errorf("%w: Native normalization storage facts changed", ErrConflict)
			}
			continue
		}
		volumeIndex := slices.IndexFunc(plan.Volumes, func(volume domain.NativeNormalizationVolume) bool {
			return volume.VolumeID == change.Subject
		})
		volumeEvidence := slices.IndexFunc(change.Evidence, func(evidence domain.NativeNormalizationEvidence) bool {
			return evidence.Kind == domain.NativeEvidenceVolume
		})
		if volumeIndex < 0 || volumeEvidence < 0 {
			return fmt.Errorf("%w: Native normalization Volume evidence is invalid", ErrConflict)
		}
		current, qualificationDigest, err := nativeNormalizationVolumeCurrent(ctx, queryer,
			plan.ServerID, binding, plan.Before.Disks[beforeIndex], change.ImageFormat)
		if err != nil {
			return err
		}
		if current != plan.Volumes[volumeIndex] || evidence.Subject != string(current.LocationID) ||
			evidence.Digest != qualificationDigest ||
			change.Evidence[volumeEvidence].Subject != current.VolumeID ||
			change.Evidence[volumeEvidence].Digest != current.ManifestDigest {
			return fmt.Errorf("%w: Native normalization Volume facts changed", ErrConflict)
		}
	}
	return nil
}

func nativeHostCapabilityDigest(ctx context.Context, queryer sqlQueryer,
	hostID domain.HostID) (string, error) {
	var capabilities domain.CapabilitySet
	var releaseDigest, libvirtVersion, qemuVersion, securityDriver string
	var qemuUser string
	var qemuUserVerified, privilegedQEMU bool
	if err := queryer.QueryRowContext(ctx, `SELECT host.capabilities,
		host.release_digest, fact.libvirt_version, fact.qemu_version,
		fact.security_driver, fact.qemu_user, fact.qemu_user_verified, fact.privileged_qemu
		FROM hosts host JOIN native_host_facts fact ON fact.host_id = host.id
		WHERE host.id = ? AND host.profile = 'native_qemu' AND host.lifecycle = 'enrolled'
		  AND host.maintenance = FALSE`, hostID).Scan(scanTextArray(&capabilities), &releaseDigest,
		&libvirtVersion, &qemuVersion, &securityDriver, &qemuUser, &qemuUserVerified,
		&privilegedQEMU); err != nil {
		if errorsIsNoRows(err) {
			return "", fmt.Errorf("%w: Native Host capability facts are unavailable", ErrConflict)
		}
		return "", err
	}
	if capabilities.Validate() != nil {
		return "", fmt.Errorf("stored Native Host capabilities are invalid")
	}
	raw, err := json.Marshal(struct {
		Capabilities   domain.CapabilitySet `json:"capabilities"`
		ReleaseDigest  string               `json:"release_digest"`
		LibvirtVersion string               `json:"libvirt_version"`
		QEMUVersion    string               `json:"qemu_version"`
		SecurityDriver string               `json:"security_driver"`
		QEMUUser       string               `json:"qemu_user"`
		QEMUVerified   bool                 `json:"qemu_user_verified"`
		PrivilegedQEMU bool                 `json:"privileged_qemu"`
	}{capabilities, releaseDigest, libvirtVersion, qemuVersion,
		securityDriver, qemuUser, qemuUserVerified, privilegedQEMU})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(digest[:]), nil
}

// PrepareNativeNormalizationDispatch derives the Node request exclusively
// from the persisted plan and current Binding.
func (s *Platform) PrepareNativeNormalizationDispatch(ctx context.Context,
	operationID domain.OperationID) (OperationDispatch, error) {
	var dispatch OperationDispatch
	err := s.Write(ctx, func(tx *PlatformTx) error {
		var err error
		dispatch, err = tx.prepareNativeNormalizationDispatch(ctx, operationID)
		return err
	})
	return dispatch, err
}

func (tx *PlatformTx) prepareNativeNormalizationDispatch(ctx context.Context,
	operationID domain.OperationID) (OperationDispatch, error) {
	if dispatch, err := getOperationDispatch(ctx, tx.rw, operationID); err == nil {
		return dispatch, nil
	} else if !errors.Is(err, ErrNotFound) {
		return OperationDispatch{}, err
	}
	operation, err := tx.GetOperation(ctx, operationID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if operation.Type != domain.OperationTypeServerNormalize || operation.State != domain.OperationStateQueued {
		return OperationDispatch{}, fmt.Errorf("%w: queued Native normalization Operation is required", ErrConflict)
	}
	plan, err := nativeNormalizationPlanForOperation(ctx, tx.rw, operationID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if plan.State != domain.NativeNormalizationSubmitted || plan.OperationID != operationID ||
		operation.BindingGeneration != plan.BindingGeneration {
		return OperationDispatch{}, fmt.Errorf("%w: submitted Native normalization plan is required", ErrConflict)
	}
	if err := tx.requireNativeNormalizationCurrent(ctx, plan); err != nil {
		return OperationDispatch{}, err
	}
	binding, err := tx.CurrentBinding(ctx, plan.ServerID)
	if err != nil {
		return OperationDispatch{}, err
	}
	providerValue, err := tx.GetProvider(ctx, binding.ProviderID)
	if err != nil {
		return OperationDispatch{}, err
	}
	if providerValue.Profile.ProviderKind() != domain.ProviderKindNativeQEMU {
		return OperationDispatch{}, fmt.Errorf("%w: Native Provider profile changed", ErrConflict)
	}
	var bridgePolicies map[domain.NICID]nativefilter.BridgeGrants
	if plan.Mode == domain.NativeNormalizationTakeover &&
		providerValue.Profile == domain.ProviderProfileVirtFusion {
		bundle, err := tx.nativeRecoveryBundleForOperation(ctx, operationID)
		if err != nil {
			if errorsIsNoRows(err) {
				return OperationDispatch{}, fmt.Errorf("%w: Native recovery bundle is unavailable", ErrConflict)
			}
			return OperationDispatch{}, err
		}
		defer clearNativeProviderArtifactSet(bundle.Artifacts)
		bridgePolicies, err = takeoverBridgePolicies(plan.Before, bundle.Artifacts)
		if err != nil {
			return OperationDispatch{}, err
		}
		if bundle.Ref.ServerID != plan.ServerID || bundle.Ref.BindingGeneration != plan.BindingGeneration ||
			bundle.Ref.ConfigRevisionID != plan.BaseRevisionID || bundle.Ref.ConfigDigest != plan.BaseConfigDigest ||
			bundle.Ref.ProviderDigest != plan.BaseProviderDigest {
			return OperationDispatch{}, fmt.Errorf("%w: Native recovery bundle differs", ErrConflict)
		}
		matches, err := tx.nativeRecoveryVolumesMatch(ctx, plan.ServerID, plan.BindingGeneration,
			plan.Before, bundle.Data.Volumes)
		if err != nil {
			return OperationDispatch{}, err
		}
		if !matches {
			return OperationDispatch{}, fmt.Errorf("%w: Native recovery storage objects changed", ErrConflict)
		}
	}
	host, err := tx.GetHost(ctx, plan.HostID)
	if err != nil {
		return OperationDispatch{}, err
	}
	volumeTargets := make([]nodeproto.NativeNormalizationVolumeTarget, len(plan.Volumes))
	for index, manifest := range plan.Volumes {
		_, location, err := tx.nodeStorageTarget(ctx, binding,
			domain.StorageRef{LocationID: manifest.LocationID})
		if err != nil {
			return OperationDispatch{}, err
		}
		if location == nil {
			return OperationDispatch{}, fmt.Errorf("%w: Native normalization StorageLocation is unavailable", ErrConflict)
		}
		volumeTargets[index] = nodeproto.NativeNormalizationVolumeTarget{Manifest: manifest, Location: *location}
	}
	request := nodeproto.NativeNormalizationRequest{
		Operation: nodeproto.OperationMeta{OperationID: operation.ID,
			BindingGeneration: plan.BindingGeneration},
		Target: nodeproto.ServerTarget{ServerID: plan.ServerID,
			IncarnationID: binding.IncarnationID, Native: binding.Native},
		HostID: plan.HostID, PlanID: plan.ID, PlanDigest: plan.Digest,
		BaseRevisionID: plan.BaseRevisionID, ExpectedConfigDigest: plan.BaseConfigDigest,
		ExpectedProviderDigest: plan.BaseProviderDigest, HostCapabilityDigest: plan.HostCapabilityDigest,
		Mode:   plan.Mode,
		Before: plan.Before, After: plan.After, Changes: plan.Changes, Volumes: volumeTargets,
		RequiredDowntime: plan.RequiredDowntime, Validation: plan.Validation,
		MeterBoundary: plan.MeterBoundary, Rollback: plan.Rollback,
	}
	if len(bridgePolicies) > 0 || slices.ContainsFunc(plan.Changes, func(change domain.NativeNormalizationChange) bool {
		return change.Converter == domain.NativeNormalizeNICSecurity
	}) {
		generation, policies, err := tx.nativeNICPolicySnapshot(ctx, plan.HostID, "", plan.ServerID)
		if err != nil {
			return OperationDispatch{}, err
		}
		for i, input := range policies {
			grants, exists := bridgePolicies[input.NICID]
			if !exists {
				continue
			}
			policies[i], err = takeoverNICPolicy(input, grants)
			if err != nil {
				return OperationDispatch{}, err
			}
		}
		request.NICPolicy = &nodeproto.NICPolicySnapshot{HostID: plan.HostID,
			InstallationID: host.InstallationID, Generation: generation,
			Revision: "normalization_" + string(plan.ID), Policies: policies}
	}
	digest, err := nodeproto.NativeNormalizationInputDigest(request)
	if err != nil {
		return OperationDispatch{}, err
	}
	request.Operation.InputDigest = digest
	payload, err := json.Marshal(request)
	if err != nil || request.Validate() != nil || len(payload) > nodeproto.MaximumServerNormalizePayload {
		return OperationDispatch{}, fmt.Errorf("encode Native normalization dispatch")
	}
	if _, err := tx.rw.ExecContext(ctx, `INSERT INTO operation_dispatches (
		operation_id, host_id, installation_id, protocol, method, payload_json,
		input_digest, state, created_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, 'prepared', ?)`, operation.ID, plan.HostID,
		host.InstallationID, nodeproto.ProtocolBusinessV1, nodeproto.MethodServerNormalize,
		string(payload), digest, databaseTime(tx.now)); err != nil {
		return OperationDispatch{}, dbError(err)
	}
	return getOperationDispatch(ctx, tx.rw, operation.ID)
}

func takeoverNICPolicy(input domain.NICPolicyInput, grants nativefilter.BridgeGrants) (domain.NICPolicyInput, error) {
	input.Target = domain.NativeNICTarget(input.NICID)
	input.IPv4 = compactAddressPrefixes(input.IPv4)
	v4 := compactAddressPrefixes(slices.Concat(input.IPv4, grants.IPv4))
	v6 := compactAddressPrefixes(slices.Concat(input.IPv6, input.IPv6Delegations, grants.IPv6))
	security := nicpolicy.PlatformSecurityPolicy(v4, v6, nil)
	if grants.Skip {
		security = nicpolicy.PlatformSecurityPolicy(nil, nil, nil)
		security.IPv4Mode, security.IPv6Mode, security.ARPMode = domain.NICSecurityOpen, domain.NICSecurityOpen, domain.NICSecurityOpen
	}
	security.Profile, security.EvidenceDigest = domain.NICSecurityVirtFusionV1, grants.Digest
	input.Security = security
	return nicpolicy.CanonicalInput(input)
}

// The conversion request carries VF evidence even for ordinary Native grants.
// Keep an override only when an explicit exception changes the effective policy.
func bridgeNeedsOverride(input domain.NICPolicyInput) bool {
	return input.Security.IPv4Mode == domain.NICSecurityOpen ||
		!slices.Equal(input.IPv4, input.Security.IPv4Prefixes) ||
		!slices.Equal(compactAddressPrefixes(slices.Concat(input.IPv6, input.IPv6Delegations)),
			compactAddressPrefixes(slices.Clone(input.Security.IPv6Prefixes)))
}

func takeoverBridgePolicies(config domain.NativeConfig, artifacts nodeproto.NativeProviderArtifactSet) (map[domain.NICID]nativefilter.BridgeGrants, error) {
	policies := make(map[domain.NICID]nativefilter.BridgeGrants)
	for _, nic := range config.NICs {
		if nic.VirtFusionPolicyDigest == "" {
			continue
		}
		policy, err := nativefilter.BridgePolicy(nic, artifacts)
		if err != nil {
			return nil, err
		}
		policies[nic.NICID] = policy
	}
	return policies, nil
}

func nativeNormalizationPlanForOperation(ctx context.Context, queryer sqlQueryer,
	operationID domain.OperationID) (domain.NativeNormalizationPlan, error) {
	var id domain.NativeNormalizationPlanID
	if err := queryer.QueryRowContext(ctx, `SELECT id FROM native_normalization_plans
		WHERE operation_id = ?`, operationID).Scan(&id); err != nil {
		if errorsIsNoRows(err) {
			return domain.NativeNormalizationPlan{}, ErrNotFound
		}
		return domain.NativeNormalizationPlan{}, err
	}
	return getNativeNormalizationPlan(ctx, queryer, id)
}

// NativeNormalizationPreflight returns the submitted plan and current Binding
// only while every persisted fact still matches. It performs no mutation.
func (s *Platform) NativeNormalizationPreflight(ctx context.Context,
	operationID domain.OperationID) (domain.NativeNormalizationPlan, domain.ServerBinding, error) {
	operation, err := s.GetOperation(ctx, operationID)
	if err != nil {
		return domain.NativeNormalizationPlan{}, domain.ServerBinding{}, err
	}
	plan, err := nativeNormalizationPlanForOperation(ctx, s.db, operationID)
	if err != nil {
		return domain.NativeNormalizationPlan{}, domain.ServerBinding{}, err
	}
	if operation.Type != domain.OperationTypeServerNormalize || operation.State != domain.OperationStateQueued ||
		plan.State != domain.NativeNormalizationSubmitted || plan.OperationID != operationID ||
		operation.BindingGeneration != plan.BindingGeneration {
		return domain.NativeNormalizationPlan{}, domain.ServerBinding{}, fmt.Errorf("%w: submitted Native normalization is invalid", ErrConflict)
	}
	binding, err := s.CurrentBinding(ctx, plan.ServerID)
	if err != nil {
		return domain.NativeNormalizationPlan{}, domain.ServerBinding{}, err
	}
	state, err := s.NativeConfigState(ctx, plan.ServerID)
	if err != nil {
		return domain.NativeNormalizationPlan{}, domain.ServerBinding{}, err
	}
	hostDigest, err := nativeHostCapabilityDigest(ctx, s.db, plan.HostID)
	if err != nil {
		return domain.NativeNormalizationPlan{}, domain.ServerBinding{}, err
	}
	if binding.Native == nil || binding.HostID != plan.HostID || binding.Generation != plan.BindingGeneration ||
		state.Committed.ID != plan.BaseRevisionID || state.Committed.Digest != plan.BaseConfigDigest ||
		state.CommittedProviderRev != plan.BaseProviderDigest || state.Pending != nil ||
		hostDigest != plan.HostCapabilityDigest {
		return domain.NativeNormalizationPlan{}, domain.ServerBinding{}, fmt.Errorf("%w: Native normalization facts changed", ErrConflict)
	}
	if err := requireNativeNormalizationStorageCurrent(ctx, s.db, binding, plan); err != nil {
		return domain.NativeNormalizationPlan{}, domain.ServerBinding{}, err
	}
	return plan, binding, nil
}

// RejectQueuedNativeNormalization closes a stale plan before a Node journal
// exists. A new plan must be generated from fresh facts.
func (s *Platform) RejectQueuedNativeNormalization(ctx context.Context,
	operationID domain.OperationID, code string) (domain.Operation, error) {
	if code == "" || len(code) > 128 {
		return domain.Operation{}, fmt.Errorf("%w: normalization rejection code is invalid", ErrInvalid)
	}
	var operation domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		current, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		if current.Type != domain.OperationTypeServerNormalize || current.State != domain.OperationStateQueued {
			return fmt.Errorf("%w: queued Native normalization Operation is required", ErrConflict)
		}
		var dispatches int
		if err := tx.rw.QueryRowContext(ctx, `SELECT COUNT(*) FROM operation_dispatches
			WHERE operation_id = ?`, operationID).Scan(&dispatches); err != nil {
			return err
		}
		if dispatches != 0 {
			return fmt.Errorf("%w: Native normalization was already dispatched", ErrConflict)
		}
		operation, err = tx.FinishOperation(ctx, operationID, domain.OperationStateQueued, OperationFinish{
			State: domain.OperationStateFailed, Phase: "normalization_rejected", ErrorCode: code,
		})
		return err
	})
	return operation, err
}

// ReconcileAndCompleteNativeNormalization commits the typed revision only
// after the Node and a fresh read agree on the exact Provider revision.
func (s *Platform) ReconcileAndCompleteNativeNormalization(ctx context.Context,
	operationID domain.OperationID, snapshot nodeproto.NativeConfigurationSnapshot,
	artifacts *nodeproto.NativeProviderArtifactSet) (domain.Operation, error) {
	var operation domain.Operation
	err := s.Write(ctx, func(tx *PlatformTx) error {
		current, err := tx.GetOperation(ctx, operationID)
		if err != nil {
			return err
		}
		if current.Type != domain.OperationTypeServerNormalize ||
			current.State != domain.OperationStateRunning && current.State != domain.OperationStateCancelRequested {
			return fmt.Errorf("%w: Native normalization is not awaiting reconciliation", ErrConflict)
		}
		dispatch, err := getOperationDispatch(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		result, err := nodeproto.DecodePayload[nodeproto.NativeNormalizationResult](dispatch.NodeResult, 64<<10)
		request, requestErr := nodeproto.DecodePayload[nodeproto.NativeNormalizationRequest](dispatch.Payload,
			nodeproto.MaximumServerNormalizePayload)
		if err != nil || requestErr != nil || !result.Matches(request) || snapshot.Validate() != nil ||
			dispatch.Method != nodeproto.MethodServerNormalize ||
			dispatch.State != OperationDispatchAcknowledged ||
			dispatch.NodeState != domain.OperationStateSucceeded {
			return fmt.Errorf("%w: successful Native normalization dispatch is required", ErrConflict)
		}
		plan, err := nativeNormalizationPlanForOperation(ctx, tx.rw, operationID)
		if err != nil {
			return err
		}
		if plan.State != domain.NativeNormalizationSubmitted || result.PlanID != plan.ID ||
			result.PlanDigest != plan.Digest || result.ConfigurationDigest != snapshot.ConfigurationDigest ||
			snapshot.CapturedAt.Before(dispatch.CreatedAt.Add(-time.Minute)) ||
			snapshot.CapturedAt.After(tx.now.Add(time.Minute)) {
			return fmt.Errorf("%w: Native normalization Provider facts changed", ErrConflict)
		}
		expectedProvider, err := result.ProviderExpected(request)
		if err != nil {
			return fmt.Errorf("%w: Native normalization Provider projection is invalid", ErrConflict)
		}
		committed, err := result.CommittedConfig(request)
		if err != nil {
			return fmt.Errorf("%w: Native normalization committed configuration is invalid", ErrConflict)
		}
		expectedProviderDigest, err := expectedProvider.Digest()
		observedDigest, observedErr := snapshot.Current.Digest()
		if err != nil || observedErr != nil || observedDigest != expectedProviderDigest {
			return fmt.Errorf("%w: Native normalization readback differs", ErrConflict)
		}
		if err := tx.requireNativeNormalizationCurrent(ctx, plan); err != nil {
			return err
		}
		if err := tx.applyNativeNormalizationVolumes(ctx, plan, result.Volumes); err != nil {
			return err
		}
		artifactChanged := expectedProvider.Unknown != nil &&
			result.ProviderArtifactSetDigest != request.After.Unknown.ArtifactSetDigest
		if artifactChanged != (artifacts != nil) || artifacts != nil &&
			(artifacts.Validate() != nil || artifacts.Digest != result.ProviderArtifactSetDigest) {
			return fmt.Errorf("%w: Native normalization Provider artifact differs", ErrConflict)
		}
		if artifacts != nil {
			if _, err := tx.storeNativeProviderArtifacts(ctx, operationID, plan.ServerID,
				plan.BindingGeneration, result.ConfigurationDigest, *artifacts); err != nil {
				return err
			}
		}
		for _, change := range plan.Changes {
			if change.Converter != domain.NativeNormalizeNICSecurity {
				continue
			}
			evidenceIndex := slices.IndexFunc(change.Evidence, func(evidence domain.NativeNormalizationEvidence) bool {
				return evidence.Kind == domain.NativeEvidenceNICSecurity
			})
			if evidenceIndex < 0 {
				return fmt.Errorf("%w: Native NIC security evidence is invalid", ErrConflict)
			}
			update, err := tx.rw.ExecContext(ctx, `UPDATE native_nic_security_policies
				SET binding_state = 'nftables', normalized_at = ?
				WHERE nic_id = ? AND server_id = ? AND binding_state = 'libvirt'
				  AND evidence_digest = ?`, databaseTime(tx.now), change.Subject, plan.ServerID,
				change.Evidence[evidenceIndex].Digest)
			if err != nil {
				return dbError(err)
			}
			if err := requireChanged(update); err != nil {
				return fmt.Errorf("%w: Native NIC security policy changed", ErrConflict)
			}
		}
		if plan.Mode == domain.NativeNormalizationTakeover && plan.Before.HasVirtFusionPolicies() {
			for _, input := range request.NICPolicy.Policies {
				if !slices.ContainsFunc(plan.Before.NICs, func(nic domain.NativeNICAttachment) bool {
					return nic.NICID == input.NICID && nic.VirtFusionPolicyDigest != ""
				}) || !bridgeNeedsOverride(input) {
					continue
				}
				raw, err := json.Marshal(input.Security)
				if err != nil {
					return err
				}
				if _, err := tx.rw.ExecContext(ctx, `INSERT INTO native_nic_security_policies (
					nic_id, server_id, source_operation_id, profile, evidence_digest, filter_ref_digest,
					policy_json, binding_state, created_at, normalized_at
				) VALUES (?, ?, ?, ?, ?, ?, ?, 'nftables', ?, ?)`, input.NICID, plan.ServerID, operationID, input.Security.Profile,
					input.Security.EvidenceDigest, input.Security.EvidenceDigest, string(raw), tx.now, tx.now); err != nil {
					return dbError(err)
				}
			}
		}
		_, err = tx.appendNativeConfig(ctx, current, plan.ServerID, plan.BindingGeneration,
			"normalization", "", committed, result.ConfigurationDigest)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(plan.Changes, func(change domain.NativeNormalizationChange) bool {
			return change.Converter == domain.NativeNormalizeStableNICTarget
		}) {
			if err := tx.refreshEmergencyBlocks(ctx, plan.HostID); err != nil {
				return err
			}
		}
		updateResult, err := tx.rw.ExecContext(ctx, `UPDATE native_normalization_plans
			SET state = 'applied', updated_at = ?
			WHERE id = ? AND state = 'submitted' AND operation_id = ?`,
			databaseTime(tx.now), plan.ID, operationID)
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(updateResult); err != nil {
			return fmt.Errorf("%w: Native normalization plan changed", ErrConflict)
		}
		operation, err = tx.FinishOperation(ctx, operationID, current.State, OperationFinish{
			State: domain.OperationStateSucceeded, Phase: "normalization_verified",
		})
		return err
	})
	return operation, err
}

func (tx *PlatformTx) applyNativeNormalizationVolumes(ctx context.Context,
	plan domain.NativeNormalizationPlan, facts []nodeproto.NativeVolumeFact) error {
	if len(facts) != len(plan.Volumes) {
		return fmt.Errorf("%w: Native normalization Volume result differs", ErrConflict)
	}
	for index, conversion := range plan.Volumes {
		fact := facts[index]
		if fact.Validate() != nil || fact.VolumeID != conversion.VolumeID ||
			fact.LocationID != conversion.LocationID || fact.ObjectPath != conversion.TargetObjectPath ||
			fact.Format != conversion.TargetFormat || fact.VirtualBytes != conversion.VirtualBytes ||
			fact.BackingState != domain.VolumeBackingNone || len(fact.BackingChain) != 0 || len(fact.Bitmaps) != 0 {
			return fmt.Errorf("%w: Native normalization Volume readback differs", ErrConflict)
		}
		result, err := tx.rw.ExecContext(ctx, `UPDATE volumes SET object_path = ?, format = ?,
			allocated_bytes = ?, backing_state = 'none', backing_chain_json = '[]', bitmaps_json = '[]',
			updated_at = ?
			WHERE id = ? AND server_id = ? AND storage_location_id = ? AND binding_generation = ?
			  AND object_path = ? AND format = ? AND size_bytes = ? AND lifecycle = 'active'
			  AND backing_state = 'none' AND jsonb_array_length(backing_chain_json) = 0
			  AND jsonb_array_length(bitmaps_json) = 0`, conversion.TargetObjectPath,
			conversion.TargetFormat, dbBytes(fact.AllocatedBytes), databaseTime(tx.now), conversion.VolumeID,
			plan.ServerID, conversion.LocationID, plan.BindingGeneration, conversion.SourceObjectPath,
			conversion.SourceFormat, dbBytes(conversion.VirtualBytes))
		if err != nil {
			return dbError(err)
		}
		if err := requireChanged(result); err != nil {
			return fmt.Errorf("%w: Native normalization Volume changed", ErrConflict)
		}
	}
	return nil
}
