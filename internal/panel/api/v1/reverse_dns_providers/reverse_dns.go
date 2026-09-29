package reversednsproviders

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	domain "github.com/Ithildur/virtoka/internal/domain"
	"net/http"

	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type listReverseDNSProvidersView struct {
	Items      []domain.ReverseDNSProvider `json:"items"`
	NextCursor string                      `json:"next_cursor,omitempty"`
}

func listReverseDNSProvidersRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.listReverseDNSProvidersHandler,
		routing.JSON[listReverseDNSProvidersView](200),
		routing.Query("cursor", "limit"),
	)
}

func (server *handler) listReverseDNSProvidersHandler(w http.ResponseWriter, request *http.Request) {
	if err := server.RequireProviderRead(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	after, limit, err := httpboundary.Pagination(request, 0, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	if after != "" && limit == 0 {
		limit = 50
	}
	items, err := server.Responder.Store.ListReverseDNSProviders(request.Context(), after, limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	view := listReverseDNSProvidersView{Items: items}
	if limit > 0 && len(items) == limit {
		view.NextCursor = string(items[len(items)-1].ID)
	}
	httpboundary.WriteJSON(w, http.StatusOK, view)
}

type createReverseDNSProviderView struct {
	Provider domain.ReverseDNSProvider `json:"provider"`
	Reused   bool                      `json:"reused"`
}

func createReverseDNSProviderRoute(r *routes.Blueprint, h *handler) {
	r.Post("", "", h.createReverseDNSProviderHandler,
		routing.Body[control.ReverseDNSProviderCreate](),
		routing.JSON[createReverseDNSProviderView](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) createReverseDNSProviderHandler(w http.ResponseWriter, request *http.Request) {
	var input control.ReverseDNSProviderCreate
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	item, reused, err := server.management.CreateReverseDNSProvider(request.Context(),
		httpboundary.Principal(request), command, input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, createReverseDNSProviderView{Provider: item, Reused: reused})
}
