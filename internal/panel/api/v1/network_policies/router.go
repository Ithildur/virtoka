package networkpolicies

import (
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

// Routes declares the platform network policy endpoints.
func Routes(responder *httpboundary.Responder) *routes.Blueprint {
	r := routes.NewBlueprint()
	getNetworkPolicyBaselineRoute(r, responder)
	return r
}

type getNetworkPolicyBaselineView struct {
	Revision string `json:"revision"`
}

func getNetworkPolicyBaselineRoute(r *routes.Blueprint, responder *httpboundary.Responder) {
	r.Get("/baseline", "", getNetworkPolicyBaselineHandler(responder),
		routing.JSON[getNetworkPolicyBaselineView](http.StatusOK),
	)
}

func getNetworkPolicyBaselineHandler(responder *httpboundary.Responder) http.HandlerFunc {
	return func(w http.ResponseWriter, request *http.Request) {
		if err := httpresource.RequireNetworkPolicyRead(request); err != nil {
			responder.WriteError(w, request, err)
			return
		}
		httpboundary.WriteJSON(w, http.StatusOK, getNetworkPolicyBaselineView{Revision: domain.PlatformNetworkBaselineV1})
	}
}
