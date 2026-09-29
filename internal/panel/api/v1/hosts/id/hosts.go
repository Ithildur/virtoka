package hostid

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	store "github.com/Ithildur/virtoka/internal/panel/store"
	"net/http"
	"strconv"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/nodeproto"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type hostRefreshRequest struct {
	Network    bool `json:"network"`
	MeterAudit bool `json:"meter_audit,omitempty"`
}

type hostCapacityPolicyRequest struct {
	ExpectedRevision uint64                    `json:"expected_revision"`
	Limits           domain.HostCapacityLimits `json:"limits"`
}

type hostKSMPolicyRequest struct {
	ExpectedRevision uint64 `json:"expected_revision"`
	Override         *bool  `json:"override,omitzero"`
}

type hostVirtualizationDefaultsRequest struct {
	ExpectedRevision uint64                             `json:"expected_revision"`
	Overrides        domain.HostVirtualizationOverrides `json:"overrides"`
}

type hostTrafficPolicyRequest struct {
	ExpectedRevision uint64                            `json:"expected_revision"`
	Overrides        domain.HostTrafficPolicyOverrides `json:"overrides"`
}

func updateHostSettingsRoute(r *routes.Blueprint, h *handler) {
	r.Patch("/settings", "", h.updateHostSettingsHandler, routing.Body[store.HostSettingsChange](), routing.JSON[domain.Host](200))
}

func (server *handler) updateHostSettingsHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "hosts:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	id, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input store.HostSettingsChange
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	actor := httpboundary.Principal(request)
	host, err := server.Responder.Store.UpdateHostSettings(request.Context(), id, input, domain.PrincipalRef{Kind: actor.Kind, ID: actor.ID, Role: actor.Role}, httpboundary.RequestID(request.Context()))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, server.ConnectedHost(host))
}

type listHostResourceOptionsView struct {
	Storages []store.HostStorageOption `json:"storages"`
	Networks []store.HostNetworkOption `json:"networks"`
}

func listHostResourceOptionsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/resource-options", "", h.listHostResourceOptionsHandler,
		routing.JSON[listHostResourceOptionsView](200),
	)
}

func (server *handler) listHostResourceOptionsHandler(w http.ResponseWriter, request *http.Request) {
	if err := server.RequireHostRead(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	hostID, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	storages, networks, err := server.Responder.Store.HostResourceOptions(request.Context(), hostID)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, listHostResourceOptionsView{Storages: storages, Networks: networks})
}

func getHostRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.getHostHandler,
		routing.JSON[domain.Host](200),
	)
}

func (server *handler) getHostHandler(w http.ResponseWriter, request *http.Request) {
	if err := server.RequireHostRead(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	id, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	host, err := server.Responder.Store.GetHost(request.Context(), id)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, server.ConnectedHost(host))
}

func getHostHealthRoute(r *routes.Blueprint, h *handler) {
	r.Get("/health", "", h.getHostHealthHandler,
		routing.JSON[domain.HostHealth](200),
	)
}

func (server *handler) getHostHealthHandler(w http.ResponseWriter, request *http.Request) {
	if err := server.RequireHostRead(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	id, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	health, err := server.Responder.Store.GetHostHealth(request.Context(), id)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, health)
}

func getHostVirtualizationRoute(r *routes.Blueprint, h *handler) {
	r.Get("/virtualization", "", h.getHostVirtualizationHandler,
		routing.JSON[store.HostVirtualization](200),
	)
}

func (server *handler) getHostVirtualizationHandler(w http.ResponseWriter, request *http.Request) {
	if err := server.RequireHostRead(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	id, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	facts, err := server.Responder.Store.GetHostVirtualization(request.Context(), id)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, facts)
}

func listHostInventoryRoute(r *routes.Blueprint, h *handler) {
	r.Get("/inventory", "", h.listHostInventoryHandler,
		routing.JSON[httpboundary.Page[domain.BackendInventory]](200),
		routing.Query("cursor", "limit"),
	)
}

func (server *handler) listHostInventoryHandler(w http.ResponseWriter, request *http.Request) {
	if err := server.RequireHostRead(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	id, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	after, limit, err := httpboundary.Pagination(request, 100, 500)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	items, err := server.Responder.Store.ListHostBackendInventory(request.Context(), id, after, limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(items) == limit {
		next = items[len(items)-1].ID
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.BackendInventory]{Items: items, NextCursor: next})
}

func getHostMeterStatusRoute(r *routes.Blueprint, h *handler) {
	r.Get("/meter", "", h.getHostMeterStatusHandler,
		routing.JSON[domain.HostMeterStatus](200),
	)
}

func (server *handler) getHostMeterStatusHandler(w http.ResponseWriter, request *http.Request) {
	if err := server.RequireHostRead(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	id, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status, err := server.Responder.Store.GetHostMeterStatus(request.Context(), id)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, status)
}

func listHostMeterHistoryRoute(r *routes.Blueprint, h *handler) {
	r.Get("/meter/history", "", h.listHostMeterHistoryHandler,
		routing.JSON[nodeproto.MeterHistoryListResponse](200),
		routing.Query("after", "from", "limit", "source_id", "through"),
	)
}

func (server *handler) listHostMeterHistoryHandler(w http.ResponseWriter, request *http.Request) {
	if err := server.RequireHostRead(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireScope(request, "usage:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator", "support"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	hostID, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	query := request.URL.Query()
	sourceID := domain.MeterSourceID(query.Get("source_id"))
	if sourceID == "" {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "source_id is required", Status: http.StatusBadRequest})
		return
	}
	source, err := server.Responder.Store.GetMeterSource(request.Context(), sourceID)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	if source.HostID != hostID {
		server.WriteError(w, request, control.ErrForbidden)
		return
	}
	through := httpboundary.RequestTime()
	if raw := query.Get("through"); raw != "" {
		through, err = time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "through is invalid", Status: http.StatusBadRequest})
			return
		}
	}
	from := through.Add(-6 * time.Hour)
	if raw := query.Get("from"); raw != "" {
		from, err = time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "from is invalid", Status: http.StatusBadRequest})
			return
		}
	}
	limit := uint64(120)
	if raw := query.Get("limit"); raw != "" {
		limit, err = strconv.ParseUint(raw, 10, 16)
		if err != nil {
			server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "limit is invalid", Status: http.StatusBadRequest})
			return
		}
	}
	var cursor uint64
	if raw := query.Get("after"); raw != "" {
		cursor, err = strconv.ParseUint(raw, 10, 64)
		if err != nil {
			server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "history cursor is invalid", Status: http.StatusBadRequest})
			return
		}
	}
	historyRequest := nodeproto.MeterHistoryListRequest{
		InstallationID: source.InstallationID, SourceID: source.ID,
		From: from.UTC(), Through: through.UTC(), AfterCursor: cursor, Limit: uint16(limit),
	}
	if historyRequest.Validate() != nil {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "Meter history range is invalid", Status: http.StatusBadRequest})
		return
	}
	history, err := server.hosts.ReadMeterHistory(request.Context(), hostID, historyRequest)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, history)
}

type getHostRemovalBlockersView struct {
	Blockers []store.HostRemovalBlocker `json:"blockers"`
}

func getHostRemovalBlockersRoute(r *routes.Blueprint, h *handler) {
	r.Get("/removal-blockers", "", h.getHostRemovalBlockersHandler,
		routing.JSON[getHostRemovalBlockersView](200),
	)
}

func (server *handler) getHostRemovalBlockersHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "hosts:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	id, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	blockers, err := server.Responder.Store.HostRemovalBlockerDetails(request.Context(), id, "")
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, getHostRemovalBlockersView{Blockers: blockers})
}

func updateHostCapacityPolicyRoute(r *routes.Blueprint, h *handler) {
	r.Patch("/capacity-policy", "", h.updateHostCapacityPolicyHandler,
		routing.Body[hostCapacityPolicyRequest](),
		routing.JSON[domain.Host](200),
	)
}

func (server *handler) updateHostCapacityPolicyHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "hosts:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	hostID, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input hostCapacityPolicyRequest
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	actor := httpboundary.Principal(request)
	host, err := server.Responder.Store.UpdateHostCapacityPolicy(request.Context(), hostID,
		input.ExpectedRevision, input.Limits,
		domain.PrincipalRef{Kind: actor.Kind, ID: actor.ID, Role: actor.Role}, httpboundary.RequestID(request.Context()))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, server.ConnectedHost(host))
}

func updateHostKSMPolicyRoute(r *routes.Blueprint, h *handler) {
	r.Patch("/ksm-policy", "", h.updateHostKSMPolicyHandler,
		routing.Body[hostKSMPolicyRequest](),
		routing.JSON[domain.Host](200),
	)
}

func (server *handler) updateHostKSMPolicyHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "hosts:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	hostID, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input hostKSMPolicyRequest
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	actor := httpboundary.Principal(request)
	host, err := server.Responder.Store.UpdateHostKSMPolicy(request.Context(), hostID,
		input.ExpectedRevision, input.Override,
		domain.PrincipalRef{Kind: actor.Kind, ID: actor.ID, Role: actor.Role}, httpboundary.RequestID(request.Context()))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, server.ConnectedHost(host))
}

func updateHostVirtualizationDefaultsRoute(r *routes.Blueprint, h *handler) {
	r.Patch("/virtualization-defaults", "", h.updateHostVirtualizationDefaultsHandler,
		routing.Body[hostVirtualizationDefaultsRequest](),
		routing.JSON[domain.Host](200),
	)
}

func (server *handler) updateHostVirtualizationDefaultsHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "hosts:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	hostID, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input hostVirtualizationDefaultsRequest
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	actor := httpboundary.Principal(request)
	host, err := server.Responder.Store.UpdateHostVirtualizationDefaults(request.Context(), hostID,
		input.ExpectedRevision, input.Overrides,
		domain.PrincipalRef{Kind: actor.Kind, ID: actor.ID, Role: actor.Role}, httpboundary.RequestID(request.Context()))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, server.ConnectedHost(host))
}

func updateHostTrafficPolicyRoute(r *routes.Blueprint, h *handler) {
	r.Patch("/traffic-policy", "", h.updateHostTrafficPolicyHandler,
		routing.Body[hostTrafficPolicyRequest](),
		routing.JSON[domain.Host](200),
	)
}

func (server *handler) updateHostTrafficPolicyHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "hosts:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	hostID, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input hostTrafficPolicyRequest
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	actor := httpboundary.Principal(request)
	host, err := server.Responder.Store.UpdateHostTrafficPolicy(request.Context(), hostID,
		input.ExpectedRevision, input.Overrides,
		domain.PrincipalRef{Kind: actor.Kind, ID: actor.ID, Role: actor.Role}, httpboundary.RequestID(request.Context()))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, server.ConnectedHost(host))
}

func getHostDefaultStateRoute(r *routes.Blueprint, h *handler) {
	r.Get("/default-revisions/current", "", h.getHostDefaultStateHandler,
		routing.JSON[domain.HostDefaultState](200),
	)
}

func (server *handler) getHostDefaultStateHandler(w http.ResponseWriter, request *http.Request) {
	if err := server.RequireHostRead(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	hostID, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	state, err := server.Responder.Store.HostDefaultState(request.Context(), hostID)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, state)
}

type publishHostDefaultView struct {
	Publication domain.HostDefaultPublication `json:"publication"`
	Reused      bool                          `json:"reused"`
}

func publishHostDefaultRoute(r *routes.Blueprint, h *handler) {
	r.Post("/default-revisions", "", h.publishHostDefaultHandler,
		routing.Body[control.HostDefaultPublish](),
		routing.JSON[publishHostDefaultView](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) publishHostDefaultHandler(w http.ResponseWriter, request *http.Request) {
	var input control.HostDefaultPublish
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	hostID, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	publication, reused, err := server.management.PublishHostDefault(request.Context(),
		httpboundary.Principal(request), command, hostID, input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, publishHostDefaultView{Publication: publication, Reused: reused})
}

func refreshHostRoute(r *routes.Blueprint, h *handler) {
	r.Post("/refresh", "", h.refreshHostHandler,
		routing.Body[hostRefreshRequest](),
		routing.JSON[domain.HostHealth](200),
	)
}

func (server *handler) refreshHostHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "hosts:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	id, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input hostRefreshRequest
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if input.MeterAudit {
		if err := server.meterAudit.AuditMeter(request.Context(), id); err != nil {
			server.WriteError(w, request, err)
			return
		}
	}
	if err := server.hosts.Refresh(request.Context(), id, input.Network); err != nil {
		server.WriteError(w, request, err)
		return
	}
	health, err := server.Responder.Store.GetHostHealth(request.Context(), id)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, health)
}
