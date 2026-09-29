package serverid

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	nodeproto "github.com/Ithildur/virtoka/internal/nodeproto"
	"net/http"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
	"github.com/Ithildur/virtoka/internal/panel/store"
	time "time"
)

type configurationPlanInput struct {
	Desired domain.ServerConfigurationValue `json:"desired"`
}

type nativeConfigRolloutInput struct {
	PendingRevision domain.NativeConfigRevisionID `json:"pending_revision_id"`
	PlanDigest      string                        `json:"plan_digest"`
}

type nativeNormalizationExecutionInput struct {
	PlanDigest string `json:"plan_digest"`
}

func getServerConfigurationRoute(r *routes.Blueprint, h *handler) {
	r.Get("/configuration", "", h.getServerConfigurationHandler,
		routing.JSON[domain.ServerConfiguration](200),
	)
}

func (server *handler) getServerConfigurationHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	configuration, err := server.configurations.Current(request.Context(), httpboundary.Principal(request),
		domain.ServerID(request.PathValue("serverID")))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, configuration)
}

type getServerAddressesView struct {
	Addresses  []string  `json:"addresses"`
	CapturedAt time.Time `json:"captured_at"`
}

type getServerAddressesResponse = routing.Either[getServerAddressesView, nodeproto.ServerAddressesResponse]

func getServerAddressesRoute(r *routes.Blueprint, h *handler) {
	r.Get("/addresses", "", h.getServerAddressesHandler,
		routing.JSON[getServerAddressesResponse](200),
	)
}

func (server *handler) getServerAddressesHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	addresses, err := server.configurations.Addresses(request.Context(), httpboundary.Principal(request),
		domain.ServerID(request.PathValue("serverID")))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	if httpboundary.Principal(request).Role == domain.RoleUser {
		values := make([]string, 0)
		for _, network := range addresses.Interfaces {
			values = append(values, network.Addresses...)
		}
		httpboundary.WriteJSON(w, http.StatusOK, getServerAddressesView{Addresses: values, CapturedAt: addresses.CapturedAt})
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, addresses)
}

func planServerConfigurationRoute(r *routes.Blueprint, h *handler) {
	r.Post("/configuration-plans", "", h.planServerConfigurationHandler,
		routing.Body[configurationPlanInput](),
		routing.JSON[domain.ServerConfigurationPlan](200),
	)
}

func (server *handler) planServerConfigurationHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input configurationPlanInput
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	plan, err := server.configurations.Plan(request.Context(), httpboundary.Principal(request),
		domain.ServerID(request.PathValue("serverID")), input.Desired)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, plan)
}

type changeServerConfigurationView struct {
	Operation domain.Operation `json:"operation"`
	Reused    bool             `json:"reused"`
}

func changeServerConfigurationRoute(r *routes.Blueprint, h *handler) {
	r.Post("/configuration-changes", "", h.changeServerConfigurationHandler,
		routing.Body[domain.ServerConfigurationChange](),
		routing.JSON[changeServerConfigurationView](200, 202),
		routing.Idempotency(),
	)
}

func (server *handler) changeServerConfigurationHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var change domain.ServerConfigurationChange
	if err := httpboundary.DecodeJSON(request, &change); err != nil {
		server.WriteError(w, request, err)
		return
	}
	serverID := domain.ServerID(request.PathValue("serverID"))
	operation, reused, err := server.configurations.Submit(request.Context(), httpboundary.Principal(request), control.ServerActionRequest{
		ServerID: serverID, IdempotencyKey: key, RequestID: httpboundary.RequestID(request.Context()),
	}, change)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusAccepted
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, changeServerConfigurationView{Operation: operation, Reused: reused})
}

type changeNativeConfigTrackingView struct {
	State  domain.NativeConfigState `json:"state"`
	Reused bool                     `json:"reused"`
}

func changeNativeConfigTrackingRoute(r *routes.Blueprint, h *handler) {
	r.Patch("/native-config-tracking", "", h.changeNativeConfigTrackingHandler,
		routing.Body[control.NativeConfigTrackingChange](),
		routing.JSON[changeNativeConfigTrackingView](200),
		routing.Idempotency(),
	)
}

func (server *handler) changeNativeConfigTrackingHandler(w http.ResponseWriter, request *http.Request) {
	var input control.NativeConfigTrackingChange
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	state, reused, err := server.management.ChangeNativeConfigTracking(request.Context(),
		httpboundary.Principal(request), command, domain.ServerID(request.PathValue("serverID")), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, changeNativeConfigTrackingView{State: state, Reused: reused})
}

func getNativeConfigStateRoute(r *routes.Blueprint, h *handler) {
	r.Get("/native-config-state", "", h.getNativeConfigStateHandler,
		routing.JSON[domain.NativeConfigState](200),
	)
}

func (server *handler) getNativeConfigStateHandler(w http.ResponseWriter, request *http.Request) {
	state, err := server.configurations.NativeState(request.Context(), httpboundary.Principal(request),
		domain.ServerID(request.PathValue("serverID")))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, state)
}

func getNativeConfigRolloutPlanRoute(r *routes.Blueprint, h *handler) {
	r.Get("/native-config-rollout-plan", "", h.getNativeConfigRolloutPlanHandler,
		routing.JSON[control.NativeConfigRolloutPlan](200),
	)
}

func (server *handler) getNativeConfigRolloutPlanHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	plan, ok, err := server.configurations.PendingNativePlan(request.Context(), httpboundary.Principal(request),
		domain.ServerID(request.PathValue("serverID")))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	if !ok {
		server.WriteError(w, request, store.ErrNotFound)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, plan)
}

type rolloutNativeConfigView struct {
	Operation domain.Operation `json:"operation"`
	Reused    bool             `json:"reused"`
}

func rolloutNativeConfigRoute(r *routes.Blueprint, h *handler) {
	r.Post("/native-config-rollouts", "", h.rolloutNativeConfigHandler,
		routing.Body[nativeConfigRolloutInput](),
		routing.JSON[rolloutNativeConfigView](200, 202),
		routing.Idempotency(),
	)
}

func (server *handler) rolloutNativeConfigHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input nativeConfigRolloutInput
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	operation, reused, err := server.configurations.SubmitPendingNative(request.Context(),
		httpboundary.Principal(request), control.NativeConfigRolloutRequest{
			ServerID: domain.ServerID(request.PathValue("serverID")), PendingRevision: input.PendingRevision,
			PlanDigest: input.PlanDigest, IdempotencyKey: key, RequestID: httpboundary.RequestID(request.Context()),
		})
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusAccepted
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, rolloutNativeConfigView{Operation: operation, Reused: reused})
}

func planNativeNormalizationRoute(r *routes.Blueprint, h *handler) {
	r.Post("/normalization-plans", "", h.planNativeNormalizationHandler,
		routing.Body[domain.NativeNormalizationSelection](),
		routing.JSON[domain.NativeNormalizationPlan](200),
	)
}

func (server *handler) planNativeNormalizationHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	var selection domain.NativeNormalizationSelection
	if err := httpboundary.DecodeJSON(request, &selection); err != nil {
		server.WriteError(w, request, err)
		return
	}
	plan, err := server.configurations.PlanNativeNormalization(request.Context(), httpboundary.Principal(request),
		domain.ServerID(request.PathValue("serverID")), selection)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, plan)
}

func getNativeNormalizationPlanRoute(r *routes.Blueprint, h *handler) {
	r.Get("/normalization-plans/{planID}", "", h.getNativeNormalizationPlanHandler,
		routing.JSON[domain.NativeNormalizationPlan](200),
	)
}

func (server *handler) getNativeNormalizationPlanHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	plan, err := server.configurations.NativeNormalizationPlan(request.Context(), httpboundary.Principal(request),
		domain.ServerID(request.PathValue("serverID")),
		domain.NativeNormalizationPlanID(request.PathValue("planID")))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, plan)
}

type executeNativeNormalizationView struct {
	Operation domain.Operation `json:"operation"`
	Reused    bool             `json:"reused"`
}

func executeNativeNormalizationRoute(r *routes.Blueprint, h *handler) {
	r.Post("/normalization-plans/{planID}/execution", "", h.executeNativeNormalizationHandler,
		routing.Body[nativeNormalizationExecutionInput](),
		routing.JSON[executeNativeNormalizationView](200, 202),
		routing.Idempotency(),
	)
}

func (server *handler) executeNativeNormalizationHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input nativeNormalizationExecutionInput
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	operation, reused, err := server.configurations.SubmitNativeNormalization(request.Context(),
		httpboundary.Principal(request), control.NativeNormalizationSubmitRequest{
			ServerID:   domain.ServerID(request.PathValue("serverID")),
			PlanID:     domain.NativeNormalizationPlanID(request.PathValue("planID")),
			PlanDigest: input.PlanDigest, IdempotencyKey: key,
			RequestID: httpboundary.RequestID(request.Context()),
		})
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusAccepted
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, executeNativeNormalizationView{Operation: operation, Reused: reused})
}
