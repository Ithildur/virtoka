package options

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	store "github.com/Ithildur/virtoka/internal/panel/store"
	"net/http"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type listProfileRevisionOptionsView struct {
	Items []store.ProfileRevisionOption `json:"items"`
}

func listProfileRevisionOptionsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/profile-revisions", "", h.listProfileRevisionOptionsHandler,
		routing.JSON[listProfileRevisionOptionsView](200),
		routing.Query("availability_zone_id", "host_id", "provider_id", "q"),
	)
}

func (server *handler) listProfileRevisionOptionsHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	query := request.URL.Query()
	zoneID := domain.AvailabilityZoneID(query.Get("availability_zone_id"))
	var hostID domain.HostID
	if rawHostID := query.Get("host_id"); rawHostID != "" {
		var parseErr error
		hostID, parseErr = httpboundary.PositiveHostID(rawHostID)
		if parseErr != nil {
			server.WriteError(w, request, parseErr)
			return
		}
	}
	if hostID != 0 && zoneID != "" {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "host_id and availability_zone_id are mutually exclusive", Status: http.StatusBadRequest})
		return
	}
	items, err := server.Responder.Store.SearchActiveProfileRevisions(request.Context(), query.Get("q"),
		domain.ProviderID(query.Get("provider_id")), zoneID, hostID, 50)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, listProfileRevisionOptionsView{Items: items})
}

func getProfileResourceOptionsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/profile-resources", "", h.getProfileResourceOptionsHandler,
		routing.JSON[store.ProfileResourceOptions](200),
		routing.Query("selected_image_revision_id", "server_kind", "storage_location_id", "storage_pool_id"),
	)
}

func (server *handler) getProfileResourceOptionsHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "profiles:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator", "support", "viewer"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	kind := domain.ServerKind(request.URL.Query().Get("server_kind"))
	if kind.ProviderKind() == "" {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "server_kind is invalid", Status: http.StatusBadRequest})
		return
	}
	storage := domain.StorageRef{
		PoolID:     domain.StoragePoolID(request.URL.Query().Get("storage_pool_id")),
		LocationID: domain.StorageLocationID(request.URL.Query().Get("storage_location_id")),
	}
	selectedRevisionID := domain.ImageRevisionID(request.URL.Query().Get("selected_image_revision_id"))
	options, err := server.Responder.Store.ProvisioningProfileOptions(request.Context(), storage, kind, selectedRevisionID)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, options)
}

type listProfileStorageOptionsView struct {
	Items []store.ProfileStorageOption `json:"items"`
}

func listProfileStorageOptionsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/profile-storages", "", h.listProfileStorageOptionsHandler,
		routing.JSON[listProfileStorageOptionsView](200),
		routing.Query("q", "storage_location_id", "storage_pool_id"),
	)
}

func (server *handler) listProfileStorageOptionsHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "profiles:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator", "support", "viewer"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	selected := domain.StorageRef{
		PoolID:     domain.StoragePoolID(request.URL.Query().Get("storage_pool_id")),
		LocationID: domain.StorageLocationID(request.URL.Query().Get("storage_location_id")),
	}
	items, err := server.Responder.Store.SearchProfileStorages(request.Context(), request.URL.Query().Get("q"), selected, 50)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, listProfileStorageOptionsView{Items: items})
}
