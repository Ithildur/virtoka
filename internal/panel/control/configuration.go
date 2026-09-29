package control

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/nodeclient"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// ConfigurationNode reads one typed configuration through the fixed Node RPC.
type ConfigurationNode interface {
	Call(context.Context, domain.HostID, nodeproto.Protocol, nodeproto.Method, domain.OperationID, any, any) error
}

// ConfigurationRepository is the current-facts contract needed for planning.
type ConfigurationRepository interface {
	ServerAccessFacts(context.Context, domain.ServerID, time.Time, domain.AuthPrincipal) (domain.ServerAccessFacts, error)
	CheckBackupRestoreSource(context.Context, domain.ServerBinding, domain.BackupID) error
	BackupRestoreStorages(context.Context, domain.ServerBinding) ([]domain.BackupRestoreStorage, error)
	NativeConfigState(context.Context, domain.ServerID) (domain.NativeConfigState, error)
	CreateNativeNormalizationPlan(context.Context, domain.ServerID, string, string, domain.NativeNormalizationSelection) (domain.NativeNormalizationPlan, error)
	GetNativeNormalizationPlan(context.Context, domain.NativeNormalizationPlanID) (domain.NativeNormalizationPlan, error)
	SubmitNativeNormalization(context.Context, store.NativeNormalizationSubmit) (domain.Operation, bool, error)
}

// ConfigurationService owns fresh read, deterministic change planning, and
// confirmation. PVE remains the source of truth for its current config.
type ConfigurationService struct {
	repository ConfigurationRepository
	servers    *ServerService
	node       ConfigurationNode
	now        func() time.Time
}

// NativeConfigRolloutPlan is the administrative confirmation contract for one
// exact Host-default pending revision.
type NativeConfigRolloutPlan struct {
	PendingRevisionID domain.NativeConfigRevisionID  `json:"pending_revision_id"`
	HostDefaultID     domain.HostDefaultRevisionID   `json:"host_default_revision_id"`
	Plan              domain.ServerConfigurationPlan `json:"plan"`
}

// NativeConfigRolloutRequest confirms the exact pending revision and plan.
type NativeConfigRolloutRequest struct {
	ServerID        domain.ServerID
	PendingRevision domain.NativeConfigRevisionID
	PlanDigest      string
	IdempotencyKey  string
	RequestID       string
	Continue        domain.Action
}

// NativeNormalizationSubmitRequest confirms one exact persisted plan.
type NativeNormalizationSubmitRequest struct {
	ServerID       domain.ServerID
	PlanID         domain.NativeNormalizationPlanID
	PlanDigest     string
	IdempotencyKey string
	RequestID      string
}

// NewConfigurationService constructs the configuration application boundary.
func NewConfigurationService(repository ConfigurationRepository, servers *ServerService, node ConfigurationNode) (*ConfigurationService, error) {
	if repository == nil || servers == nil || node == nil {
		return nil, fmt.Errorf("configuration repository, Server service, and Node client are required")
	}
	return &ConfigurationService{repository: repository, servers: servers, node: node, now: time.Now}, nil
}

// Current returns a fresh typed configuration for an authorized Server.
func (service *ConfigurationService) Current(ctx context.Context, principal domain.AuthPrincipal, serverID domain.ServerID) (domain.ServerConfiguration, error) {
	if principal.Role == domain.RoleUser {
		return domain.ServerConfiguration{}, ErrForbidden
	}
	facts, err := service.repository.ServerAccessFacts(ctx, serverID, service.now().UTC(), principal)
	if err != nil {
		return domain.ServerConfiguration{}, err
	}
	if err := AuthorizeServer(principal, facts, domain.ActionServerRead); err != nil {
		return domain.ServerConfiguration{}, err
	}
	if facts.Binding == nil || (facts.Binding.PVE == nil) == (facts.Binding.Native == nil) ||
		!facts.Capabilities.Has(domain.CapabilityServerConfigure) {
		return domain.ServerConfiguration{}, ErrCapabilityMissing
	}
	return service.readCurrent(ctx, facts)
}

// NativeState returns the administrative Native revision/tracking projection.
func (service *ConfigurationService) NativeState(ctx context.Context, principal domain.AuthPrincipal,
	serverID domain.ServerID) (domain.NativeConfigState, error) {
	if err := requireManagement(principal, "servers:read", domain.RoleAdministrator,
		domain.RoleOperator, domain.RoleSupport, domain.RoleViewer); err != nil {
		return domain.NativeConfigState{}, err
	}
	facts, err := service.repository.ServerAccessFacts(ctx, serverID, service.now().UTC(), principal)
	if err != nil {
		return domain.NativeConfigState{}, err
	}
	if err := AuthorizeServer(principal, facts, domain.ActionServerRead); err != nil ||
		facts.Binding == nil || facts.Binding.Native == nil {
		return domain.NativeConfigState{}, ErrForbidden
	}
	return service.repository.NativeConfigState(ctx, serverID)
}

// PlanNativeNormalization performs a fresh Provider read, then persists the
// deterministic set of currently available fixed converters.
func (service *ConfigurationService) PlanNativeNormalization(ctx context.Context,
	principal domain.AuthPrincipal, serverID domain.ServerID,
	selection domain.NativeNormalizationSelection) (domain.NativeNormalizationPlan, error) {
	if err := requireManagement(principal, "servers:write", domain.RoleAdministrator,
		domain.RoleOperator); err != nil {
		return domain.NativeNormalizationPlan{}, err
	}
	if selection.Validate() != nil {
		return domain.NativeNormalizationPlan{}, fmt.Errorf("%w: Native normalization selection is invalid", ErrValidation)
	}
	facts, err := service.repository.ServerAccessFacts(ctx, serverID, service.now().UTC(), principal)
	if err != nil {
		return domain.NativeNormalizationPlan{}, err
	}
	if err := AuthorizeServer(principal, facts, domain.ActionServerRead); err != nil {
		return domain.NativeNormalizationPlan{}, err
	}
	if facts.Binding == nil || facts.Binding.Native == nil {
		return domain.NativeNormalizationPlan{}, ErrCapabilityMissing
	}
	current, err := service.readCurrent(ctx, facts)
	if err != nil {
		return domain.NativeNormalizationPlan{}, err
	}
	if current.BindingGeneration != facts.Binding.Generation || current.ProviderRevision == "" {
		return domain.NativeNormalizationPlan{}, ErrConfigChanged
	}
	return service.repository.CreateNativeNormalizationPlan(ctx, serverID,
		principal.ID, current.ProviderRevision, selection)
}

// NativeNormalizationPlan returns one administrator-only immutable proposal.
func (service *ConfigurationService) NativeNormalizationPlan(ctx context.Context,
	principal domain.AuthPrincipal, serverID domain.ServerID,
	planID domain.NativeNormalizationPlanID) (domain.NativeNormalizationPlan, error) {
	if err := requireManagement(principal, "servers:read", domain.RoleAdministrator,
		domain.RoleOperator, domain.RoleSupport, domain.RoleViewer); err != nil {
		return domain.NativeNormalizationPlan{}, err
	}
	plan, err := service.repository.GetNativeNormalizationPlan(ctx, planID)
	if err != nil {
		return domain.NativeNormalizationPlan{}, err
	}
	if plan.ServerID != serverID {
		return domain.NativeNormalizationPlan{}, store.ErrNotFound
	}
	return plan, nil
}

// SubmitNativeNormalization creates the durable execution Operation. It never
// regenerates or force-applies a stale plan.
func (service *ConfigurationService) SubmitNativeNormalization(ctx context.Context,
	principal domain.AuthPrincipal, request NativeNormalizationSubmitRequest) (domain.Operation, bool, error) {
	if err := requireManagement(principal, "servers:write", domain.RoleAdministrator,
		domain.RoleOperator); err != nil {
		return domain.Operation{}, false, err
	}
	if request.ServerID == "" || request.PlanID == "" || request.PlanDigest == "" ||
		request.IdempotencyKey == "" || len(request.IdempotencyKey) > maximumIdempotencyKeyBytes ||
		request.RequestID == "" {
		return domain.Operation{}, false, fmt.Errorf("%w: Native normalization confirmation is incomplete", ErrValidation)
	}
	plan, err := service.NativeNormalizationPlan(ctx, principal, request.ServerID, request.PlanID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if plan.Digest != request.PlanDigest {
		return domain.Operation{}, false, ErrConfigChanged
	}
	keyHash := sha256.Sum256(append([]byte("virtoka:native-normalization-idempotency:v1\x00"),
		[]byte(request.IdempotencyKey)...))
	return service.repository.SubmitNativeNormalization(ctx, store.NativeNormalizationSubmit{
		PlanID: request.PlanID, PlanDigest: request.PlanDigest, Actor: principalRef(principal),
		RequestID: request.RequestID,
		Idempotency: domain.OperationIdempotency{Method: "POST",
			ResourceScope: "/api/v1/servers/" + string(request.ServerID) + "/normalization-plans/" +
				string(request.PlanID) + "/execution",
			KeyHash: keyHash, ExpiresAt: service.now().UTC().Add(7 * 24 * time.Hour)},
	})
}

// Addresses returns one fresh guest-observed network projection for the exact
// current Binding. It is intentionally on-demand rather than part of periodic
// inventory, because each QEMU read crosses the Guest Agent boundary.
func (service *ConfigurationService) Addresses(ctx context.Context, principal domain.AuthPrincipal,
	serverID domain.ServerID) (nodeproto.ServerAddressesResponse, error) {
	facts, err := service.repository.ServerAccessFacts(ctx, serverID, service.now().UTC(), principal)
	if err != nil {
		return nodeproto.ServerAddressesResponse{}, err
	}
	if err := AuthorizeServer(principal, facts, domain.ActionServerAddressRead); err != nil {
		return nodeproto.ServerAddressesResponse{}, err
	}
	if facts.Binding == nil || facts.Binding.PVE == nil && facts.Binding.Native == nil ||
		!facts.Capabilities.Has(domain.CapabilityServerAddressRead) {
		return nodeproto.ServerAddressesResponse{}, ErrCapabilityMissing
	}
	target := nodeproto.ServerTarget{ServerID: serverID,
		IncarnationID: facts.Binding.IncarnationID, PVE: facts.Binding.PVE,
		Native: facts.Binding.Native}
	request := nodeproto.ServerAddressesRequest{
		Target: target, BindingGeneration: facts.Binding.Generation,
	}
	var response nodeproto.ServerAddressesResponse
	callErr := service.node.Call(ctx, facts.Binding.HostID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodServerAddressesGet, "", request, &response)
	if callErr != nil {
		var remote *nodeclient.RemoteError
		if errors.As(callErr, &remote) {
			switch remote.Code {
			case "capability_missing":
				return nodeproto.ServerAddressesResponse{}, ErrCapabilityMissing
			case "ownership_conflict":
				return nodeproto.ServerAddressesResponse{}, ErrConfigChanged
			case "provider_unavailable":
				return nodeproto.ServerAddressesResponse{}, ErrProviderUnavailable
			}
		}
		return nodeproto.ServerAddressesResponse{}, fmt.Errorf("%w: %v", ErrHostUnreachable, callErr)
	}
	if response.Validate() != nil || !response.Target.Equal(target) ||
		response.BindingGeneration != facts.Binding.Generation {
		return nodeproto.ServerAddressesResponse{}, ErrProviderUnavailable
	}
	return response, nil
}

// NICFirewallStatus reads the Node's live rule counters for an authorized management viewer.
func (service *ConfigurationService) NICFirewallStatus(ctx context.Context, principal domain.AuthPrincipal,
	serverID domain.ServerID, nicID domain.NICID) (domain.NICFirewallStatus, error) {
	if !canReadAllServers(principal.Role) || !principal.HasScope("settings:read") {
		return domain.NICFirewallStatus{}, ErrForbidden
	}
	facts, err := service.repository.ServerAccessFacts(ctx, serverID, service.now().UTC(), principal)
	if err != nil {
		return domain.NICFirewallStatus{}, err
	}
	if err := AuthorizeServer(principal, facts, domain.ActionServerRead); err != nil {
		return domain.NICFirewallStatus{}, err
	}
	if facts.Binding == nil || facts.Binding.Native == nil || !facts.Capabilities.Has(domain.CapabilityNetworkWrite) {
		return domain.NICFirewallStatus{}, ErrCapabilityMissing
	}
	request := nodeproto.NICFirewallStatusRequest{Target: nodeproto.ServerTarget{ServerID: serverID,
		IncarnationID: facts.Binding.IncarnationID, Native: facts.Binding.Native}, BindingGeneration: facts.Binding.Generation, NICID: nicID}
	if request.Validate() != nil {
		return domain.NICFirewallStatus{}, ErrValidation
	}
	var response domain.NICFirewallStatus
	if err := service.node.Call(ctx, facts.Binding.HostID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodNICFirewallStatus, "", request, &response); err != nil {
		return domain.NICFirewallStatus{}, fmt.Errorf("%w: %v", ErrProviderUnavailable, err)
	}
	return response, nil
}

// BackupRestorePlan binds a verified immutable Backup to one fresh stopped
// Provider configuration revision. Submission and dispatch use this revision
// as a compare-and-swap condition; inventory is not a configuration source.
type BackupRestorePlan struct {
	ServerID            domain.ServerID               `json:"server_id"`
	BackupID            domain.BackupID               `json:"backup_id"`
	BindingGeneration   uint64                        `json:"binding_generation"`
	CurrentRevision     string                        `json:"current_revision"`
	OverwritePolicy     domain.BackupRestorePolicy    `json:"overwrite_policy"`
	CapturedAt          time.Time                     `json:"captured_at"`
	DestinationStorages []domain.BackupRestoreStorage `json:"destination_storages"`
}

// PlanBackupRestore performs the fresh Provider read required before a user
// confirms replacement. It never creates an Operation or reserves resources.
func (service *ConfigurationService) PlanBackupRestore(ctx context.Context,
	principal domain.AuthPrincipal, serverID domain.ServerID,
	backupID domain.BackupID) (BackupRestorePlan, error) {
	if serverID == "" || backupID == "" {
		return BackupRestorePlan{}, fmt.Errorf("%w: Server and Backup are required", ErrValidation)
	}
	facts, err := service.repository.ServerAccessFacts(ctx, serverID, service.now().UTC(), principal)
	if err != nil {
		return BackupRestorePlan{}, err
	}
	if err := AuthorizeServer(principal, facts, domain.ActionBackupRestore); err != nil {
		return BackupRestorePlan{}, err
	}
	if facts.Binding == nil || (facts.Binding.PVE == nil) == (facts.Binding.Native == nil) {
		return BackupRestorePlan{}, ErrCapabilityMissing
	}
	err = service.repository.CheckBackupRestoreSource(ctx, *facts.Binding, backupID)
	if errors.Is(err, store.ErrConflict) {
		return BackupRestorePlan{}, ErrConfigChanged
	}
	if err != nil {
		return BackupRestorePlan{}, err
	}
	current, err := service.readCurrent(ctx, facts)
	if err != nil {
		return BackupRestorePlan{}, err
	}
	if current.BindingGeneration != facts.Binding.Generation ||
		len(current.PendingFields) != 0 || current.ProviderLock != "" {
		return BackupRestorePlan{}, ErrConfigChanged
	}
	storages, err := service.repository.BackupRestoreStorages(ctx, *facts.Binding)
	if err != nil {
		return BackupRestorePlan{}, err
	}
	return BackupRestorePlan{ServerID: serverID, BackupID: backupID,
		BindingGeneration: current.BindingGeneration, CurrentRevision: current.Revision,
		OverwritePolicy: domain.BackupRestoreReplaceAll, CapturedAt: current.CapturedAt,
		DestinationStorages: storages}, nil
}

func (service *ConfigurationService) readCurrent(ctx context.Context,
	facts domain.ServerAccessFacts) (domain.ServerConfiguration, error) {
	serverID := facts.Server.ID
	target := nodeproto.ServerTarget{ServerID: serverID, IncarnationID: facts.Binding.IncarnationID,
		PVE: facts.Binding.PVE, Native: facts.Binding.Native}
	var current domain.ServerConfigurationValue
	var revision string
	var providerRevision string
	var pending []string
	var providerLock, haState string
	var capturedAt time.Time
	var callErr error
	if facts.Binding.Native != nil {
		state, err := service.repository.NativeConfigState(ctx, serverID)
		if err != nil {
			return domain.ServerConfiguration{}, err
		}
		committed := state.Committed
		if committed.BindingGeneration != facts.Binding.Generation {
			return domain.ServerConfiguration{}, ErrConfigChanged
		}
		request := nodeproto.NativeConfigurationGetRequest{Target: target,
			BindingGeneration: facts.Binding.Generation, Expected: committed.Config,
			ExpectedProviderDigest: state.CommittedProviderRev}
		var snapshot nodeproto.NativeConfigurationSnapshot
		callErr = service.node.Call(ctx, facts.Binding.HostID, nodeproto.ProtocolBusinessV1,
			nodeproto.MethodServerConfigGet, "", request, &snapshot)
		if callErr == nil {
			if snapshot.Validate() != nil || snapshot.ConfigurationDigest != state.CommittedProviderRev {
				return domain.ServerConfiguration{}, ErrProviderUnavailable
			}
			current = domain.ServerConfigurationValue{Native: &snapshot.Current}
			revision, providerRevision, capturedAt = committed.Digest, snapshot.ConfigurationDigest, snapshot.CapturedAt
		}
	} else {
		request := nodeproto.PVEConfigurationGetRequest{Target: target, BindingGeneration: facts.Binding.Generation}
		var snapshot nodeproto.PVEConfigurationSnapshot
		callErr = service.node.Call(ctx, facts.Binding.HostID, nodeproto.ProtocolBusinessV1,
			nodeproto.MethodServerConfigGet, "", request, &snapshot)
		if callErr == nil {
			if snapshot.Validate() != nil {
				return domain.ServerConfiguration{}, ErrProviderUnavailable
			}
			current = domain.ServerConfigurationValue{PVE: &snapshot.Current}
			revision, providerRevision, capturedAt = snapshot.ConfigurationDigest, snapshot.ConfigurationDigest, snapshot.CapturedAt
			pending, providerLock, haState = snapshot.PendingFields, snapshot.ConfigLock, snapshot.HAState
		}
	}
	if callErr != nil {
		var remote *nodeclient.RemoteError
		if errors.As(callErr, &remote) {
			switch remote.Code {
			case "capability_missing":
				return domain.ServerConfiguration{}, ErrCapabilityMissing
			case "ownership_conflict":
				return domain.ServerConfiguration{}, ErrConfigChanged
			case "provider_unavailable":
				return domain.ServerConfiguration{}, ErrProviderUnavailable
			}
		}
		return domain.ServerConfiguration{}, fmt.Errorf("%w: %v", ErrHostUnreachable, callErr)
	}
	if current.Kind() != facts.Server.Kind {
		return domain.ServerConfiguration{}, ErrProviderUnavailable
	}
	return domain.ServerConfiguration{
		ServerID: serverID, BindingGeneration: facts.Binding.Generation,
		Current: current, Revision: revision, ProviderRevision: providerRevision,
		PendingFields: slices.Clone(pending), ProviderLock: providerLock,
		HAState: haState, CapturedAt: capturedAt,
	}, nil
}

// Plan returns a deterministic semantic delta against a fresh Provider revision.
func (service *ConfigurationService) Plan(ctx context.Context, principal domain.AuthPrincipal,
	serverID domain.ServerID, desired domain.ServerConfigurationValue) (domain.ServerConfigurationPlan, error) {
	if err := desired.Validate(); err != nil {
		return domain.ServerConfigurationPlan{}, fmt.Errorf("%w: %v", ErrValidation, err)
	}
	facts, err := service.repository.ServerAccessFacts(ctx, serverID, service.now().UTC(), principal)
	if err != nil {
		return domain.ServerConfigurationPlan{}, err
	}
	if err := AuthorizeServer(principal, facts, domain.ActionServerConfigure); err != nil {
		return domain.ServerConfigurationPlan{}, err
	}
	current, err := service.Current(ctx, principal, serverID)
	if err != nil {
		return domain.ServerConfigurationPlan{}, err
	}
	if current.BindingGeneration != facts.Binding.Generation {
		return domain.ServerConfigurationPlan{}, ErrConfigChanged
	}
	if len(current.PendingFields) != 0 || current.ProviderLock != "" {
		return domain.ServerConfigurationPlan{}, ErrConfigChanged
	}
	if desired.Kind() != current.Current.Kind() {
		return domain.ServerConfigurationPlan{}, fmt.Errorf("%w: Server kind cannot be changed", ErrValidation)
	}
	desiredResources := configurationResources(desired, facts.CurrentResources)
	if !facts.PlanRevision.Spec.Resources.Contains(desiredResources) {
		return domain.ServerConfigurationPlan{}, fmt.Errorf("%w: desired configuration exceeds the Plan entitlement", ErrValidation)
	}
	changes := configurationChanges(current.Current, desired, facts.Observed.Power)
	if len(changes) == 0 {
		return domain.ServerConfigurationPlan{}, fmt.Errorf("%w: configuration contains no changes", ErrValidation)
	}
	target := nodeproto.ServerTarget{ServerID: serverID, IncarnationID: facts.Binding.IncarnationID,
		PVE: facts.Binding.PVE, Native: facts.Binding.Native}
	digest, err := configurationPlanDigest(target, current.Revision, current.ProviderRevision,
		current.Current, desired)
	if err != nil {
		return domain.ServerConfigurationPlan{}, err
	}
	effect := domain.ConfigurationEffectLive
	for _, change := range changes {
		if configurationEffectRank(change.Effect) > configurationEffectRank(effect) {
			effect = change.Effect
		}
	}
	definitionRebuild := current.Current.Native != nil && desired.Native != nil &&
		!slices.Equal(current.Current.Native.Boot.Order, desired.Native.Boot.Order)
	return domain.ServerConfigurationPlan{
		ServerID: serverID, BindingGeneration: current.BindingGeneration,
		CurrentRevision: current.Revision, CurrentProviderRevision: current.ProviderRevision,
		Current: current.Current, Desired: desired,
		Changes: changes, Effect: effect, DefinitionRebuild: definitionRebuild,
		Digest: digest, CapturedAt: current.CapturedAt,
		Reservation: domain.ConfigurationReservation{Before: facts.CurrentResources, After: desiredResources,
			Additional: additionalResources(facts.CurrentResources, desiredResources)},
	}, nil
}

// PendingNativePlan returns an administrator-only typed plan for the current
// Host-default pending revision. User-facing configuration never includes it.
func (service *ConfigurationService) PendingNativePlan(ctx context.Context, principal domain.AuthPrincipal,
	serverID domain.ServerID) (NativeConfigRolloutPlan, bool, error) {
	if err := requireManagement(principal, "servers:write", domain.RoleAdministrator); err != nil {
		return NativeConfigRolloutPlan{}, false, err
	}
	state, err := service.repository.NativeConfigState(ctx, serverID)
	if err != nil {
		return NativeConfigRolloutPlan{}, false, err
	}
	if state.Pending == nil {
		return NativeConfigRolloutPlan{}, false, nil
	}
	if state.Pending.Source != "host_default" ||
		state.Pending.HostDefault == "" || state.PendingBaseRevision != state.Committed.ID ||
		state.PendingBaseProvider != state.CommittedProviderRev {
		return NativeConfigRolloutPlan{}, false, ErrConfigChanged
	}
	desired := domain.ServerConfigurationValue{Native: &state.Pending.Config}
	plan, err := service.Plan(ctx, principal, serverID, desired)
	if err != nil {
		return NativeConfigRolloutPlan{}, false, err
	}
	latest, err := service.repository.NativeConfigState(ctx, serverID)
	if err != nil {
		return NativeConfigRolloutPlan{}, false, err
	}
	if latest.Pending == nil || latest.Pending.ID != state.Pending.ID ||
		latest.PendingBaseRevision != latest.Committed.ID ||
		latest.PendingBaseProvider != latest.CommittedProviderRev ||
		plan.CurrentRevision != latest.Committed.Digest ||
		plan.CurrentProviderRevision != latest.CommittedProviderRev {
		return NativeConfigRolloutPlan{}, false, ErrConfigChanged
	}
	return NativeConfigRolloutPlan{PendingRevisionID: latest.Pending.ID,
		HostDefaultID: latest.Pending.HostDefault, Plan: plan}, true, nil
}

// SubmitPendingNative persists one confirmed Host-default rollout as an
// ordinary typed configure Operation plus an immutable rollout binding.
func (service *ConfigurationService) SubmitPendingNative(ctx context.Context, principal domain.AuthPrincipal,
	request NativeConfigRolloutRequest) (domain.Operation, bool, error) {
	if request.ServerID == "" || request.PendingRevision == "" || request.PlanDigest == "" ||
		request.IdempotencyKey == "" || request.RequestID == "" || request.Continue != "" &&
		request.Continue != domain.ActionServerStart && request.Continue != domain.ActionServerReboot {
		return domain.Operation{}, false, fmt.Errorf("%w: Native configuration rollout confirmation is incomplete", ErrValidation)
	}
	if request.Continue != "" {
		facts, err := service.repository.ServerAccessFacts(ctx, request.ServerID, service.now().UTC(), principal)
		if err != nil {
			return domain.Operation{}, false, err
		}
		if err := AuthorizeServer(principal, facts, request.Continue); err != nil {
			return domain.Operation{}, false, err
		}
	}
	plan, ok, err := service.PendingNativePlan(ctx, principal, request.ServerID)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if !ok {
		return domain.Operation{}, false, ErrConfigChanged
	}
	if plan.PendingRevisionID != request.PendingRevision || plan.Plan.Digest != request.PlanDigest {
		return domain.Operation{}, false, ErrConfigChanged
	}
	change := domain.ServerConfigurationChange{CurrentRevision: plan.Plan.CurrentRevision,
		CurrentProviderRevision: plan.Plan.CurrentProviderRevision,
		PlanDigest:              plan.Plan.Digest, Desired: plan.Plan.Desired}
	raw, err := json.Marshal(change)
	if err != nil {
		return domain.Operation{}, false, err
	}
	return service.servers.SubmitAction(ctx, principal, ServerActionRequest{
		ServerID: request.ServerID, Action: domain.ActionServerConfigure, Input: raw,
		IdempotencyKey: request.IdempotencyKey, RequestID: request.RequestID,
		ConfigurationRollout:  request.PendingRevision,
		ConfigurationContinue: request.Continue,
	})
}

func additionalResources(before, after domain.ResourceLimits) domain.ResourceLimits {
	var result domain.ResourceLimits
	if after.VCPUs > before.VCPUs {
		result.VCPUs = after.VCPUs - before.VCPUs
	}
	if after.MemoryBytes > before.MemoryBytes {
		result.MemoryBytes = after.MemoryBytes - before.MemoryBytes
	}
	if after.StorageBytes > before.StorageBytes {
		result.StorageBytes = after.StorageBytes - before.StorageBytes
	}
	if after.NICs > before.NICs {
		result.NICs = after.NICs - before.NICs
	}
	return result
}

// Submit persists the already confirmed plan as one idempotent Operation.
func (service *ConfigurationService) Submit(ctx context.Context, principal domain.AuthPrincipal, request ServerActionRequest, change domain.ServerConfigurationChange) (domain.Operation, bool, error) {
	if change.Desired.Validate() != nil || change.CurrentRevision == "" ||
		change.CurrentProviderRevision == "" || change.PlanDigest == "" {
		return domain.Operation{}, false, fmt.Errorf("%w: confirmed configuration plan is invalid", ErrValidation)
	}
	facts, err := service.repository.ServerAccessFacts(ctx, request.ServerID, service.now().UTC(), principal)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if facts.Binding == nil || (facts.Binding.PVE == nil) == (facts.Binding.Native == nil) {
		return domain.Operation{}, false, ErrCapabilityMissing
	}
	// Native saving is authorized and validated against the database in the
	// same transaction that writes the target. It makes no Node call.
	if facts.Binding.PVE != nil {
		target := nodeproto.ServerTarget{ServerID: request.ServerID, IncarnationID: facts.Binding.IncarnationID, PVE: facts.Binding.PVE}
		current, err := service.Current(ctx, principal, request.ServerID)
		if err != nil {
			return domain.Operation{}, false, err
		}
		if current.Revision != change.CurrentRevision || current.ProviderRevision != change.CurrentProviderRevision {
			return domain.Operation{}, false, ErrConfigChanged
		}
		digest, err := configurationPlanDigest(target, change.CurrentRevision, change.CurrentProviderRevision, current.Current, change.Desired)
		if err != nil || digest != change.PlanDigest {
			return domain.Operation{}, false, ErrConfigChanged
		}
	}
	raw, err := json.Marshal(change)
	if err != nil {
		return domain.Operation{}, false, err
	}
	request.Action = domain.ActionServerConfigure
	request.Input = raw
	return service.servers.SubmitAction(ctx, principal, request)
}

func configurationPlanDigest(target nodeproto.ServerTarget, revision, providerRevision string,
	current, desired domain.ServerConfigurationValue) (string, error) {
	if target.Native != nil {
		if current.Native == nil || desired.Native == nil {
			return "", fmt.Errorf("Native configuration body is required")
		}
		return nodeproto.NativeConfigurationPlanDigest(target, revision, providerRevision,
			*current.Native, *desired.Native)
	}
	if current.PVE == nil || desired.PVE == nil || revision != providerRevision {
		return "", fmt.Errorf("PVE configuration body is required")
	}
	return nodeproto.PVEConfigurationPlanDigest(target, revision, *desired.PVE)
}

// SavedConfigurationChanges describes a database target that has not yet been
// applied by a management start or restart.
func SavedConfigurationChanges(before, after domain.NativeConfig) []domain.ConfigurationChange {
	return configurationChanges(domain.ServerConfigurationValue{Native: &before}, domain.ServerConfigurationValue{Native: &after}, domain.PowerStateRunning)
}

func configurationChanges(before, after domain.ServerConfigurationValue,
	power domain.PowerState) []domain.ConfigurationChange {
	changes := make([]domain.ConfigurationChange, 0, 8)
	effect := domain.ConfigurationEffectRebootRequired
	if power == domain.PowerStateStopped {
		effect = domain.ConfigurationEffectLive
	}
	add := func(field string, old, next any, fieldEffect domain.ConfigurationEffect, changed bool) {
		if changed {
			changes = append(changes, domain.ConfigurationChange{Field: field, Before: old, After: next, Effect: fieldEffect})
		}
	}
	switch before.Kind() {
	case domain.ServerKindPVEQEMU:
		old, next := before.PVE.PVEQEMU.QEMU, after.PVE.PVEQEMU.QEMU
		add("name", before.PVE.Name, after.PVE.Name, domain.ConfigurationEffectLive, before.PVE.Name != after.PVE.Name)
		add("description", old.Description, next.Description, domain.ConfigurationEffectLive, old.Description != next.Description)
		add("tags", old.Tags, next.Tags, domain.ConfigurationEffectLive, !sameTags(old.Tags, next.Tags))
		add("vcpus", old.VCPUs, next.VCPUs, effect, old.VCPUs != next.VCPUs)
		add("memory_bytes", old.MemoryBytes, next.MemoryBytes, effect, old.MemoryBytes != next.MemoryBytes)
		add("cpu_type", old.CPUType, next.CPUType, effect, old.CPUType != next.CPUType)
		add("on_boot", old.OnBoot, next.OnBoot, domain.ConfigurationEffectLive, old.OnBoot != next.OnBoot)
		add("guest_agent", old.GuestAgent, next.GuestAgent, effect, old.GuestAgent != next.GuestAgent)
	case domain.ServerKindPVELXC:
		old, next := before.PVE.PVELXC, after.PVE.PVELXC
		add("hostname", before.PVE.Name, after.PVE.Name, domain.ConfigurationEffectLive, before.PVE.Name != after.PVE.Name)
		add("description", old.Description, next.Description, domain.ConfigurationEffectLive, old.Description != next.Description)
		add("tags", old.Tags, next.Tags, domain.ConfigurationEffectLive, !sameTags(old.Tags, next.Tags))
		add("cores", old.Cores, next.Cores, effect, old.Cores != next.Cores)
		add("memory_bytes", old.MemoryBytes, next.MemoryBytes, effect, old.MemoryBytes != next.MemoryBytes)
		add("swap_bytes", old.SwapBytes, next.SwapBytes, effect, old.SwapBytes != next.SwapBytes)
		add("on_boot", old.OnBoot, next.OnBoot, domain.ConfigurationEffectLive, old.OnBoot != next.OnBoot)
	case domain.ServerKindNativeQEMU:
		old, next := before.Native, after.Native
		add("name", old.Name, next.Name, domain.ConfigurationEffectStopRequired, old.Name != next.Name)
		add("description", old.Description, next.Description, domain.ConfigurationEffectLive, old.Description != next.Description)
		add("tags", old.Tags, next.Tags, domain.ConfigurationEffectLive, !sameTags(old.Tags, next.Tags))
		add("vcpus", old.Resources.VCPUs, next.Resources.VCPUs, effect, old.Resources.VCPUs != next.Resources.VCPUs)
		add("memory_bytes", old.Resources.MemoryBytes, next.Resources.MemoryBytes, effect, old.Resources.MemoryBytes != next.Resources.MemoryBytes)
		oldCPUType, nextCPUType := old.CPU.Model, next.CPU.Model
		if old.CPU.Mode == "host-passthrough" {
			oldCPUType = "host"
		}
		if next.CPU.Mode == "host-passthrough" {
			nextCPUType = "host"
		}
		add("cpu_type", oldCPUType, nextCPUType, domain.ConfigurationEffectStopRequired, oldCPUType != nextCPUType)
		add("firmware", old.Firmware.Type, next.Firmware.Type, domain.ConfigurationEffectStopRequired, old.Firmware.Type != next.Firmware.Type)
		add("boot_order", old.Boot.Order, next.Boot.Order, effect, !slices.Equal(old.Boot.Order, next.Boot.Order))
		add("on_boot", old.OnBoot, next.OnBoot, domain.ConfigurationEffectLive, old.OnBoot != next.OnBoot)
		add("guest_agent", old.GuestAgent.Enabled, next.GuestAgent.Enabled, effect, old.GuestAgent.Enabled != next.GuestAgent.Enabled)
	}
	return changes
}

func sameTags(left, right []string) bool {
	left = slices.Clone(left)
	right = slices.Clone(right)
	slices.Sort(left)
	slices.Sort(right)
	return slices.Equal(left, right)
}

func configurationEffectRank(effect domain.ConfigurationEffect) int {
	switch effect {
	case domain.ConfigurationEffectStopRequired:
		return 3
	case domain.ConfigurationEffectRebootRequired:
		return 2
	default:
		return 1
	}
}
