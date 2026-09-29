package serverid

import (
	"net/http"
	"time"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type reverseDNSProductRecord struct {
	AssignmentID string                 `json:"assignment_id"`
	Address      string                 `json:"address"`
	Hostname     string                 `json:"hostname"`
	Generation   uint64                 `json:"generation"`
	State        domain.ReverseDNSState `json:"state"`
	RequestedAt  string                 `json:"requested_at"`
	AppliedAt    string                 `json:"applied_at,omitempty"`
	ErrorCode    string                 `json:"error_code,omitempty"`
}

type listServerReverseDNSView struct {
	Items []domain.ReverseDNSRecord `json:"items"`
}

type listServerReverseDNSProductView struct {
	Items []reverseDNSProductRecord `json:"items"`
}

type listServerReverseDNSResponse = routing.Either[listServerReverseDNSProductView, listServerReverseDNSView]

func listServerReverseDNSRoute(r *routes.Blueprint, h *handler) {
	r.Get("/reverse-dns", "", h.listServerReverseDNSHandler,
		routing.JSON[listServerReverseDNSResponse](200),
	)
}

func (server *handler) listServerReverseDNSHandler(w http.ResponseWriter, request *http.Request) {
	serverID, err := server.AuthorizeServerRead(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	items, err := server.Responder.Store.ListServerReverseDNS(request.Context(), serverID)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	if httpboundary.Principal(request).Role == domain.RoleUser {
		views := make([]reverseDNSProductRecord, len(items))
		for index := range items {
			views[index] = newReverseDNSProductRecord(items[index])
		}
		httpboundary.WriteJSON(w, http.StatusOK, listServerReverseDNSProductView{Items: views})
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, listServerReverseDNSView{Items: items})
}

type requestServerReverseDNSView struct {
	Record domain.ReverseDNSRecord `json:"record"`
	Reused bool                    `json:"reused"`
}

type requestServerReverseDNSProductView struct {
	Record reverseDNSProductRecord `json:"record"`
	Reused bool                    `json:"reused"`
}

type requestServerReverseDNSResponse = routing.Either[requestServerReverseDNSProductView, requestServerReverseDNSView]

func requestServerReverseDNSRoute(r *routes.Blueprint, h *handler) {
	r.Post("/reverse-dns", "", h.requestServerReverseDNSHandler,
		routing.Body[control.ReverseDNSRequestCreate](),
		routing.JSON[requestServerReverseDNSResponse](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) requestServerReverseDNSHandler(w http.ResponseWriter, request *http.Request) {
	var input control.ReverseDNSRequestCreate
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	item, reused, err := server.management.RequestReverseDNS(request.Context(), httpboundary.Principal(request),
		command, domain.ServerID(request.PathValue("serverID")), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	if httpboundary.Principal(request).Role == domain.RoleUser {
		httpboundary.WriteJSON(w, status, requestServerReverseDNSProductView{Record: newReverseDNSProductRecord(item), Reused: reused})
		return
	}
	httpboundary.WriteJSON(w, status, requestServerReverseDNSView{Record: item, Reused: reused})
}

func newReverseDNSProductRecord(item domain.ReverseDNSRecord) reverseDNSProductRecord {
	view := reverseDNSProductRecord{AssignmentID: item.AssignmentID, Address: item.Address.String(),
		Hostname: item.Hostname, Generation: item.Generation, State: item.State,
		RequestedAt: item.RequestedAt.UTC().Format(time.RFC3339Nano), ErrorCode: item.ErrorCode}
	if item.AppliedAt != nil {
		view.AppliedAt = item.AppliedAt.UTC().Format(time.RFC3339Nano)
	}
	return view
}
