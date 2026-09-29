package availabilityzones

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func listAvailabilityZonesRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.listAvailabilityZonesHandler,
		routing.JSON[httpboundary.Page[domain.AvailabilityZone]](200),
		routing.Query("cursor", "limit", "q", "match"),
	)
}

func (server *handler) listAvailabilityZonesHandler(w http.ResponseWriter, request *http.Request) {
	if err := server.RequireHostRead(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	after, limit, err := httpboundary.Pagination(request, 50, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	search, err := httpboundary.ListSearch(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	zones, err := server.Responder.Store.ListAvailabilityZones(request.Context(), domain.AvailabilityZoneID(after), limit, search)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(zones) == limit {
		next = string(zones[len(zones)-1].ID)
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.AvailabilityZone]{Items: zones, NextCursor: next})
}

type createAvailabilityZoneView struct {
	AvailabilityZone domain.AvailabilityZone `json:"availability_zone"`
	Reused           bool                    `json:"reused"`
}

func createAvailabilityZoneRoute(r *routes.Blueprint, h *handler) {
	r.Post("", "", h.createAvailabilityZoneHandler,
		routing.Body[control.AvailabilityZoneCreate](),
		routing.JSON[createAvailabilityZoneView](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) createAvailabilityZoneHandler(w http.ResponseWriter, request *http.Request) {
	var input control.AvailabilityZoneCreate
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	zone, reused, err := server.management.CreateAvailabilityZone(request.Context(), httpboundary.Principal(request), command, input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, createAvailabilityZoneView{AvailabilityZone: zone, Reused: reused})
}
