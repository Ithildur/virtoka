package networkid

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

func getNetworkRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.getNetworkHandler,
		routing.JSON[store.NetworkDetail](200),
	)
}

func (server *handler) getNetworkHandler(w http.ResponseWriter, request *http.Request) {
	if err := server.RequireProviderRead(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	item, err := server.Responder.Store.GetNetworkDetail(request.Context(), domain.NetworkID(request.PathValue("networkID")))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, item)
}

func getNetworkPrefixRoute(r *routes.Blueprint, h *handler) {
	r.Get("/prefixes/{prefixID}", "", h.getNetworkPrefixHandler,
		routing.JSON[domain.NetworkPrefix](200),
	)
}

func (server *handler) getNetworkPrefixHandler(w http.ResponseWriter, request *http.Request) {
	if err := server.RequireProviderRead(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	item, err := server.Responder.Store.GetNetworkPrefix(request.Context(),
		domain.NetworkID(request.PathValue("networkID")), request.PathValue("prefixID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, item)
}

type addNetworkPrefixView struct {
	Prefix     domain.NetworkPrefix `json:"prefix"`
	Operations []domain.Operation   `json:"operations"`
	Reused     bool                 `json:"reused"`
}

func shareNetworkPrefixRoute(r *routes.Blueprint, h *handler) {
	r.Put("/prefixes/{prefixID}", "", h.shareNetworkPrefixHandler,
		routing.JSON[domain.NetworkPrefix](200), routing.Idempotency())
}

func (server *handler) shareNetworkPrefixHandler(w http.ResponseWriter, request *http.Request) {
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	pool, _, err := server.management.ShareNetworkPrefix(request.Context(), httpboundary.Principal(request), command,
		domain.NetworkID(request.PathValue("networkID")), request.PathValue("prefixID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, pool)
}

func deleteNetworkPrefixRoute(r *routes.Blueprint, h *handler) {
	r.Delete("/prefixes/{prefixID}", "", h.deleteNetworkPrefixHandler,
		routing.JSON[control.NetworkPrefixDeleted](200), routing.Idempotency())
}

func (server *handler) deleteNetworkPrefixHandler(w http.ResponseWriter, request *http.Request) {
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	result, _, err := server.management.DeleteNetworkPrefix(request.Context(), httpboundary.Principal(request), command,
		domain.NetworkID(request.PathValue("networkID")), request.PathValue("prefixID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, result)
}

func addNetworkPrefixRoute(r *routes.Blueprint, h *handler) {
	r.Post("/prefixes", "", h.addNetworkPrefixHandler,
		routing.Body[control.NetworkPrefixCreate](),
		routing.JSON[addNetworkPrefixView](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) addNetworkPrefixHandler(w http.ResponseWriter, request *http.Request) {
	var input control.NetworkPrefixCreate
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	result, reused, err := server.management.AddNetworkPrefix(request.Context(), httpboundary.Principal(request), command,
		domain.NetworkID(request.PathValue("networkID")), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, addNetworkPrefixView{Prefix: result.Prefix, Operations: result.Operations, Reused: reused})
}

type addNetworkDelegationView struct {
	Prefix     domain.NetworkPrefix `json:"prefix"`
	Operations []domain.Operation   `json:"operations"`
	Reused     bool                 `json:"reused"`
}

func addNetworkDelegationRoute(r *routes.Blueprint, h *handler) {
	r.Post("/delegation-prefixes", "", h.addNetworkDelegationHandler,
		routing.Body[control.NetworkDelegationCreate](),
		routing.JSON[addNetworkDelegationView](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) addNetworkDelegationHandler(w http.ResponseWriter, request *http.Request) {
	var input control.NetworkDelegationCreate
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	result, reused, err := server.management.AddNetworkDelegation(request.Context(), httpboundary.Principal(request),
		command, domain.NetworkID(request.PathValue("networkID")), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, addNetworkDelegationView{Prefix: result.Prefix, Operations: result.Operations, Reused: reused})
}

type addNetworkIPRangeView struct {
	Range  domain.NetworkIPRange `json:"range"`
	Reused bool                  `json:"reused"`
}

func addNetworkIPRangeRoute(r *routes.Blueprint, h *handler) {
	r.Post("/prefixes/{prefixID}/ranges", "", h.addNetworkIPRangeHandler,
		routing.Body[control.NetworkIPRangeCreate](),
		routing.JSON[addNetworkIPRangeView](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) addNetworkIPRangeHandler(w http.ResponseWriter, request *http.Request) {
	var input control.NetworkIPRangeCreate
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	item, reused, err := server.management.AddNetworkIPRange(request.Context(), httpboundary.Principal(request),
		command, domain.NetworkID(request.PathValue("networkID")), request.PathValue("prefixID"), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, addNetworkIPRangeView{Range: item, Reused: reused})
}

type reserveNetworkIPRangeView struct {
	Reservation domain.IPReservation `json:"reservation"`
	Reused      bool                 `json:"reused"`
}

func reserveNetworkIPRangeRoute(r *routes.Blueprint, h *handler) {
	r.Post("/prefixes/{prefixID}/reservations", "", h.reserveNetworkIPRangeHandler,
		routing.Body[control.NetworkIPReservationCreate](),
		routing.JSON[reserveNetworkIPRangeView](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) reserveNetworkIPRangeHandler(w http.ResponseWriter, request *http.Request) {
	var input control.NetworkIPReservationCreate
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	item, reused, err := server.management.ReserveNetworkIPRange(request.Context(), httpboundary.Principal(request),
		command, domain.NetworkID(request.PathValue("networkID")), request.PathValue("prefixID"), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, reserveNetworkIPRangeView{Reservation: item, Reused: reused})
}

type releaseNetworkIPReservationView struct {
	Reservation domain.IPReservation `json:"reservation"`
	Reused      bool                 `json:"reused"`
}

func releaseNetworkIPReservationRoute(r *routes.Blueprint, h *handler) {
	r.Delete("/prefixes/{prefixID}/reservations/{reservationID}", "", h.releaseNetworkIPReservationHandler,
		routing.JSON[releaseNetworkIPReservationView](200),
		routing.Idempotency(),
	)
}

func (server *handler) releaseNetworkIPReservationHandler(w http.ResponseWriter, request *http.Request) {
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	item, reused, err := server.management.ReleaseNetworkIPReservation(request.Context(), httpboundary.Principal(request),
		command, domain.NetworkID(request.PathValue("networkID")), request.PathValue("prefixID"),
		request.PathValue("reservationID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, releaseNetworkIPReservationView{Reservation: item, Reused: reused})
}

type networkHostBindingView struct {
	Binding domain.NetworkHostBinding `json:"binding"`
	Reused  bool                      `json:"reused"`
}

type bindNetworkHostInput struct {
	Target domain.NetworkHostTarget `json:"target"`
}

func bindNetworkHostRoute(r *routes.Blueprint, h *handler) {
	r.Put("/host-bindings/{hostID}", "", h.bindNetworkHostHandler,
		routing.Body[bindNetworkHostInput](),
		routing.JSON[networkHostBindingView](200),
		routing.Idempotency(),
	)
}

func (server *handler) bindNetworkHostHandler(w http.ResponseWriter, request *http.Request) {
	hostID, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input bindNetworkHostInput
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	result, reused, err := server.management.BindNetworkHost(request.Context(), httpboundary.Principal(request), command,
		domain.NetworkID(request.PathValue("networkID")), control.NetworkHostBindingCreate{
			HostID: hostID, Target: input.Target,
		})
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, networkHostBindingView{Binding: result, Reused: reused})
}

func unbindNetworkHostRoute(r *routes.Blueprint, h *handler) {
	r.Delete("/host-bindings/{hostID}", "", h.unbindNetworkHostHandler,
		routing.JSON[networkHostBindingView](200), routing.Idempotency())
}

func (server *handler) unbindNetworkHostHandler(w http.ResponseWriter, request *http.Request) {
	hostID, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	result, reused, err := server.management.UnbindNetworkHost(request.Context(), httpboundary.Principal(request),
		command, domain.NetworkID(request.PathValue("networkID")), hostID)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, networkHostBindingView{Binding: result, Reused: reused})
}
