package networks

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

func listEmergencyNetworkBlocksRoute(r *routes.Blueprint, h *handler) {
	r.Get("/emergency-blocks", "", h.listEmergencyNetworkBlocksHandler,
		routing.JSON[httpboundary.Page[store.EmergencyNetworkBlockView]](200),
		routing.Query("cursor", "limit"),
	)
}

func (server *handler) listEmergencyNetworkBlocksHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "settings:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator", "support", "viewer"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	after, limit, err := httpboundary.Pagination(request, 50, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	blocks, err := server.Responder.Store.ListEmergencyNetworkBlocks(request.Context(),
		domain.EmergencyNetworkBlockID(after), limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(blocks) == limit {
		next = string(blocks[len(blocks)-1].ID)
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[store.EmergencyNetworkBlockView]{Items: blocks, NextCursor: next})
}

func getEmergencyNetworkBlockRoute(r *routes.Blueprint, h *handler) {
	r.Get("/emergency-blocks/{blockID}", "", h.getEmergencyNetworkBlockHandler,
		routing.JSON[store.EmergencyNetworkBlockView](200),
	)
}

func (server *handler) getEmergencyNetworkBlockHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "settings:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator", "support", "viewer"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	block, err := server.Responder.Store.GetEmergencyNetworkBlock(request.Context(),
		domain.EmergencyNetworkBlockID(request.PathValue("blockID")))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, block)
}

type createEmergencyNetworkBlockView struct {
	Result store.EmergencyNetworkBlockResult `json:"result"`
	Reused bool                              `json:"reused"`
}

func createEmergencyNetworkBlockRoute(r *routes.Blueprint, h *handler) {
	r.Post("/emergency-blocks", "", h.createEmergencyNetworkBlockHandler,
		routing.Body[control.EmergencyNetworkBlockCreate](),
		routing.JSON[createEmergencyNetworkBlockView](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) createEmergencyNetworkBlockHandler(w http.ResponseWriter, request *http.Request) {
	var input control.EmergencyNetworkBlockCreate
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	result, reused, err := server.management.CreateEmergencyNetworkBlock(request.Context(),
		httpboundary.Principal(request), command, input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, createEmergencyNetworkBlockView{Result: result, Reused: reused})
}

func approveEmergencyNetworkBlockRoute(r *routes.Blueprint, h *handler) {
	r.Post("/emergency-blocks/{blockID}/approval", "", h.approveEmergencyNetworkBlockHandler,
		routing.Body[control.EmergencyNetworkBlockDecision](), routing.JSON[createEmergencyNetworkBlockView](200), routing.Idempotency())
}

func (server *handler) approveEmergencyNetworkBlockHandler(w http.ResponseWriter, request *http.Request) {
	server.decideEmergencyNetworkBlock(w, request, true)
}

func revokeEmergencyNetworkBlockRoute(r *routes.Blueprint, h *handler) {
	r.Post("/emergency-blocks/{blockID}/revocation", "", h.revokeEmergencyNetworkBlockHandler,
		routing.Body[control.EmergencyNetworkBlockDecision](), routing.JSON[createEmergencyNetworkBlockView](200), routing.Idempotency())
}

func (server *handler) revokeEmergencyNetworkBlockHandler(w http.ResponseWriter, request *http.Request) {
	server.decideEmergencyNetworkBlock(w, request, false)
}

func (server *handler) decideEmergencyNetworkBlock(w http.ResponseWriter, request *http.Request, approve bool) {
	var input control.EmergencyNetworkBlockDecision
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	id := domain.EmergencyNetworkBlockID(request.PathValue("blockID"))
	var result store.EmergencyNetworkBlockResult
	var reused bool
	if approve {
		result, reused, err = server.management.ApproveEmergencyNetworkBlock(request.Context(),
			httpboundary.Principal(request), command, id, input)
	} else {
		result, reused, err = server.management.RevokeEmergencyNetworkBlock(request.Context(),
			httpboundary.Principal(request), command, id, input)
	}
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, createEmergencyNetworkBlockView{Result: result, Reused: reused})
}
