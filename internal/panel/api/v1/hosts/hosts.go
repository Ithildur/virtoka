package hosts

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type createHostView struct {
	Host   httpresource.HostSummary `json:"host"`
	Reused bool                     `json:"reused"`
}

func createHostRoute(r *routes.Blueprint, h *handler) {
	r.Post("", "", h.createHostHandler,
		routing.Body[control.HostCreate](),
		routing.JSON[createHostView](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) createHostHandler(w http.ResponseWriter, request *http.Request) {
	var input control.HostCreate
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	host, reused, err := server.management.CreateHost(request.Context(), httpboundary.Principal(request), command, input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, createHostView{Host: server.HostSummary(host), Reused: reused})
}

func listHostsRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.listHostsHandler,
		routing.JSON[httpboundary.Page[httpresource.HostSummary]](200),
		routing.Query("cursor", "availability_zone_id", "limit", "provider_id", "q", "match"),
	)
}

func (server *handler) listHostsHandler(w http.ResponseWriter, request *http.Request) {
	if err := server.RequireHostRead(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	after, limit, err := httpboundary.Pagination(request, 50, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var afterID domain.HostID
	if after != "" {
		raw, parseErr := strconv.ParseInt(after, 10, 64)
		if parseErr != nil || raw <= 0 {
			server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "host cursor is invalid", Status: http.StatusBadRequest})
			return
		}
		afterID = domain.HostID(raw)
	}
	search, err := httpboundary.ListSearch(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	query := request.URL.Query()
	providerID := domain.ProviderID(query.Get("provider_id"))
	zoneID := domain.AvailabilityZoneID(query.Get("availability_zone_id"))
	batchSize := limit
	if search.Query != "" {
		// Live connection status is searchable only after projecting the Host.
		batchSize = 200
	}
	items := make([]httpresource.HostSummary, 0, limit)
	for len(items) < limit {
		hosts, err := server.Responder.Store.ListHostsFiltered(request.Context(), providerID, zoneID, afterID, batchSize)
		if err != nil {
			server.WriteError(w, request, err)
			return
		}
		for _, host := range hosts {
			afterID = host.ID
			item := server.HostSummary(host)
			defaultZone := ""
			if item.AvailabilityZoneID == domain.DefaultAvailabilityZoneID {
				defaultZone = string(domain.DefaultAvailabilityZoneID)
			}
			if search.Match(item.Name, item.SSHAddress, item.AvailabilityZoneName, string(item.ProviderProfile), item.Status(), defaultZone) {
				items = append(items, item)
				if len(items) == limit {
					break
				}
			}
		}
		if len(hosts) < batchSize {
			break
		}
	}
	next := ""
	if len(items) == limit {
		next = strconv.FormatInt(int64(afterID), 10)
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[httpresource.HostSummary]{Items: items, NextCursor: next})
}

type getHostSettingsView struct {
	Settings []domain.SystemSetting `json:"settings"`
}

func getHostSettingsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/settings", "", h.getHostSettingsHandler,
		routing.JSON[getHostSettingsView](200),
	)
}

func (server *handler) getHostSettingsHandler(w http.ResponseWriter, request *http.Request) {
	if err := server.RequireHostRead(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	all, err := server.Responder.Store.ListSystemSettings(request.Context())
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	settings := make([]domain.SystemSetting, 0, 3)
	for _, setting := range all {
		switch setting.Key {
		case "ksm_enabled", "traffic_policy_defaults", "virtualization_defaults":
			settings = append(settings, setting)
		}
	}
	if len(settings) != 3 {
		server.WriteError(w, request, errors.New("Host settings are incomplete"))
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, getHostSettingsView{Settings: settings})
}
