package servers

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type preallocationResponse struct {
	Server domain.Server `json:"server"`
}

type preallocationRequest struct {
	Name            string                         `json:"name"`
	OwnerID         domain.UserID                  `json:"owner_id"`
	PlanRevisionID  domain.PlanRevisionID          `json:"plan_revision_id"`
	HostID          domain.HostID                  `json:"host_id"`
	ServerKind      domain.ServerKind              `json:"server_kind"`
	StoragePool     domain.StoragePoolID           `json:"storage_pool_id,omitempty"`
	StorageLocation domain.StorageLocationID       `json:"storage_location_id,omitempty"`
	Networks        []domain.NetworkAttachmentSpec `json:"networks"`
}

func (input preallocationRequest) intent() domain.ProvisionServerIntent {
	return domain.ProvisionServerIntent{
		Name: input.Name, OwnerID: input.OwnerID, PlanRevisionID: input.PlanRevisionID, HostID: input.HostID, ServerKind: input.ServerKind,
		StoragePool: input.StoragePool, StorageLocation: input.StorageLocation, Networks: input.Networks,
	}
}

func preallocateServerRoute(r *routes.Blueprint, h *handler) {
	r.Post("/preallocations", "", h.preallocateServerHandler, routing.Body[preallocationRequest](), routing.JSON[preallocationResponse](200, 201), routing.Idempotency())
}

func (server *handler) preallocateServerHandler(w http.ResponseWriter, request *http.Request) {
	var input preallocationRequest
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	created, reused, err := server.management.PreallocateServer(request.Context(), httpboundary.Principal(request), command, input.intent())
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, preallocationResponse{Server: created})
}
