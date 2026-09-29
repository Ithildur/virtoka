package options

import (
	"net/http"
	"net/url"
	"strconv"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

type listPlanRevisionOptionsView struct {
	Items []store.PlanRevisionOption `json:"items"`
}

func listPlanRevisionOptionsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/plan-revisions", "", h.listPlanRevisionOptionsHandler,
		routing.JSON[listPlanRevisionOptionsView](200),
		routing.Query("availability_zone_id", "memory_bytes", "nics", "q", "storage_bytes", "vcpus"),
	)
}

func (server *handler) listPlanRevisionOptionsHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	query := request.URL.Query()
	var minimum domain.ResourceLimits
	if query.Has("vcpus") || query.Has("memory_bytes") || query.Has("storage_bytes") || query.Has("nics") {
		var err error
		minimum, err = planRevisionRequirements(query)
		if err != nil {
			server.WriteError(w, request, err)
			return
		}
	}
	items, err := server.Responder.Store.SearchPlanRevisions(request.Context(), query.Get("q"),
		domain.AvailabilityZoneID(query.Get("availability_zone_id")), minimum)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, listPlanRevisionOptionsView{Items: items})
}

func planRevisionRequirements(query url.Values) (domain.ResourceLimits, error) {
	vcpus, err := strconv.ParseUint(query.Get("vcpus"), 10, 32)
	if err != nil || vcpus == 0 {
		return domain.ResourceLimits{}, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "vCPU requirement is invalid", Status: http.StatusBadRequest}
	}
	memory, err := strconv.ParseUint(query.Get("memory_bytes"), 10, 64)
	if err != nil || memory == 0 {
		return domain.ResourceLimits{}, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "memory requirement is invalid", Status: http.StatusBadRequest}
	}
	storage, err := strconv.ParseUint(query.Get("storage_bytes"), 10, 64)
	if err != nil || storage == 0 {
		return domain.ResourceLimits{}, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "storage requirement is invalid", Status: http.StatusBadRequest}
	}
	nics, err := strconv.ParseUint(query.Get("nics"), 10, 16)
	if err != nil || nics == 0 {
		return domain.ResourceLimits{}, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "NIC requirement is invalid", Status: http.StatusBadRequest}
	}
	return domain.ResourceLimits{VCPUs: uint32(vcpus), MemoryBytes: domain.Bytes(memory),
		StorageBytes: domain.Bytes(storage), NICs: uint16(nics)}, nil
}
