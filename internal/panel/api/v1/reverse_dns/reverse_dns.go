package reversedns

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func listReverseDNSReviewRoute(r *routes.Blueprint, h *handler) {
	r.Get("/requests", "", h.listReverseDNSReviewHandler,
		routing.JSON[httpboundary.Page[domain.ReverseDNSRecord]](200),
		routing.Query("cursor", "limit"),
	)
}

func (server *handler) listReverseDNSReviewHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "providers:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, string(domain.RoleAdministrator), string(domain.RoleOperator)); err != nil {
		server.WriteError(w, request, err)
		return
	}
	rawCursor, limit, err := httpboundary.Pagination(request, 50, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	const scope = "reverse-dns-review"
	after, err := httpboundary.DecodeListCursor(rawCursor, scope)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	items, err := server.Responder.Store.ListReverseDNSReview(request.Context(), after, limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(items) == limit {
		last := items[len(items)-1]
		next = httpboundary.EncodeListCursor(scope, last.RequestedAt, last.ID)
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.ReverseDNSRecord]{Items: items, NextCursor: next})
}

type reviewReverseDNSView struct {
	Record domain.ReverseDNSRecord `json:"record"`
	Reused bool                    `json:"reused"`
}

func reviewReverseDNSRoute(r *routes.Blueprint, h *handler) {
	r.Post("/requests/{requestID}/reviews", "", h.reviewReverseDNSHandler,
		routing.Body[control.ReverseDNSReview](),
		routing.JSON[reviewReverseDNSView](200),
		routing.Idempotency(),
	)
}

func (server *handler) reviewReverseDNSHandler(w http.ResponseWriter, request *http.Request) {
	var input control.ReverseDNSReview
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	item, reused, err := server.management.ReviewReverseDNS(request.Context(), httpboundary.Principal(request),
		command, request.PathValue("requestID"), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, reviewReverseDNSView{Record: item, Reused: reused})
}

type retryReverseDNSView struct {
	Record domain.ReverseDNSRecord `json:"record"`
	Reused bool                    `json:"reused"`
}

type retryReverseDNSInput struct{}

func retryReverseDNSRoute(r *routes.Blueprint, h *handler) {
	r.Post("/requests/{requestID}/retry", "", h.retryReverseDNSHandler,
		routing.Body[retryReverseDNSInput](),
		routing.JSON[retryReverseDNSView](200),
		routing.Idempotency(),
	)
}

func (server *handler) retryReverseDNSHandler(w http.ResponseWriter, request *http.Request) {
	var input retryReverseDNSInput
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	item, reused, err := server.management.RetryReverseDNS(request.Context(), httpboundary.Principal(request),
		command, request.PathValue("requestID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, retryReverseDNSView{Record: item, Reused: reused})
}
