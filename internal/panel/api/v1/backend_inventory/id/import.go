package backendinventoryid

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	control "github.com/Ithildur/virtoka/internal/panel/control"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
	store "github.com/Ithildur/virtoka/internal/panel/store"
	"net/http"
	"time"
)

type pveImportRequest struct {
	OwnerID        domain.UserID                    `json:"owner_id"`
	PlanRevisionID domain.PlanRevisionID            `json:"plan_revision_id"`
	CandidateID    domain.NativeImportCandidateID   `json:"candidate_id"`
	Name           string                           `json:"name"`
	CreatedAt      time.Time                        `json:"created_at"`
	ExpectedDigest string                           `json:"expected_digest"`
	Networks       []domain.PVEImportNetworkMapping `json:"network_mappings"`
	Storage        []domain.PVEImportStorageMapping `json:"storage_mappings"`
	Disks          []domain.NativeImportDiskMapping `json:"disk_mappings"`
}

type previewPVEImportResponse = routing.Either[control.NativeImportPreview, control.PVEImportPreview]

func previewPVEImportRoute(r *routes.Blueprint, h *handler) {
	r.Get("/import-preview", "", h.previewPVEImportHandler,
		routing.JSON[previewPVEImportResponse](200),
	)
}

func (server *handler) previewPVEImportHandler(w http.ResponseWriter, request *http.Request) {
	kind, err := server.importer.PreviewKind(request.Context(), httpboundary.Principal(request), request.PathValue("inventoryID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	if kind == domain.ServerKindNativeQEMU {
		preview, err := server.importer.PreviewNative(request.Context(), httpboundary.Principal(request),
			request.PathValue("inventoryID"))
		if err != nil {
			server.WriteError(w, request, err)
			return
		}
		httpboundary.WriteJSON(w, http.StatusOK, preview)
		return
	}
	preview, err := server.importer.Preview(request.Context(), httpboundary.Principal(request), request.PathValue("inventoryID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, preview)
}

type importPVEServerResponse = routing.Either[store.NativeImportIntentResult, store.PVEImportIntentResult]

func importPVEServerRoute(r *routes.Blueprint, h *handler) {
	r.Post("/import", "", h.importPVEServerHandler,
		routing.Body[pveImportRequest](),
		routing.JSON[importPVEServerResponse](200, 202),
		routing.Idempotency(),
	)
}

func (server *handler) importPVEServerHandler(w http.ResponseWriter, request *http.Request) {
	var input pveImportRequest
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	kind, err := server.importer.PreviewKind(request.Context(), httpboundary.Principal(request), request.PathValue("inventoryID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	if kind == domain.ServerKindNativeQEMU {
		networks := make([]domain.NativeImportNetworkMapping, 0, len(input.Networks))
		for _, mapping := range input.Networks {
			networks = append(networks, domain.NativeImportNetworkMapping{
				DeviceIndex: mapping.DeviceIndex, NetworkID: mapping.NetworkID})
		}
		result, err := server.importer.CreateNative(request.Context(), httpboundary.Principal(request), command,
			request.PathValue("inventoryID"), domain.NativeImportServerIntent{
				CandidateID: input.CandidateID, Name: input.Name, CreatedAt: input.CreatedAt,
				CreatedAtSource: domain.ServerCreatedAtAdministratorConfirmed, OwnerID: input.OwnerID,
				PlanRevisionID: input.PlanRevisionID,
				DiskMappings:   input.Disks, NetworkMappings: networks,
			})
		if err != nil {
			server.WriteError(w, request, err)
			return
		}
		status := http.StatusAccepted
		if result.Reused {
			status = http.StatusOK
		}
		httpboundary.WriteJSON(w, status, result)
		return
	}
	result, err := server.importer.Create(request.Context(), httpboundary.Principal(request), command, domain.ImportServerIntent{
		InventoryID: request.PathValue("inventoryID"), OwnerID: input.OwnerID,
		PlanRevisionID: input.PlanRevisionID, ExpectedDigest: input.ExpectedDigest,
		NetworkMappings: input.Networks, StorageMappings: input.Storage,
	})
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusAccepted
	if result.Reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, result)
}
