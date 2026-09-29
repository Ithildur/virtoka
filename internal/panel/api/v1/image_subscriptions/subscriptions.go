package imagesubscriptions

import (
	"fmt"
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/imagecatalog"
	"github.com/Ithildur/virtoka/internal/panel/routing"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

type subscriptionsView struct {
	Items []store.ImageSubscription `json:"items"`
}

func listRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.listHandler, routing.JSON[subscriptionsView](200))
}

func (h *handler) listHandler(w http.ResponseWriter, r *http.Request) {
	if err := httpboundary.RequireScope(r, "images:read"); err != nil {
		h.WriteError(w, r, err)
		return
	}
	if err := httpboundary.RequireRole(r, "administrator", "operator", "support", "viewer"); err != nil {
		h.WriteError(w, r, err)
		return
	}
	items, err := h.Store.ImageSubscriptions(r.Context())
	if err != nil {
		h.WriteError(w, r, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, subscriptionsView{Items: items})
}

func requireWriter(r *http.Request) error {
	if err := httpboundary.RequireScope(r, "images:write"); err != nil {
		return err
	}
	return httpboundary.RequireRole(r, "administrator", "operator")
}

func actor(r *http.Request) domain.PrincipalRef {
	p := httpboundary.Principal(r)
	return domain.PrincipalRef{Kind: p.Kind, ID: p.ID, Role: p.Role}
}

func importRoute(r *routes.Blueprint, h *handler) {
	r.Post("", "", h.importHandler, routing.Body[imagecatalog.ImportRequest](), routing.Empty(204))
}

func (h *handler) importHandler(w http.ResponseWriter, r *http.Request) {
	if err := requireWriter(r); err != nil {
		h.WriteError(w, r, err)
		return
	}
	var input imagecatalog.ImportRequest
	if err := httpboundary.DecodeJSON(r, &input); err != nil {
		h.WriteError(w, r, err)
		return
	}
	if err := h.imageCatalog.Import(r.Context(), input, actor(r)); err != nil {
		h.WriteError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func syncRoute(r *routes.Blueprint, h *handler) {
	r.Post("/{subscriptionID}/sync", "", h.syncHandler, routing.Empty(204))
}

func (h *handler) syncHandler(w http.ResponseWriter, r *http.Request) {
	if err := requireWriter(r); err != nil {
		h.WriteError(w, r, err)
		return
	}
	if err := h.imageCatalog.Sync(r.Context(), r.PathValue("subscriptionID")); err != nil {
		h.WriteError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type enabledInput struct {
	Enabled *bool `json:"enabled"`
}

func enabledRoute(r *routes.Blueprint, h *handler) {
	r.Patch("/{subscriptionID}/enabled", "", h.enabledHandler, routing.Body[enabledInput](), routing.Empty(204))
}

func (h *handler) enabledHandler(w http.ResponseWriter, r *http.Request) {
	if err := requireWriter(r); err != nil {
		h.WriteError(w, r, err)
		return
	}
	var input enabledInput
	if err := httpboundary.DecodeJSON(r, &input); err != nil {
		h.WriteError(w, r, err)
		return
	}
	if input.Enabled == nil {
		h.WriteError(w, r, fmt.Errorf("%w: enabled is required", store.ErrInvalid))
		return
	}
	if err := h.Store.SetImageSubscriptionEnabled(r.Context(), r.PathValue("subscriptionID"), *input.Enabled,
		actor(r), httpboundary.RequestID(r.Context())); err != nil {
		h.WriteError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
