package control

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math/bits"
	"slices"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/nodeclient"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// ImportNode is the fixed typed Node call surface needed for explicit PVE
// backend inspection.
type ImportNode interface {
	Call(context.Context, domain.HostID, nodeproto.Protocol, nodeproto.Method, domain.OperationID, any, any) error
}

// ImportService owns the read-confirm-write boundary for binding an existing
// PVE guest to a platform Server.
type ImportService struct {
	store *store.Platform
	node  ImportNode
	now   func() time.Time
}

// NewImportService constructs the explicit import application service.
func NewImportService(platform *store.Platform, node ImportNode) (*ImportService, error) {
	if platform == nil || node == nil {
		return nil, fmt.Errorf("import store and Node client are required")
	}
	return &ImportService{store: platform, node: node, now: time.Now}, nil
}

// PVEImportPreview is the exact typed Provider state an administrator must
// map and confirm. ExpectedDigest is returned inside Inspection.
type PVEImportPreview struct {
	Candidate      store.PVEImportCandidate       `json:"candidate"`
	Inspection     nodeproto.PVEBackendInspection `json:"inspection"`
	Resources      domain.ResourceLimits          `json:"resources"`
	NetworkOptions []store.PVEImportNetworkOption `json:"network_options"`
	StorageOptions []store.PVEImportStorageOption `json:"storage_options"`
}

// NativeImportPreview is an immutable libvirt observation plus only the
// logical Network mappings that exactly match its current Host topology.
// XML and absolute Host paths never cross this boundary.
type NativeImportPreview struct {
	Candidate      store.NativeImportCandidate    `json:"candidate"`
	Resources      domain.ResourceLimits          `json:"resources"`
	NetworkOptions []store.PVEImportNetworkOption `json:"network_options"`
}

// PreviewKind returns the Provider discriminator before selecting a typed
// preview response.
func (service *ImportService) PreviewKind(ctx context.Context, actor domain.AuthPrincipal,
	inventoryID string) (domain.ServerKind, error) {
	if err := requireImport(actor); err != nil {
		return "", err
	}
	return service.store.BackendInventoryKind(ctx, inventoryID)
}

// Preview reads fresh backend configuration without creating platform facts.
func (service *ImportService) Preview(ctx context.Context, actor domain.AuthPrincipal, inventoryID string) (PVEImportPreview, error) {
	if err := requireImport(actor); err != nil {
		return PVEImportPreview{}, err
	}
	candidate, err := service.store.GetPVEImportCandidate(ctx, inventoryID)
	if err != nil {
		return PVEImportPreview{}, err
	}
	inspection, err := service.inspect(ctx, candidate)
	if err != nil {
		return PVEImportPreview{}, err
	}
	resources, err := pveImportResourceLimits(inspection)
	if err != nil {
		return PVEImportPreview{}, err
	}
	networks, storage, err := service.store.PVEImportResourceOptions(ctx,
		candidate.ProviderID, candidate.HostID, inspection)
	if err != nil {
		return PVEImportPreview{}, err
	}
	return PVEImportPreview{Candidate: candidate, Inspection: inspection, Resources: resources,
		NetworkOptions: networks, StorageOptions: storage}, nil
}

// PreviewNative pins one fresh read-only Native observation. Repeated preview
// of the same inventory revision reuses the candidate and creates no Server.
func (service *ImportService) PreviewNative(ctx context.Context, actor domain.AuthPrincipal,
	inventoryID string) (NativeImportPreview, error) {
	if err := requireImport(actor); err != nil {
		return NativeImportPreview{}, err
	}
	candidate, err := service.store.CreateNativeImportCandidate(ctx, inventoryID)
	if err != nil {
		return NativeImportPreview{}, err
	}
	resources, err := store.NativeImportResourceLimits(candidate.Observation)
	if err != nil {
		return NativeImportPreview{}, err
	}
	networks, err := service.store.NativeImportNetworkOptions(ctx, candidate)
	if err != nil {
		return NativeImportPreview{}, err
	}
	return NativeImportPreview{Candidate: candidate, Resources: resources, NetworkOptions: networks}, nil
}

// Create re-inspects the backend and persists one exact import intent. A stale
// preview fails; it never silently substitutes a newer configuration.
func (service *ImportService) Create(ctx context.Context, actor domain.AuthPrincipal, command Command,
	intent domain.ImportServerIntent) (store.PVEImportIntentResult, error) {
	if err := requireImport(actor); err != nil {
		return store.PVEImportIntentResult{}, err
	}
	if command.Key == "" || len(command.Key) > maximumIdempotencyKeyBytes || command.RequestID == "" {
		return store.PVEImportIntentResult{}, fmt.Errorf("%w: request ID and bounded idempotency key are required", store.ErrInvalid)
	}
	candidate, err := service.store.GetPVEImportCandidate(ctx, intent.InventoryID)
	if err != nil {
		return store.PVEImportIntentResult{}, err
	}
	inspection, err := service.inspect(ctx, candidate)
	if err != nil {
		return store.PVEImportIntentResult{}, err
	}
	if inspection.ConfigurationDigest != intent.ExpectedDigest {
		return store.PVEImportIntentResult{}, ErrConfigChanged
	}
	keyHash := sha256.Sum256(append([]byte("virtoka:server-import-idempotency:v1\x00"), []byte(command.Key)...))
	return service.store.CreatePVEImportIntent(ctx, store.PVEImportIntentCreate{
		Intent: intent, Inspection: inspection, Actor: principalRef(actor), RequestID: command.RequestID,
		Idempotency: domain.OperationIdempotency{Method: "POST", ResourceScope: "/api/v1/backend-inventory/" +
			intent.InventoryID + "/import", KeyHash: keyHash, ExpiresAt: service.now().UTC().Add(7 * 24 * time.Hour)},
		CapacityFreshAfter: service.now().UTC().Add(-2 * time.Minute),
	})
}

// CreateNative persists an explicit Native adoption intent. The Node owns the
// final compare-and-write boundary, so this method never performs a racy
// second libvirt read through a different RPC.
func (service *ImportService) CreateNative(ctx context.Context, actor domain.AuthPrincipal, command Command,
	inventoryID string, intent domain.NativeImportServerIntent) (store.NativeImportIntentResult, error) {
	if err := requireImport(actor); err != nil {
		return store.NativeImportIntentResult{}, err
	}
	if command.Key == "" || len(command.Key) > maximumIdempotencyKeyBytes || command.RequestID == "" ||
		inventoryID == "" || intent.CandidateID == "" {
		return store.NativeImportIntentResult{}, fmt.Errorf("%w: Native import request identity is invalid", store.ErrInvalid)
	}
	candidate, err := service.store.GetNativeImportCandidate(ctx, intent.CandidateID)
	if err != nil {
		return store.NativeImportIntentResult{}, err
	}
	if candidate.InventoryID != inventoryID {
		return store.NativeImportIntentResult{}, ErrConfigChanged
	}
	keyHash := sha256.Sum256(append([]byte("virtoka:native-server-import-idempotency:v1\x00"),
		[]byte(command.Key)...))
	return service.store.CreateNativeImportIntent(ctx, store.NativeImportIntentCreate{
		Intent: intent, Actor: principalRef(actor), RequestID: command.RequestID,
		Idempotency: domain.OperationIdempotency{Method: "POST",
			ResourceScope: "/api/v1/backend-inventory/" + inventoryID + "/import",
			KeyHash:       keyHash, ExpiresAt: service.now().UTC().Add(7 * 24 * time.Hour)},
		CapacityFreshAfter: service.now().UTC().Add(-2 * time.Minute),
	})
}

func (service *ImportService) inspect(ctx context.Context, candidate store.PVEImportCandidate) (nodeproto.PVEBackendInspection, error) {
	var inspection nodeproto.PVEBackendInspection
	err := service.node.Call(ctx, candidate.HostID, nodeproto.ProtocolBusinessV1,
		nodeproto.MethodPVEBackendInspect, "", nodeproto.PVEBackendLocateRequest{
			GuestType: candidate.PVE.GuestType, VMID: candidate.PVE.VMID,
		}, &inspection)
	if err != nil {
		var remote *nodeclient.RemoteError
		if errors.As(err, &remote) {
			switch remote.Code {
			case "capability_missing":
				return nodeproto.PVEBackendInspection{}, ErrCapabilityMissing
			case "provider_unavailable":
				return nodeproto.PVEBackendInspection{}, ErrProviderUnavailable
			case "invalid_request", "ownership_conflict":
				return nodeproto.PVEBackendInspection{}, ErrConfigChanged
			}
		}
		return nodeproto.PVEBackendInspection{}, fmt.Errorf("%w: %v", ErrHostUnreachable, err)
	}
	if inspection.Validate() != nil || inspection.Request.GuestType != candidate.PVE.GuestType ||
		inspection.Request.VMID != candidate.PVE.VMID || inspection.Spec.Kind != candidate.Kind {
		return nodeproto.PVEBackendInspection{}, ErrConfigChanged
	}
	return inspection, nil
}

func requireImport(actor domain.AuthPrincipal) error {
	if actor.ID == "" || !actor.HasScope("servers:write") ||
		!slices.Contains([]domain.Role{domain.RoleAdministrator, domain.RoleOperator}, actor.Role) {
		return ErrForbidden
	}
	return nil
}

func pveImportResourceLimits(inspection nodeproto.PVEBackendInspection) (domain.ResourceLimits, error) {
	resources := domain.ResourceLimits{NICs: uint16(len(inspection.NICs))}
	switch inspection.Spec.Kind {
	case domain.ServerKindPVEQEMU:
		resources.VCPUs = inspection.Spec.PVEQEMU.QEMU.VCPUs
		resources.MemoryBytes = inspection.Spec.PVEQEMU.QEMU.MemoryBytes
	case domain.ServerKindPVELXC:
		resources.VCPUs = inspection.Spec.PVELXC.Cores
		resources.MemoryBytes = inspection.Spec.PVELXC.MemoryBytes
	default:
		return domain.ResourceLimits{}, fmt.Errorf("%w: inspected PVE Server kind is invalid", store.ErrInvalid)
	}
	for _, disk := range inspection.Disks {
		value, carry := bits.Add64(uint64(resources.StorageBytes), uint64(disk.SizeBytes), 0)
		if carry != 0 {
			return domain.ResourceLimits{}, fmt.Errorf("%w: inspected PVE storage exceeds uint64", store.ErrInvalid)
		}
		resources.StorageBytes = domain.Bytes(value)
	}
	if resources.VCPUs == 0 || resources.MemoryBytes == 0 || resources.StorageBytes == 0 || resources.NICs == 0 {
		return domain.ResourceLimits{}, fmt.Errorf("%w: inspected PVE resources are incomplete", store.ErrInvalid)
	}
	return resources, nil
}
