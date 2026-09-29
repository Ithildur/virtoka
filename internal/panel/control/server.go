package control

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/netip"
	"time"
	"unicode/utf8"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

const (
	maximumIdempotencyKeyBytes = 256
	dangerousReauthWindow      = 10 * time.Minute
)

// ServerRepository is the narrow persistence contract required by ServerService.
type ServerRepository interface {
	GetServer(context.Context, domain.ServerID) (domain.Server, error)
	GetServerSummary(context.Context, domain.ServerID) (domain.ServerSummary, error)
	UserCanReadServer(context.Context, domain.ServerID, domain.UserID, time.Time) (bool, error)
	ServerAccessFacts(context.Context, domain.ServerID, time.Time, domain.AuthPrincipal) (domain.ServerAccessFacts, error)
	CreateOperation(context.Context, domain.OperationCreate) (domain.Operation, bool, error)
	FindOperation(context.Context, domain.AuthPrincipal, domain.OperationIdempotency, json.RawMessage) (domain.Operation, bool, error)
	CreateReinstallIntent(context.Context, domain.OperationCreate,
		time.Time, store.ReinstallOptions) (domain.Operation, bool, error)
	CreateRescueEnterIntent(context.Context, domain.OperationCreate, time.Time) (domain.Operation, bool, error)
	CreateRescueExitIntent(context.Context, domain.OperationCreate) (domain.Operation, bool, error)
	CreateMigrationIntent(context.Context, domain.OperationCreate,
		time.Time) (domain.Operation, bool, error)
	CreateMigrationFinish(context.Context, domain.ServerID,
		domain.OperationCreate) (domain.Operation, bool, error)
	CreatePVERebindIntent(context.Context, domain.OperationCreate,
		time.Time) (domain.Operation, bool, error)
	CreateConfigurationIntent(context.Context, domain.OperationCreate,
		domain.ResourceLimits, time.Time, store.NativeConfigRolloutCreate) (domain.Operation, bool, error)
	CreatePasswordResetIntent(context.Context, domain.OperationCreate,
		string, bool, []byte, bool, time.Time) (domain.Operation, bool, error)
	RevealServerCredential(context.Context, domain.ServerID, uint64, domain.UserID,
		domain.OperationID, domain.PrincipalRef, string) (domain.ServerCredential, []byte, error)
	CreateVolumeGrowthIntent(context.Context, domain.OperationCreate,
		string, domain.Bytes) (domain.Operation, bool, error)
	CreateVolumeChangeIntent(context.Context, domain.OperationCreate,
		domain.ChangeVolumeIntent) (domain.Operation, bool, error)
	CreateNICChangeIntent(context.Context, domain.OperationCreate,
		domain.ChangeNICIntent) (domain.Operation, bool, error)
	CreateMediaMountIntent(context.Context, domain.OperationCreate,
		domain.ImageRevisionID, uint8) (domain.Operation, bool, error)
	CreateMediaEjectIntent(context.Context, domain.OperationCreate,
		string) (domain.Operation, bool, error)
	CreateBackupIntent(context.Context, domain.OperationCreate,
		domain.CreateBackupIntent) (domain.Operation, bool, error)
	CreateBackupRestoreIntent(context.Context, domain.OperationCreate, domain.BackupID,
		string, domain.BackupRestorePolicy, bool) (domain.Operation, bool, error)
	CreateBackupDeleteIntent(context.Context, store.BackupDeleteCreate) (domain.Operation, bool, error)
}

// ServerService applies authorization before writing durable side effects.
type ServerService struct {
	repository ServerRepository
	now        func() time.Time
}

// NewServerService constructs the Provider-neutral Server application service.
func NewServerService(repository ServerRepository) (*ServerService, error) {
	if repository == nil {
		return nil, fmt.Errorf("Server repository is required")
	}
	return &ServerService{repository: repository, now: time.Now}, nil
}

// ServerActionRequest is one idempotent typed action request.
type ServerActionRequest struct {
	// Password is transient reinstall input and never enters the Operation journal.
	Password       []byte
	ServerID       domain.ServerID
	Action         domain.Action
	Input          json.RawMessage
	IdempotencyKey string
	RequestID      string
	// ForceShutdown is selected by administrative batch submission, never by
	// the public single-server action body.
	ForceShutdown bool
	// BillingLifecycle applies WHMCS suspension and termination to a managed service.
	BillingLifecycle bool
	// ConfigurationRollout is set only by the administrative Host-default
	// application service. It never comes from a public generic action body.
	ConfigurationRollout  domain.NativeConfigRevisionID
	ConfigurationContinue domain.Action
}

// PasswordResetRequest carries the caller's transient guest credential or a generation request.
type PasswordResetRequest struct {
	ServerID       domain.ServerID
	Username       string
	Password       []byte
	Generate       bool
	IdempotencyKey string
	RequestID      string
}

// PasswordResetResult includes plaintext only for a newly accepted generated reset.
type PasswordResetResult struct {
	Operation domain.Operation
	Reused    bool
	Password  []byte
}

// MigrationFinishRequest is one explicit confirmation to delete a retained
// migration source endpoint.
type MigrationFinishRequest struct {
	ServerID       domain.ServerID
	IdempotencyKey string
	RequestID      string
}

// FinishMigration creates source cleanup for an authorized administrator or
// operator, authenticated by API token or recent browser session.
func (service *ServerService) FinishMigration(ctx context.Context, actor domain.AuthPrincipal,
	request MigrationFinishRequest) (domain.Operation, bool, error) {
	if request.ServerID == "" || request.IdempotencyKey == "" ||
		len(request.IdempotencyKey) > maximumIdempotencyKeyBytes || request.RequestID == "" ||
		len(request.RequestID) > 128 {
		return domain.Operation{}, false,
			fmt.Errorf("validation_failed: bounded migration completion identities are required")
	}
	now := service.now().UTC()
	if actor.Role != domain.RoleAdministrator && actor.Role != domain.RoleOperator {
		return domain.Operation{}, false, ErrForbidden
	}
	facts, err := service.repository.ServerAccessFacts(ctx, request.ServerID, now, actor)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if err := AuthorizeServer(actor, facts, domain.ActionServerMigrateFinish); err != nil ||
		facts.Migration == nil || (facts.Migration.State != domain.MigrationSourceRetained &&
		facts.Migration.State != domain.MigrationSourceCleaning) {
		return domain.Operation{}, false, ErrForbidden
	}
	if !actor.HasActionAuthentication(now, dangerousReauthWindow) {
		return domain.Operation{}, false, recentAuthenticationError(actor)
	}
	input, err := json.Marshal(struct {
		MigrationOperationID domain.OperationID `json:"migration_operation_id"`
	}{MigrationOperationID: facts.Migration.MigrationOperationID})
	if err != nil {
		return domain.Operation{}, false, err
	}
	keyHash := sha256.Sum256([]byte("virtoka:migration-finish:v1\x00" + request.IdempotencyKey))
	create := domain.OperationCreate{
		Type:          domain.OperationTypeServerMigrateFinish,
		ExpectedOwner: facts.OwnerID,
		Actor:         domain.PrincipalRef{Kind: actor.Kind, ID: actor.ID, Role: actor.Role},
		Input:         input,
		Idempotency: domain.OperationIdempotency{Method: "POST",
			ResourceScope: "/api/v1/servers/" + string(request.ServerID) + "/migration-completions",
			KeyHash:       keyHash, ExpiresAt: now.Add(30 * 24 * time.Hour)},
		RequestID: request.RequestID,
	}
	return service.repository.CreateMigrationFinish(ctx, request.ServerID, create)
}

// RevealCredential returns the latest retained password only to the
// current Owner authenticated by API token or recent browser session.
func (service *ServerService) RevealCredential(ctx context.Context, principal domain.AuthPrincipal,
	serverID domain.ServerID, requestID string) (domain.ServerCredential, []byte, error) {
	if serverID == "" || requestID == "" || len(requestID) > 128 {
		return domain.ServerCredential{}, nil, ErrForbidden
	}
	facts, err := service.repository.ServerAccessFacts(ctx, serverID, service.now().UTC(), principal)
	if err != nil {
		return domain.ServerCredential{}, nil, err
	}
	if facts.Binding == nil || AuthorizeServer(principal, facts, domain.ActionServerCredentialRead) != nil {
		return domain.ServerCredential{}, nil, ErrForbidden
	}
	if !principal.HasActionAuthentication(service.now().UTC(), dangerousReauthWindow) {
		return domain.ServerCredential{}, nil, recentAuthenticationError(principal)
	}
	return service.repository.RevealServerCredential(ctx, serverID, facts.Binding.Generation,
		facts.OwnerID, "", principalRef(principal), requestID)
}

// VolumeGrowthRequest selects one platform Volume and a final capacity.
type VolumeGrowthRequest struct {
	ServerID       domain.ServerID
	VolumeID       string
	RequestedSize  domain.Bytes
	IdempotencyKey string
	RequestID      string
}

// VolumeChangeRequest selects one platform-managed data-disk transition.
type VolumeChangeRequest struct {
	ServerID       domain.ServerID
	Change         domain.VolumeChange
	VolumeID       string
	Storage        domain.StorageRef
	SizeBytes      domain.Bytes
	DeleteMode     domain.VolumeDeleteMode
	IdempotencyKey string
	RequestID      string
}

// NICChangeRequest selects a platform Network and bounded attachment policy.
// Readdressing replaces selected address families without replacing the NIC.
type NICChangeRequest struct {
	ServerID               domain.ServerID
	Change                 domain.NICChange
	NICID                  domain.NICID
	NetworkID              domain.NetworkID
	IPv4PrefixID           string
	IPv6PrefixID           string
	IPv6DelegationPrefixID string
	AssignmentID           string
	IPv4BlockAllocationID  string
	IPv4UnitPrefix         string
	Firewall               bool
	IdempotencyKey         string
	RequestID              string
}

// MediaMountRequest selects one immutable catalog ISO revision and slot.
type MediaMountRequest struct {
	ServerID        domain.ServerID
	ImageRevisionID domain.ImageRevisionID
	Slot            uint8
	IdempotencyKey  string
	RequestID       string
}

// MediaEjectRequest selects one current platform media assignment.
type MediaEjectRequest struct {
	ServerID       domain.ServerID
	AssignmentID   string
	IdempotencyKey string
	RequestID      string
}

// BackupCreateRequest selects one current-Host repository; no path or
// repository credential crosses the public API.
type BackupCreateRequest struct {
	ServerID       domain.ServerID
	RepositoryID   domain.BackupRepositoryID
	IdempotencyKey string
	RequestID      string
}

// BackupRestoreRequest selects one immutable backup and one exact stopped
// Provider revision. The replacement policy is explicit and non-extensible.
type BackupRestoreRequest struct {
	ServerID                 domain.ServerID
	BackupID                 domain.BackupID
	ExpectedRevision         string
	OverwritePolicy          domain.BackupRestorePolicy
	StartAfterRestore        bool
	DestinationStoragePoolID domain.StoragePoolID
	IdempotencyKey           string
	RequestID                string
}

// BackupDeleteRequest selects one verified backup. Backend object identity is
// derived exclusively from the stored manifest.
type BackupDeleteRequest struct {
	ServerID       domain.ServerID
	BackupID       domain.BackupID
	IdempotencyKey string
	RequestID      string
}

// RebindRequest accepts one exact drift inventory projection as the Server's
// new PVE Host placement.
type RebindRequest struct {
	ServerID           domain.ServerID
	InventoryID        string
	ExpectedGeneration uint64
	IdempotencyKey     string
	RequestID          string
}

// SubmitRebind is an administrative identity repair, not a user self-service
// action. The store independently verifies Binding, digest, topology, and every
// current commercial/resource invariant.
func (service *ServerService) SubmitRebind(ctx context.Context, principal domain.AuthPrincipal,
	request RebindRequest) (domain.Operation, bool, error) {
	if err := requireManagement(principal, "servers:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
		return domain.Operation{}, false, err
	}
	if request.ServerID == "" || request.InventoryID == "" || request.ExpectedGeneration == 0 ||
		request.ExpectedGeneration == ^uint64(0) || request.RequestID == "" || request.IdempotencyKey == "" ||
		len(request.IdempotencyKey) > maximumIdempotencyKeyBytes {
		return domain.Operation{}, false, fmt.Errorf("validation_failed: Server, drift inventory, current generation, request ID, and idempotency key are required")
	}
	selected := domain.RebindServerIntent{InventoryID: request.InventoryID,
		ExpectedGeneration: request.ExpectedGeneration}
	input, err := json.Marshal(selected)
	if err != nil {
		return domain.Operation{}, false, err
	}
	now := service.now().UTC()
	keyHash := sha256.Sum256(append([]byte("virtoka:server-rebind-idempotency:v1\x00"),
		[]byte(request.IdempotencyKey)...))
	serverResource := domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(request.ServerID)}
	create := domain.OperationCreate{
		Type:  domain.OperationTypeServerRebind,
		Actor: domain.PrincipalRef{Kind: principal.Kind, ID: principal.ID, Role: principal.Role},
		Input: input, BindingGeneration: request.ExpectedGeneration + 1,
		Resources:           []domain.ResourceRef{serverResource},
		Locks:               []domain.OperationLock{{Resource: serverResource, Generation: request.ExpectedGeneration + 1}},
		CancellationAllowed: false, RetryAllowed: false,
		Idempotency: domain.OperationIdempotency{Method: "POST",
			ResourceScope: "/api/v1/servers/" + string(request.ServerID) + "/rebinds",
			KeyHash:       keyHash, ExpiresAt: now.Add(7 * 24 * time.Hour)},
		RequestID: request.RequestID,
	}
	return service.repository.CreatePVERebindIntent(ctx, create, now.Add(-2*time.Minute))
}

// SubmitBackupCreate authorizes current ownership/policy/capability and
// atomically reserves the immutable repository object.
func (service *ServerService) SubmitBackupCreate(ctx context.Context, principal domain.AuthPrincipal,
	request BackupCreateRequest) (domain.Operation, bool, error) {
	return service.submitBackupCreate(ctx, principal, request, "")
}

func (service *ServerService) submitBackupCreate(ctx context.Context, principal domain.AuthPrincipal,
	request BackupCreateRequest, retryOf domain.OperationID) (domain.Operation, bool, error) {
	if request.ServerID == "" || request.RepositoryID == "" || request.RequestID == "" ||
		request.IdempotencyKey == "" || len(request.IdempotencyKey) > maximumIdempotencyKeyBytes {
		return domain.Operation{}, false, fmt.Errorf("validation_failed: Server, repository, request ID, and idempotency key are required")
	}
	now := service.now().UTC()
	requested, err := json.Marshal(struct {
		RepositoryID domain.BackupRepositoryID `json:"repository_id"`
	}{request.RepositoryID})
	if err != nil {
		return domain.Operation{}, false, err
	}
	keyHash := sha256.Sum256(append([]byte("virtoka:backup-create-idempotency:v1\x00"), []byte(request.IdempotencyKey)...))
	idempotency := domain.OperationIdempotency{Method: "POST",
		ResourceScope: "/api/v1/servers/" + string(request.ServerID) + "/backups",
		KeyHash:       keyHash, ExpiresAt: now.Add(7 * 24 * time.Hour)}
	if retryOf != "" {
		idempotency.ResourceScope = "/api/v1/operations/" + string(retryOf) + "/retry"
	}
	if operation, found, err := service.acceptedOperation(ctx, principal, request.ServerID, idempotency, requested); found || err != nil {
		return operation, found, err
	}
	facts, err := service.repository.ServerAccessFacts(ctx, request.ServerID, now, principal)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if err := AuthorizeServer(principal, facts, domain.ActionBackupCreate); err != nil || facts.Binding == nil {
		return domain.Operation{}, false, ErrForbidden
	}
	policy := facts.BackupPlanRevision.Policy
	intent := domain.CreateBackupIntent{RepositoryID: request.RepositoryID,
		DesiredConsistency: policy.Consistency, ConsistencyFailure: policy.ConsistencyFailure,
		Execution: policy.Execution, ForcedFullHours: policy.Schedule.ForcedFullIntervalHours}
	input, err := json.Marshal(intent)
	if err != nil {
		return domain.Operation{}, false, err
	}
	serverResource := domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(request.ServerID)}
	create := domain.OperationCreate{
		Type:          domain.OperationTypeBackupCreate,
		ExpectedOwner: facts.OwnerID,
		Actor:         domain.PrincipalRef{Kind: principal.Kind, ID: principal.ID, Role: principal.Role},
		Input:         input, IdempotencyInput: requested, RetryOf: retryOf, BindingGeneration: facts.Binding.Generation,
		Resources: []domain.ResourceRef{serverResource,
			{Kind: domain.ResourceKindProvider, ID: string(facts.Binding.ProviderID)},
			{Kind: domain.ResourceKindHost, ID: fmt.Sprint(facts.Binding.HostID)}},
		Locks:               []domain.OperationLock{{Resource: serverResource, Generation: facts.Binding.Generation}},
		CancellationAllowed: false, RetryAllowed: true,
		Idempotency: idempotency,
		RequestID:   request.RequestID,
	}
	return service.repository.CreateBackupIntent(ctx, create, intent)
}

// SubmitBackupRestore requires recent browser authentication and records an
// overwrite plan for the current disks at the confirmed stopped revision.
func (service *ServerService) SubmitBackupRestore(ctx context.Context, principal domain.AuthPrincipal,
	request BackupRestoreRequest) (domain.Operation, bool, error) {
	if principal.Role != domain.RoleAdministrator && principal.Role != domain.RoleOperator {
		return domain.Operation{}, false, ErrForbidden
	}
	if request.ServerID == "" || request.BackupID == "" || request.ExpectedRevision == "" ||
		len(request.ExpectedRevision) > 128 || request.OverwritePolicy != domain.BackupRestoreReplaceAll ||
		request.RequestID == "" || request.IdempotencyKey == "" ||
		len(request.IdempotencyKey) > maximumIdempotencyKeyBytes {
		return domain.Operation{}, false, fmt.Errorf("validation_failed: Backup, stopped revision, replace_all policy, request ID, and idempotency key are required")
	}
	now := service.now().UTC()
	intent := domain.RestoreBackupIntent{BackupID: request.BackupID,
		ExpectedRevision: request.ExpectedRevision, OverwritePolicy: request.OverwritePolicy,
		StartAfterRestore: request.StartAfterRestore, DestinationStoragePoolID: request.DestinationStoragePoolID}
	input, err := json.Marshal(intent)
	if err != nil {
		return domain.Operation{}, false, err
	}
	idempotency := domain.OperationIdempotency{Method: "POST",
		ResourceScope: "/api/v1/servers/" + string(request.ServerID) + "/backups/" + string(request.BackupID) + "/restore",
		KeyHash:       sha256.Sum256(append([]byte("virtoka:backup-restore-idempotency:v1\x00"), []byte(request.IdempotencyKey)...)),
		ExpiresAt:     now.Add(7 * 24 * time.Hour)}
	if operation, found, err := service.acceptedOperation(ctx, principal, request.ServerID, idempotency, input); found || err != nil {
		return operation, found, err
	}
	facts, err := service.repository.ServerAccessFacts(ctx, request.ServerID, now, principal)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if err := AuthorizeServer(principal, facts, domain.ActionBackupRestore); err != nil ||
		facts.Binding == nil || facts.Observed == nil || facts.Observed.Power != domain.PowerStateStopped ||
		facts.Observed.Stale || facts.Observed.BindingGeneration != facts.Binding.Generation ||
		facts.Binding.Generation == ^uint64(0) {
		return domain.Operation{}, false, ErrForbidden
	}
	if !principal.HasActionAuthentication(now, dangerousReauthWindow) {
		return domain.Operation{}, false, recentAuthenticationError(principal)
	}
	serverResource := domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(request.ServerID)}
	create := domain.OperationCreate{
		Type:          domain.OperationTypeBackupRestore,
		ExpectedOwner: facts.OwnerID,
		Actor:         domain.PrincipalRef{Kind: principal.Kind, ID: principal.ID, Role: principal.Role},
		Input:         input, BindingGeneration: facts.Binding.Generation,
		Resources: []domain.ResourceRef{serverResource,
			{Kind: domain.ResourceKindProvider, ID: string(facts.Binding.ProviderID)},
			{Kind: domain.ResourceKindHost, ID: fmt.Sprint(facts.Binding.HostID)},
			{Kind: domain.ResourceKindBackup, ID: string(request.BackupID)}},
		Locks:               []domain.OperationLock{{Resource: serverResource, Generation: facts.Binding.Generation}},
		CancellationAllowed: false, RetryAllowed: false,
		Idempotency: idempotency,
		RequestID:   request.RequestID,
	}
	return service.repository.CreateBackupRestoreIntent(ctx, create, request.BackupID,
		request.ExpectedRevision, request.OverwritePolicy, request.StartAfterRestore)
}

// SubmitBackupDelete applies current VM policy, or management authorization for
// a deleted VM, before locking the immutable backup manifest for deletion.
func (service *ServerService) SubmitBackupDelete(ctx context.Context, principal domain.AuthPrincipal,
	request BackupDeleteRequest) (domain.Operation, bool, error) {
	if request.ServerID == "" || request.BackupID == "" || request.RequestID == "" ||
		request.IdempotencyKey == "" || len(request.IdempotencyKey) > maximumIdempotencyKeyBytes {
		return domain.Operation{}, false, fmt.Errorf("validation_failed: Server, Backup, request ID, and idempotency key are required")
	}
	now := service.now().UTC()
	keyHash := sha256.Sum256(append([]byte("virtoka:backup-delete-idempotency:v1\x00"),
		[]byte(request.IdempotencyKey)...))
	idempotency := domain.OperationIdempotency{
		Method: "DELETE", ResourceScope: "/api/v1/servers/" + string(request.ServerID) + "/backups/" + string(request.BackupID),
		KeyHash: keyHash, ExpiresAt: now.Add(7 * 24 * time.Hour)}
	input, err := json.Marshal(domain.DeleteBackupIntent{BackupID: request.BackupID})
	if err != nil {
		return domain.Operation{}, false, err
	}
	create := store.BackupDeleteCreate{
		ServerID: request.ServerID, BackupID: request.BackupID,
		Actor:     domain.PrincipalRef{Kind: principal.Kind, ID: principal.ID, Role: principal.Role},
		RequestID: request.RequestID, Idempotency: idempotency,
	}
	if operation, found, err := service.acceptedOperation(ctx, principal, request.ServerID, idempotency, input); found || err != nil {
		return operation, found, err
	}
	if principal.Role == domain.RoleAdministrator || principal.Role == domain.RoleOperator {
		server, err := service.repository.GetServer(ctx, request.ServerID)
		if err != nil {
			return domain.Operation{}, false, err
		}
		if server.Lifecycle == domain.ServerLifecycleDeleted {
			// Management access to retained backups is independent of the closed Owner interval.
			return service.repository.CreateBackupDeleteIntent(ctx, create)
		}
	}
	facts, err := service.repository.ServerAccessFacts(ctx, request.ServerID, now, principal)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if err := AuthorizeServer(principal, facts, domain.ActionBackupDelete); err != nil {
		return domain.Operation{}, false, err
	}
	create.ExpectedOwner = facts.OwnerID
	return service.repository.CreateBackupDeleteIntent(ctx, create)
}

// SubmitVolumeGrowth reserves entitlement and pool capacity before dispatch.
func (service *ServerService) SubmitVolumeGrowth(ctx context.Context, principal domain.AuthPrincipal,
	request VolumeGrowthRequest) (domain.Operation, bool, error) {
	if request.VolumeID == "" || len(request.VolumeID) > 128 || request.RequestedSize < 1<<20 ||
		request.RequestedSize > 1<<50 || uint64(request.RequestedSize)%(1<<20) != 0 {
		return domain.Operation{}, false, fmt.Errorf("validation_failed: Volume and MiB-aligned final size are required")
	}
	input := domain.GrowVolumeIntent{VolumeID: request.VolumeID, RequestedSize: request.RequestedSize}
	encoded, err := json.Marshal(input)
	if err != nil {
		return domain.Operation{}, false, err
	}
	create, existing, err := service.resourceMutation(ctx, principal, request.ServerID,
		domain.ActionServerVolumeGrow, domain.OperationTypeServerVolumeGrow,
		"POST", "/api/v1/servers/"+string(request.ServerID)+"/volumes/"+request.VolumeID+"/growths",
		request.IdempotencyKey, request.RequestID, encoded,
		domain.ResourceRef{Kind: domain.ResourceKindVolume, ID: request.VolumeID})
	if err != nil {
		return domain.Operation{}, false, err
	}
	if existing != nil {
		return *existing, true, nil
	}
	return service.repository.CreateVolumeGrowthIntent(ctx, create, request.VolumeID, request.RequestedSize)
}

// SubmitVolumeChange authorizes and records one stopped-instance data-disk transition.
func (service *ServerService) SubmitVolumeChange(ctx context.Context, principal domain.AuthPrincipal,
	request VolumeChangeRequest) (domain.Operation, bool, error) {
	if request.ServerID == "" || request.IdempotencyKey == "" || request.RequestID == "" ||
		len(request.IdempotencyKey) > maximumIdempotencyKeyBytes {
		return domain.Operation{}, false, fmt.Errorf("validation_failed: Server, request ID, and idempotency key are required")
	}
	intent := domain.ChangeVolumeIntent{Change: request.Change, VolumeID: request.VolumeID,
		Storage: request.Storage, SizeBytes: request.SizeBytes, DeleteMode: request.DeleteMode}
	var action domain.Action
	method, scope := "POST", "/api/v1/servers/"+string(request.ServerID)+"/volumes"
	resource := domain.ResourceRef{Kind: domain.ResourceKindVolume, ID: request.VolumeID}
	switch request.Change {
	case domain.VolumeCreateAttach:
		action = domain.ActionServerVolumeCreate
		if request.VolumeID != "" || request.Storage.Validate() != nil || request.SizeBytes < 1<<20 ||
			request.SizeBytes > 1<<50 || uint64(request.SizeBytes)%(1<<20) != 0 || request.DeleteMode != "" {
			return domain.Operation{}, false, fmt.Errorf("validation_failed: storage target and MiB-aligned size are required")
		}
		resource = domain.ResourceRef{Kind: domain.ResourceKindStorageLocation, ID: string(request.Storage.LocationID)}
		if request.Storage.PoolID != "" {
			resource = domain.ResourceRef{Kind: domain.ResourceKindStoragePool, ID: string(request.Storage.PoolID)}
		}
	case domain.VolumeAttach:
		if request.DeleteMode != "" {
			return domain.Operation{}, false, fmt.Errorf("validation_failed: delete mode is only valid for Volume deletion")
		}
		action, scope = domain.ActionServerVolumeAttach, scope+"/"+request.VolumeID+"/attachments"
	case domain.VolumeDetach:
		if request.DeleteMode != "" {
			return domain.Operation{}, false, fmt.Errorf("validation_failed: delete mode is only valid for Volume deletion")
		}
		action, method, scope = domain.ActionServerVolumeDetach, "DELETE", scope+"/"+request.VolumeID+"/attachment"
	case domain.VolumeDelete:
		if request.DeleteMode.Validate() != nil {
			return domain.Operation{}, false, fmt.Errorf("validation_failed: Volume delete mode is required")
		}
		action, method, scope = domain.ActionServerVolumeDelete, "DELETE", scope+"/"+request.VolumeID
	default:
		return domain.Operation{}, false, fmt.Errorf("validation_failed: Volume change is invalid")
	}
	if request.Change != domain.VolumeCreateAttach && (request.VolumeID == "" || len(request.VolumeID) > 160 ||
		request.Storage != (domain.StorageRef{}) || request.SizeBytes != 0) {
		return domain.Operation{}, false, fmt.Errorf("validation_failed: existing Volume identity is invalid")
	}
	encoded, err := json.Marshal(intent)
	if err != nil {
		return domain.Operation{}, false, err
	}
	create, existing, err := service.resourceMutation(ctx, principal, request.ServerID, action,
		domain.OperationTypeServerVolumeChange, method, scope, request.IdempotencyKey,
		request.RequestID, encoded, resource)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if request.Change == domain.VolumeDelete && !principal.HasActionAuthentication(service.now().UTC(), dangerousReauthWindow) {
		return domain.Operation{}, false, recentAuthenticationError(principal)
	}
	if existing != nil {
		return *existing, true, nil
	}
	return service.repository.CreateVolumeChangeIntent(ctx, create, intent)
}

// SubmitNICChange authorizes one stopped-instance attachment transition.
func (service *ServerService) SubmitNICChange(ctx context.Context, principal domain.AuthPrincipal,
	request NICChangeRequest) (domain.Operation, bool, error) {
	if request.ServerID == "" || request.IdempotencyKey == "" || request.RequestID == "" ||
		len(request.IdempotencyKey) > maximumIdempotencyKeyBytes {
		return domain.Operation{}, false, fmt.Errorf("validation_failed: bounded NIC change fields are required")
	}
	intent := domain.ChangeNICIntent{Change: request.Change, NICID: request.NICID,
		NetworkID: request.NetworkID, IPv4PrefixID: request.IPv4PrefixID,
		IPv6PrefixID: request.IPv6PrefixID, IPv6DelegationPrefixID: request.IPv6DelegationPrefixID,
		AssignmentID: request.AssignmentID, IPv4BlockAllocationID: request.IPv4BlockAllocationID,
		IPv4UnitPrefix:  request.IPv4UnitPrefix,
		FirewallEnabled: request.Firewall}
	var action domain.Action
	method, scope := "POST", "/api/v1/servers/"+string(request.ServerID)+"/network-interfaces"
	resource := domain.ResourceRef{Kind: domain.ResourceKindNetwork, ID: string(request.NetworkID)}
	switch request.Change {
	case domain.NICCreate:
		action = domain.ActionServerNICCreate
		if request.NICID != "" || request.NetworkID == "" {
			return domain.Operation{}, false, fmt.Errorf("validation_failed: new NIC requires a Network and no NIC ID")
		}
		if request.IPv6DelegationPrefixID != "" && request.IPv6PrefixID == "" {
			return domain.Operation{}, false, fmt.Errorf("validation_failed: IPv6 prefix delegation requires an IPv6 next-hop Prefix")
		}
	case domain.NICUpdate:
		action, method, scope = domain.ActionServerNICUpdate, "PATCH", scope+"/"+string(request.NICID)
		resource = domain.ResourceRef{Kind: domain.ResourceKindNetworkInterface, ID: string(request.NICID)}
	case domain.NICReaddress:
		action, method, scope = domain.ActionServerNICReaddress, "POST",
			scope+"/"+string(request.NICID)+"/address-reassignments"
		resource = domain.ResourceRef{Kind: domain.ResourceKindNetworkInterface, ID: string(request.NICID)}
		if request.NICID == "" || request.NetworkID != "" ||
			request.IPv4PrefixID == "" && request.IPv6PrefixID == "" ||
			request.IPv6DelegationPrefixID != "" {
			return domain.Operation{}, false, fmt.Errorf("validation_failed: NIC and at least one replacement address Prefix are required")
		}
	case domain.NICAddressRelease:
		action, method, scope = domain.ActionServerNICReaddress, "DELETE",
			scope+"/"+string(request.NICID)+"/addresses/"+request.AssignmentID
		resource = domain.ResourceRef{Kind: domain.ResourceKindNetworkInterface, ID: string(request.NICID)}
		if request.NICID == "" || request.AssignmentID == "" || len(request.AssignmentID) > 160 ||
			request.IPv4BlockAllocationID != "" {
			return domain.Operation{}, false, fmt.Errorf("validation_failed: NIC address identity is invalid")
		}
	case domain.NICIPv4BlockRelease:
		action, method, scope = domain.ActionServerNICReaddress, "DELETE",
			scope+"/"+string(request.NICID)+"/ipv4-blocks/"+request.IPv4BlockAllocationID
		resource = domain.ResourceRef{Kind: domain.ResourceKindNetworkInterface, ID: string(request.NICID)}
		if request.NICID == "" || request.IPv4BlockAllocationID == "" ||
			len(request.IPv4BlockAllocationID) > 160 || request.AssignmentID != "" {
			return domain.Operation{}, false, fmt.Errorf("validation_failed: IPv4 block identity is invalid")
		}
		if request.IPv4UnitPrefix != "" {
			prefix, err := netip.ParsePrefix(request.IPv4UnitPrefix)
			if err != nil || !prefix.Addr().Is4() || prefix.Bits() != 24 || prefix != prefix.Masked() {
				return domain.Operation{}, false, fmt.Errorf("%w: a canonical IPv4 /24 prefix is required", store.ErrInvalid)
			}
		}
	case domain.NICDelete:
		action, method, scope = domain.ActionServerNICDelete, "DELETE", scope+"/"+string(request.NICID)
		resource = domain.ResourceRef{Kind: domain.ResourceKindNetworkInterface, ID: string(request.NICID)}
	default:
		return domain.Operation{}, false, fmt.Errorf("validation_failed: NIC change is invalid")
	}
	if request.Change != domain.NICCreate && request.Change != domain.NICReaddress &&
		(request.NICID == "" || request.NetworkID != "" || request.IPv4PrefixID != "" ||
			request.IPv6PrefixID != "" || request.IPv6DelegationPrefixID != "") {
		return domain.Operation{}, false, fmt.Errorf("validation_failed: existing NIC identity is invalid")
	}
	if request.Change != domain.NICAddressRelease && request.Change != domain.NICIPv4BlockRelease &&
		(request.AssignmentID != "" || request.IPv4BlockAllocationID != "") {
		return domain.Operation{}, false, fmt.Errorf("validation_failed: NIC address removal identity is invalid")
	}
	if request.Change != domain.NICIPv4BlockRelease && request.IPv4UnitPrefix != "" {
		return domain.Operation{}, false, fmt.Errorf("%w: IPv4 unit prefix requires block removal", store.ErrInvalid)
	}
	encoded, err := json.Marshal(intent)
	if err != nil {
		return domain.Operation{}, false, err
	}
	create, existing, err := service.resourceMutation(ctx, principal, request.ServerID, action,
		domain.OperationTypeServerNICChange, method, scope, request.IdempotencyKey,
		request.RequestID, encoded, resource)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if existing != nil {
		return *existing, true, nil
	}
	return service.repository.CreateNICChangeIntent(ctx, create, intent)
}

// SubmitMediaMount reserves one slot against an immutable catalog revision.
func (service *ServerService) SubmitMediaMount(ctx context.Context, principal domain.AuthPrincipal,
	request MediaMountRequest) (domain.Operation, bool, error) {
	if request.ImageRevisionID == "" || len(request.ImageRevisionID) > 128 || request.Slot > 3 {
		return domain.Operation{}, false, fmt.Errorf("validation_failed: catalog ISO revision and slot are required")
	}
	input := domain.MountMediaIntent{ImageRevisionID: request.ImageRevisionID, Slot: request.Slot}
	encoded, err := json.Marshal(input)
	if err != nil {
		return domain.Operation{}, false, err
	}
	create, existing, err := service.resourceMutation(ctx, principal, request.ServerID,
		domain.ActionServerMediaMount, domain.OperationTypeServerMediaMount,
		"POST", "/api/v1/servers/"+string(request.ServerID)+"/media-mounts",
		request.IdempotencyKey, request.RequestID, encoded,
		domain.ResourceRef{Kind: domain.ResourceKindImageRevision, ID: string(request.ImageRevisionID)})
	if err != nil {
		return domain.Operation{}, false, err
	}
	if existing != nil {
		return *existing, true, nil
	}
	return service.repository.CreateMediaMountIntent(ctx, create, request.ImageRevisionID, request.Slot)
}

// SubmitMediaEject reserves one exact current assignment for removal.
func (service *ServerService) SubmitMediaEject(ctx context.Context, principal domain.AuthPrincipal,
	request MediaEjectRequest) (domain.Operation, bool, error) {
	if request.AssignmentID == "" || len(request.AssignmentID) > 128 {
		return domain.Operation{}, false, fmt.Errorf("validation_failed: media assignment is required")
	}
	input := domain.EjectMediaIntent{AssignmentID: request.AssignmentID}
	encoded, err := json.Marshal(input)
	if err != nil {
		return domain.Operation{}, false, err
	}
	create, existing, err := service.resourceMutation(ctx, principal, request.ServerID,
		domain.ActionServerMediaEject, domain.OperationTypeServerMediaEject,
		"POST", "/api/v1/servers/"+string(request.ServerID)+"/media/"+request.AssignmentID+"/eject",
		request.IdempotencyKey, request.RequestID, encoded,
		domain.ResourceRef{Kind: domain.ResourceKindMediaAssignment, ID: request.AssignmentID})
	if err != nil {
		return domain.Operation{}, false, err
	}
	if existing != nil {
		return *existing, true, nil
	}
	return service.repository.CreateMediaEjectIntent(ctx, create, request.AssignmentID)
}

func (service *ServerService) resourceMutation(ctx context.Context, principal domain.AuthPrincipal,
	serverID domain.ServerID, action domain.Action, operationType domain.OperationType, method, scope,
	idempotencyKey, requestID string, input json.RawMessage,
	resource domain.ResourceRef) (domain.OperationCreate, *domain.Operation, error) {
	if serverID == "" || requestID == "" || idempotencyKey == "" ||
		len(idempotencyKey) > maximumIdempotencyKeyBytes {
		return domain.OperationCreate{}, nil, fmt.Errorf("validation_failed: Server, request ID, and bounded idempotency key are required")
	}
	now := service.now().UTC()
	idempotency := domain.OperationIdempotency{
		Method: method, ResourceScope: scope,
		KeyHash:   sha256.Sum256(append([]byte("virtoka:resource-mutation-idempotency:v1\x00"), []byte(idempotencyKey)...)),
		ExpiresAt: now.Add(7 * 24 * time.Hour),
	}
	if operation, found, err := service.acceptedOperation(ctx, principal, serverID, idempotency, input); found || err != nil {
		if err != nil {
			return domain.OperationCreate{}, nil, err
		}
		return domain.OperationCreate{}, &operation, nil
	}
	facts, err := service.repository.ServerAccessFacts(ctx, serverID, now, principal)
	if err != nil {
		return domain.OperationCreate{}, nil, err
	}
	if err := AuthorizeServer(principal, facts, action); err != nil || facts.Binding == nil {
		return domain.OperationCreate{}, nil, ErrForbidden
	}
	serverResource := domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(serverID)}
	locks := []domain.OperationLock{{Resource: serverResource, Generation: facts.Binding.Generation}}
	if resource.Kind != domain.ResourceKindImageRevision {
		locks = append(locks, domain.OperationLock{Resource: resource, Generation: facts.Binding.Generation})
	}
	return domain.OperationCreate{
		Type:          operationType,
		ExpectedOwner: facts.OwnerID,
		Actor:         domain.PrincipalRef{Kind: principal.Kind, ID: principal.ID, Role: principal.Role},
		Input:         input, BindingGeneration: facts.Binding.Generation,
		Resources: []domain.ResourceRef{
			serverResource,
			{Kind: domain.ResourceKindProvider, ID: string(facts.Binding.ProviderID)},
			{Kind: domain.ResourceKindHost, ID: fmt.Sprintf("%d", facts.Binding.HostID)},
			resource,
		},
		Locks:       locks,
		Idempotency: idempotency,
		RequestID:   requestID,
	}, nil, nil
}

// SubmitPasswordReset authorizes a freshly observed Server and atomically stores
// encrypted dispatch input. A generated password is returned on first acceptance.
func (service *ServerService) SubmitPasswordReset(ctx context.Context, principal domain.AuthPrincipal,
	request PasswordResetRequest) (PasswordResetResult, error) {
	defer clear(request.Password)
	if request.ServerID == "" || request.RequestID == "" || request.IdempotencyKey == "" ||
		len(request.IdempotencyKey) > maximumIdempotencyKeyBytes || len(request.Username) == 0 ||
		len(request.Username) > 128 || request.Generate == (len(request.Password) != 0) ||
		!request.Generate && (len(request.Password) < 5 || len(request.Password) > 1024 || !utf8.Valid(request.Password)) {
		return PasswordResetResult{}, fmt.Errorf("validation_failed: bounded Server, username, password, request ID, and idempotency key are required")
	}
	for _, character := range request.Username {
		if character < 0x21 || character == 0x7f {
			return PasswordResetResult{}, fmt.Errorf("validation_failed: guest username is invalid")
		}
	}
	now := service.now().UTC()
	intent, err := json.Marshal(domain.PasswordResetIntent{ServerID: request.ServerID, Username: request.Username, Generated: request.Generate})
	if err != nil {
		return PasswordResetResult{}, err
	}
	idempotency := domain.OperationIdempotency{
		Method: "POST", ResourceScope: "/api/v1/servers/" + string(request.ServerID) + "/password-resets",
		KeyHash:   sha256.Sum256(append([]byte("virtoka:password-reset-idempotency:v1\x00"), []byte(request.IdempotencyKey)...)),
		ExpiresAt: now.Add(7 * 24 * time.Hour),
	}
	if operation, found, err := service.acceptedOperation(ctx, principal, request.ServerID, idempotency, intent); found || err != nil {
		return PasswordResetResult{Operation: operation, Reused: found}, err
	}
	facts, err := service.repository.ServerAccessFacts(ctx, request.ServerID, now, principal)
	if err != nil {
		return PasswordResetResult{}, err
	}
	if err := AuthorizeServer(principal, facts, domain.ActionServerPasswordReset); err != nil {
		return PasswordResetResult{}, err
	}
	if facts.Binding == nil {
		return PasswordResetResult{}, ErrForbidden
	}
	if !principal.HasActionAuthentication(now, dangerousReauthWindow) {
		return PasswordResetResult{}, recentAuthenticationError(principal)
	}
	if request.Generate {
		raw := make([]byte, 24)
		if _, err := rand.Read(raw); err != nil {
			return PasswordResetResult{}, fmt.Errorf("generate guest password: %w", err)
		}
		request.Password = base64.RawURLEncoding.AppendEncode(nil, raw)
		clear(raw)
		defer clear(request.Password)
	}
	resources := []domain.ResourceRef{
		{Kind: domain.ResourceKindServer, ID: string(request.ServerID)},
		{Kind: domain.ResourceKindProvider, ID: string(facts.Binding.ProviderID)},
		{Kind: domain.ResourceKindHost, ID: fmt.Sprintf("%d", facts.Binding.HostID)},
	}
	create := domain.OperationCreate{
		Type:              domain.OperationTypeServerPasswordReset,
		ExpectedOwner:     facts.OwnerID,
		Actor:             domain.PrincipalRef{Kind: principal.Kind, ID: principal.ID, Role: principal.Role},
		BindingGeneration: facts.Binding.Generation,
		Resources:         resources,
		Locks: []domain.OperationLock{{
			Resource:   domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(request.ServerID)},
			Generation: facts.Binding.Generation,
		}},
		Idempotency: idempotency,
		RequestID:   request.RequestID,
	}
	operation, reused, err := service.repository.CreatePasswordResetIntent(ctx, create, request.Username, false,
		request.Password, request.Generate, now.Add(10*time.Minute))
	if err != nil {
		return PasswordResetResult{}, err
	}
	result := PasswordResetResult{Operation: operation, Reused: reused}
	if request.Generate && !reused {
		result.Password = bytes.Clone(request.Password)
	}
	return result, nil
}

// SubmitAction authorizes current facts and persists an immutable Operation intent.
func (service *ServerService) SubmitAction(ctx context.Context, principal domain.AuthPrincipal, request ServerActionRequest) (domain.Operation, bool, error) {
	return service.submitAction(ctx, principal, request, "")
}

// RetryAction creates a new intent after re-running every current policy and
// capability check. It never revives the source Operation.
func (service *ServerService) RetryAction(ctx context.Context, principal domain.AuthPrincipal, source domain.Operation, request ServerActionRequest) (domain.Operation, bool, error) {
	if !source.RetryAllowed || source.State != domain.OperationStateFailed && source.State != domain.OperationStateCancelled {
		return domain.Operation{}, false, fmt.Errorf("conflict: Operation is not retryable")
	}
	if source.Type == domain.OperationTypeBackupCreate {
		var intent domain.CreateBackupIntent
		if err := json.Unmarshal(source.Input, &intent); err != nil {
			return domain.Operation{}, false, fmt.Errorf("%w: stored Backup intent is invalid", store.ErrInvalid)
		}
		return service.submitBackupCreate(ctx, principal, BackupCreateRequest{
			ServerID: request.ServerID, RepositoryID: intent.RepositoryID,
			IdempotencyKey: request.IdempotencyKey, RequestID: request.RequestID,
		}, source.ID)
	}
	action, err := actionForOperation(source.Type)
	if err != nil {
		return domain.Operation{}, false, err
	}
	request.Action = action
	if action == domain.ActionServerShutdown || action == domain.ActionServerSuspend {
		var intent domain.LifecycleStopPolicy
		if err := json.Unmarshal(source.Input, &intent); err != nil {
			return domain.Operation{}, false, fmt.Errorf("%w: stored lifecycle stop policy is invalid", store.ErrInvalid)
		}
		request.ForceShutdown = action == domain.ActionServerShutdown && intent.ForceStop
		request.BillingLifecycle = action == domain.ActionServerSuspend && intent.ForceStop
	}
	return service.submitAction(ctx, principal, request, source.ID)
}

func (service *ServerService) submitAction(ctx context.Context, principal domain.AuthPrincipal, request ServerActionRequest, retryOf domain.OperationID) (domain.Operation, bool, error) {
	defer clear(request.Password)
	if request.ServerID == "" || request.RequestID == "" || request.IdempotencyKey == "" ||
		len(request.IdempotencyKey) > maximumIdempotencyKeyBytes {
		return domain.Operation{}, false, fmt.Errorf("validation_failed: Server, request ID, and bounded idempotency key are required")
	}
	now := service.now().UTC()
	var err error
	input := request.Input
	if len(input) == 0 {
		input = json.RawMessage(`{}`)
	}
	if request.ForceShutdown {
		if request.Action != domain.ActionServerShutdown {
			return domain.Operation{}, false, fmt.Errorf("validation_failed: forced shutdown requires a shutdown action")
		}
		if err := requireManagement(principal, "servers:write", domain.RoleAdministrator, domain.RoleOperator); err != nil {
			return domain.Operation{}, false, err
		}
	}
	if request.Action == domain.ActionServerSuspend {
		input, err = json.Marshal(domain.LifecycleStopPolicy{ForceStop: request.BillingLifecycle})
		if err != nil {
			return domain.Operation{}, false, err
		}
	}
	if request.Action == domain.ActionServerShutdown {
		input, err = json.Marshal(domain.LifecycleStopPolicy{ForceStop: request.ForceShutdown})
		if err != nil {
			return domain.Operation{}, false, err
		}
	}
	if len(request.Password) != 0 {
		var selected domain.ReinstallServerIntent
		if request.Action != domain.ActionServerReinstall || json.Unmarshal(input, &selected) != nil ||
			len(request.Password) < 5 || len(request.Password) > 1024 || !utf8.Valid(request.Password) || len(selected.SSHKeyIDs) != 0 {
			return domain.Operation{}, false, fmt.Errorf("validation_failed: invalid reinstall password")
		}
		var err error
		input, err = json.Marshal(struct {
			domain.ReinstallServerIntent
			PasswordProvided bool `json:"password_provided"`
		}{ReinstallServerIntent: selected, PasswordProvided: true})
		if err != nil {
			return domain.Operation{}, false, err
		}
	}
	idempotency := domain.OperationIdempotency{
		Method: "POST", ResourceScope: "/api/v1/servers/" + string(request.ServerID) + "/actions/" + string(request.Action),
		KeyHash:   sha256.Sum256(append([]byte("virtoka:operation-idempotency:v1\x00"), []byte(request.IdempotencyKey)...)),
		ExpiresAt: now.Add(7 * 24 * time.Hour),
	}
	if retryOf != "" {
		idempotency.ResourceScope = "/api/v1/operations/" + string(retryOf) + "/retry"
	}
	idempotencyInput := input
	if request.ConfigurationRollout != "" {
		if err := requireManagement(principal, "servers:write", domain.RoleAdministrator); err != nil {
			return domain.Operation{}, false, err
		}
		if request.ConfigurationContinue == "" {
			idempotency.ResourceScope = "/api/v1/servers/" + string(request.ServerID) + "/native-config-rollouts"
		} else {
			idempotency.ResourceScope = "/api/v1/servers/" + string(request.ServerID) + "/actions/" + string(request.ConfigurationContinue)
			idempotencyInput = json.RawMessage(`{}`)
		}
	}
	if operation, found, err := service.acceptedOperation(ctx, principal, request.ServerID, idempotency, idempotencyInput); found || err != nil {
		return operation, found, err
	}
	facts, err := service.repository.ServerAccessFacts(ctx, request.ServerID, now, principal)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if request.BillingLifecycle {
		if err := requireManagement(principal, "servers:write", domain.RoleAdministrator); err != nil {
			return domain.Operation{}, false, err
		}
	}
	billingTermination := request.BillingLifecycle && request.Action == domain.ActionServerDestroy
	if billingTermination && facts.Server.Suspended {
		// Termination of an unpaid service must not resume it. Other destruction guards still apply.
		facts.Server.Suspended = false
	}
	stopAndLock := request.BillingLifecycle && request.Action == domain.ActionServerSuspend &&
		canMutateServer(principal, facts) && !facts.Server.Suspended && facts.Server.Kind != domain.ServerKindPVELXC &&
		facts.Rescue == nil && facts.Capabilities.Has(domain.CapabilityServerSuspend)
	cancelReservation := billingTermination && facts.InstallationPending && !facts.ActiveOperationLock &&
		facts.Server.Lifecycle == domain.ServerLifecycleProvisioning && facts.Server.AdministrativeState == domain.AdministrativeStateEnabled && !facts.Server.DestructiveLock
	if err := AuthorizeServer(principal, facts, request.Action); err != nil && !stopAndLock && !cancelReservation {
		return domain.Operation{}, false, err
	}
	if facts.Binding == nil && !cancelReservation {
		return domain.Operation{}, false, ErrForbidden
	}
	operationType, cancellable, retryable, err := operationForAction(request.Action)
	if err != nil {
		return domain.Operation{}, false, err
	}
	if dangerousAction(request.Action) && !principal.HasActionAuthentication(now, dangerousReauthWindow) {
		return domain.Operation{}, false, recentAuthenticationError(principal)
	}
	var hostID domain.HostID
	var providerID domain.ProviderID
	var bindingGeneration uint64
	if cancelReservation {
		summary, err := service.repository.GetServerSummary(ctx, request.ServerID)
		if err != nil {
			return domain.Operation{}, false, err
		}
		hostID, providerID = summary.HostID, summary.ProviderID
	} else {
		hostID, providerID, bindingGeneration = facts.Binding.HostID, facts.Binding.ProviderID, facts.Binding.Generation
	}
	resources := []domain.ResourceRef{
		{Kind: domain.ResourceKindServer, ID: string(request.ServerID)},
		{Kind: domain.ResourceKindProvider, ID: string(providerID)},
		{Kind: domain.ResourceKindHost, ID: fmt.Sprintf("%d", hostID)},
	}
	var reinstall domain.ReinstallServerIntent
	var rescue domain.EnterRescueIntent
	var migration domain.MigrateServerIntent
	var configuration domain.ServerConfigurationChange
	var configuredResources domain.ResourceLimits
	if request.Action == domain.ActionServerReinstall {
		if err := json.Unmarshal(input, &reinstall); err != nil || reinstall.ImageID == "" ||
			facts.Binding.Generation == ^uint64(0) {
			return domain.Operation{}, false, fmt.Errorf("validation_failed: a replacement system image is required")
		}
		bindingGeneration++
	} else if request.Action == domain.ActionServerRescueEnter {
		if err := json.Unmarshal(input, &rescue); err != nil || rescue.ImageRevisionID == "" {
			return domain.Operation{}, false, fmt.Errorf("validation_failed: an immutable rescue Image revision is required")
		}
	} else if request.Action == domain.ActionServerRescueExit {
		var empty map[string]any
		if err := json.Unmarshal(input, &empty); err != nil || len(empty) != 0 {
			return domain.Operation{}, false, fmt.Errorf("validation_failed: rescue exit accepts an empty object")
		}
	} else if request.Action == domain.ActionServerMigrate {
		if err := json.Unmarshal(input, &migration); err != nil || migration.TargetHostID <= 0 ||
			migration.ExpectedRevision == "" || facts.Binding.Generation == ^uint64(0) ||
			(migration.Mode != domain.MigrationCold && migration.Mode != domain.MigrationHybrid &&
				migration.Mode != domain.PVEMigrationOffline && migration.Mode != domain.PVEMigrationOnline && migration.Mode != domain.PVEMigrationRestart) {
			return domain.Operation{}, false, fmt.Errorf("validation_failed: target Host, current revision, and explicit migration mode are required")
		}
		bindingGeneration++
	} else if request.Action == domain.ActionServerConfigure {
		if err := json.Unmarshal(input, &configuration); err != nil || configuration.Desired.Validate() != nil {
			return domain.Operation{}, false, fmt.Errorf("validation_failed: confirmed typed configuration is required")
		}
		if request.ConfigurationContinue != "" && request.ConfigurationRollout == "" {
			return domain.Operation{}, false, fmt.Errorf("validation_failed: configuration continuation requires a pending revision")
		}
		configuredResources = configurationResources(configuration.Desired, facts.CurrentResources)
	}
	create := domain.OperationCreate{
		Type:          operationType,
		ExpectedOwner: facts.OwnerID,
		Actor:         domain.PrincipalRef{Kind: principal.Kind, ID: principal.ID, Role: principal.Role},
		Input:         input, BindingGeneration: bindingGeneration,
		Resources: resources,
		Locks: []domain.OperationLock{{
			Resource:   domain.ResourceRef{Kind: domain.ResourceKindServer, ID: string(request.ServerID)},
			Generation: bindingGeneration,
		}},
		RetryOf: retryOf, CancellationAllowed: cancellable || billingTermination, RetryAllowed: retryable, TerminationGrace: billingTermination,
		Idempotency: idempotency,
		RequestID:   request.RequestID,
	}
	if request.Action == domain.ActionServerReinstall {
		options := store.ReinstallOptions{Password: request.Password}
		if facts.Server.Kind == domain.ServerKindPVEQEMU {
			// The start step runs after the reinstall has stopped the guest.
			observed := *facts.Observed
			observed.Power = domain.PowerStateStopped
			facts.Observed = &observed
			options.Start = AuthorizeServer(principal, facts, domain.ActionServerStart) == nil
		}
		return service.repository.CreateReinstallIntent(ctx, create,
			now.Add(-2*time.Minute), options)
	}
	if request.Action == domain.ActionServerRescueEnter {
		return service.repository.CreateRescueEnterIntent(ctx, create, now)
	}
	if request.Action == domain.ActionServerRescueExit {
		return service.repository.CreateRescueExitIntent(ctx, create)
	}
	if request.Action == domain.ActionServerMigrate {
		return service.repository.CreateMigrationIntent(ctx, create, now.Add(-2*time.Minute))
	}
	if request.Action == domain.ActionServerConfigure {
		if request.ConfigurationRollout != "" && request.ConfigurationContinue != "" {
			create.IdempotencyInput = idempotencyInput
		}
		return service.repository.CreateConfigurationIntent(ctx, create, configuredResources,
			now.Add(-2*time.Minute), store.NativeConfigRolloutCreate{
				Pending: request.ConfigurationRollout, Continue: request.ConfigurationContinue,
			})
	}
	return service.repository.CreateOperation(ctx, create)
}

func (service *ServerService) acceptedOperation(ctx context.Context, principal domain.AuthPrincipal,
	serverID domain.ServerID, key domain.OperationIdempotency, input json.RawMessage) (domain.Operation, bool, error) {
	if !principal.HasScope("servers:write") || !principal.HasScope("servers:read") ||
		(principal.Role != domain.RoleAdministrator && principal.Role != domain.RoleOperator && principal.Role != domain.RoleUser) {
		return domain.Operation{}, false, ErrForbidden
	}
	if principal.Role == domain.RoleUser {
		userID := domain.UserID(principal.ID)
		if principal.Kind == domain.PrincipalKindAPIToken {
			userID = principal.OwnerScopeID
		}
		allowed, err := service.repository.UserCanReadServer(ctx, serverID, userID, service.now().UTC())
		if err != nil {
			return domain.Operation{}, false, err
		}
		if !allowed {
			return domain.Operation{}, false, ErrForbidden
		}
	}
	return service.repository.FindOperation(ctx, principal, key, input)
}

func configurationResources(spec domain.ServerConfigurationValue, unchanged domain.ResourceLimits) domain.ResourceLimits {
	resources := unchanged
	switch spec.Kind() {
	case domain.ServerKindPVEQEMU:
		resources.VCPUs = spec.PVE.PVEQEMU.QEMU.VCPUs
		resources.MemoryBytes = spec.PVE.PVEQEMU.QEMU.MemoryBytes
	case domain.ServerKindPVELXC:
		resources.VCPUs = spec.PVE.PVELXC.Cores
		resources.MemoryBytes = spec.PVE.PVELXC.MemoryBytes
	case domain.ServerKindNativeQEMU:
		resources.VCPUs = spec.Native.Resources.VCPUs
		resources.MemoryBytes = spec.Native.Resources.MemoryBytes
	}
	return resources
}

func actionForOperation(operation domain.OperationType) (domain.Action, error) {
	switch operation {
	case domain.OperationTypeServerStart:
		return domain.ActionServerStart, nil
	case domain.OperationTypeServerShutdown:
		return domain.ActionServerShutdown, nil
	case domain.OperationTypeServerPowerOff:
		return domain.ActionServerPowerOff, nil
	case domain.OperationTypeServerReboot:
		return domain.ActionServerReboot, nil
	case domain.OperationTypeServerSuspend:
		return domain.ActionServerSuspend, nil
	case domain.OperationTypeServerUnsuspend:
		return domain.ActionServerUnsuspend, nil
	default:
		return "", fmt.Errorf("validation_failed: Operation requires a new typed plan and cannot replay stored input")
	}
}

func operationForAction(action domain.Action) (domain.OperationType, bool, bool, error) {
	switch action {
	case domain.ActionServerStart:
		return domain.OperationTypeServerStart, true, true, nil
	case domain.ActionServerShutdown:
		return domain.OperationTypeServerShutdown, true, true, nil
	case domain.ActionServerPowerOff:
		return domain.OperationTypeServerPowerOff, false, true, nil
	case domain.ActionServerReboot:
		return domain.OperationTypeServerReboot, true, true, nil
	case domain.ActionServerSuspend:
		return domain.OperationTypeServerSuspend, false, true, nil
	case domain.ActionServerUnsuspend:
		return domain.OperationTypeServerUnsuspend, false, true, nil
	case domain.ActionServerConfigure:
		return domain.OperationTypeServerConfigure, false, false, nil
	case domain.ActionServerReinstall:
		return domain.OperationTypeServerReinstall, false, false, nil
	case domain.ActionServerRescueEnter:
		return domain.OperationTypeServerRescueEnter, false, false, nil
	case domain.ActionServerRescueExit:
		return domain.OperationTypeServerRescueExit, false, false, nil
	case domain.ActionServerDestroy:
		return domain.OperationTypeServerDestroy, false, false, nil
	case domain.ActionServerMigrate:
		return domain.OperationTypeServerMigrate, false, false, nil
	default:
		return "", false, false, fmt.Errorf("validation_failed: action does not create an Operation")
	}
}

func dangerousAction(action domain.Action) bool {
	return action == domain.ActionServerDestroy || action == domain.ActionServerReinstall ||
		action == domain.ActionServerRescueEnter ||
		action == domain.ActionBackupRestore || action == domain.ActionServerPasswordReset
}
