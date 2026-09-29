package serverid

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func getPVEGuestLockRoute(r *routes.Blueprint, h *handler) {
	r.Get("/pve-lock", "", h.getPVEGuestLockHandler, routing.JSON[control.PVEGuestLock](200))
}

func (h *handler) getPVEGuestLockHandler(w http.ResponseWriter, request *http.Request) {
	lock, err := h.operations.InspectPVELock(request.Context(), httpboundary.Principal(request), domain.ServerID(request.PathValue("serverID")))
	if err != nil {
		h.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, lock)
}

type unlockPVEGuestView struct {
	Operation httpresource.OperationView `json:"operation"`
	Reused    bool                       `json:"reused"`
}

func unlockPVEGuestRoute(r *routes.Blueprint, h *handler) {
	r.Post("/unlock", "", h.unlockPVEGuestHandler, routing.Body[domain.UnlockServerIntent](),
		routing.JSON[unlockPVEGuestView](200, 202), routing.Idempotency())
}

func (h *handler) unlockPVEGuestHandler(w http.ResponseWriter, request *http.Request) {
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		h.WriteError(w, request, err)
		return
	}
	var input domain.UnlockServerIntent
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		h.WriteError(w, request, err)
		return
	}
	operation, reused, err := h.operations.UnlockPVEGuest(request.Context(), httpboundary.Principal(request),
		domain.ServerID(request.PathValue("serverID")), input, key, httpboundary.RequestID(request.Context()))
	if err != nil {
		h.WriteError(w, request, err)
		return
	}
	status := http.StatusAccepted
	if reused {
		status = http.StatusOK
	}
	httpresource.WriteOperationResult(w, request, status, operation, reused)
}
