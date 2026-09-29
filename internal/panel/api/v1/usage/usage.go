package usage

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

type customerCycle struct {
	ID                           string                    `json:"id"`
	ServerID                     domain.ServerID           `json:"server_id"`
	ServerName                   string                    `json:"server_name"`
	OwnerID                      domain.UserID             `json:"owner_id"`
	OwnerName                    string                    `json:"owner_name"`
	PlanName                     string                    `json:"plan_name"`
	StartedAt                    time.Time                 `json:"started_at"`
	ScheduledEndAt               time.Time                 `json:"scheduled_end_at"`
	EndsAt                       time.Time                 `json:"ends_at"`
	CycleMonths                  uint16                    `json:"cycle_months"`
	Direction                    domain.TrafficDirection   `json:"direction"`
	State                        domain.UsageCycleState    `json:"state"`
	IngressBytes                 domain.Bytes              `json:"ingress_bytes"`
	EgressBytes                  domain.Bytes              `json:"egress_bytes"`
	CountedBytes                 domain.Bytes              `json:"counted_bytes"`
	IncludedBytes                domain.Bytes              `json:"included_bytes"`
	WarningThresholdsBasisPoints []uint16                  `json:"warning_thresholds_basis_points"`
	Enforcement                  domain.TrafficEnforcement `json:"enforcement"`
	EnforcementRateKbps          uint32                    `json:"enforcement_rate_kbps"`
	OverageBytes                 domain.Bytes              `json:"overage_bytes"`
	QuotaCountedBytes            domain.Bytes              `json:"quota_counted_bytes"`
	QuotaReachedThresholds       []uint16                  `json:"quota_reached_thresholds"`
	QuotaEnforced                bool                      `json:"quota_enforced"`
	QuotaObservedAt              *time.Time                `json:"quota_observed_at,omitempty"`
	QuotaAppliedAt               *time.Time                `json:"quota_applied_at,omitempty"`
	FinalizedAt                  *time.Time                `json:"finalized_at,omitempty"`
}

func newCustomerCycle(c domain.UsageCycle) customerCycle {
	return customerCycle{
		ID: c.ID, ServerID: c.ServerID, ServerName: c.ServerName, OwnerID: c.OwnerID, OwnerName: c.OwnerName,
		PlanName: c.PlanName, StartedAt: c.StartedAt, ScheduledEndAt: c.ScheduledEndAt, EndsAt: c.EndsAt,
		CycleMonths: c.CycleMonths, Direction: c.Direction, State: c.State, FinalizedAt: c.FinalizedAt,
		IngressBytes: c.IngressBytes, EgressBytes: c.EgressBytes, CountedBytes: c.CountedBytes,
		IncludedBytes: c.IncludedBytes, OverageBytes: c.OverageBytes, WarningThresholdsBasisPoints: c.WarningThresholdsBasisPoints,
		Enforcement: c.Enforcement, EnforcementRateKbps: c.EnforcementRateKbps, QuotaCountedBytes: c.QuotaCountedBytes,
		QuotaReachedThresholds: c.QuotaReachedThresholds, QuotaEnforced: c.QuotaEnforced,
		QuotaObservedAt: c.QuotaObservedAt, QuotaAppliedAt: c.QuotaAppliedAt,
	}
}

type listUsageCyclesResponse = routing.Either[httpboundary.Page[customerCycle], httpboundary.Page[domain.UsageCycle]]

func listUsageCyclesRoute(r *routes.Blueprint, h *handler) {
	r.Get("/cycles", "", h.listUsageCyclesHandler,
		routing.JSON[listUsageCyclesResponse](200),
		routing.Query("cursor", "limit", "server_id", "state", "q", "match"),
	)
}

func (server *handler) listUsageCyclesHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "usage:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	rawCursor, limit, err := httpboundary.Pagination(request, 50, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	search, err := httpboundary.ListSearch(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	actor := httpboundary.Principal(request)
	filter := store.UsageCycleFilter{
		ListSearch: search,
		UserID:     httpboundary.OwnerBoundary(actor),
		ServerID:   domain.ServerID(request.URL.Query().Get("server_id")),
		State:      domain.UsageCycleState(request.URL.Query().Get("state")),
	}
	if actor.Role == domain.RoleUser && filter.UserID == "" {
		server.WriteError(w, request, control.ErrForbidden)
		return
	}
	if filter.ServerID != "" {
		if err := server.AuthorizeServerAction(request, filter.ServerID, domain.ActionServerUsageRead); err != nil {
			server.WriteError(w, request, err)
			return
		}
	}
	scope := "usage-cycles:" + string(filter.UserID) + ":" + string(filter.ServerID) + ":" + string(filter.State) + ":" + filter.Query
	if len(search.Matches) != 0 {
		scope += "\x00" + strings.Join(search.Matches, ",")
	}
	after, err := httpboundary.DecodeListCursor(rawCursor, scope)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	cycles, err := server.Responder.Store.ListUsageCycles(request.Context(), filter, after, limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(cycles) == limit {
		last := cycles[len(cycles)-1]
		next = httpboundary.EncodeListCursor(scope, last.StartedAt, last.ID)
	}
	if actor.Role == domain.RoleUser {
		items := make([]customerCycle, len(cycles))
		for i, cycle := range cycles {
			items[i] = newCustomerCycle(cycle)
		}
		httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[customerCycle]{Items: items, NextCursor: next})
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.UsageCycle]{Items: cycles, NextCursor: next})
}

func listHostUsageRoute(r *routes.Blueprint, h *handler) {
	r.Get("/hosts", "", h.listHostUsageHandler,
		routing.JSON[httpboundary.Page[domain.HostUsageSummary]](200),
		routing.Query("cursor", "limit", "q", "match"),
	)
}

func (server *handler) listHostUsageHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "usage:read"); err != nil {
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
	var afterID domain.HostID
	if after != "" {
		value, parseErr := strconv.ParseInt(after, 10, 64)
		if parseErr != nil || value < 0 {
			server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "host cursor is invalid", Status: http.StatusBadRequest})
			return
		}
		afterID = domain.HostID(value)
	}
	end := time.Now().UTC()
	start := end.AddDate(0, 0, -30)
	search, err := httpboundary.ListSearch(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	items, err := server.Responder.Store.ListHostUsageSummaries(request.Context(), afterID, limit, start, end, search)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(items) == limit {
		next = strconv.FormatInt(int64(items[len(items)-1].HostID), 10)
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.HostUsageSummary]{Items: items, NextCursor: next})
}

type usageCycleView struct {
	Cycle customerCycle `json:"cycle"`
}

type getUsageCycleResponse = routing.Either[usageCycleView, domain.UsageCycleDetail]

func getUsageCycleRoute(r *routes.Blueprint, h *handler) {
	r.Get("/cycles/{cycleID}", "", h.getUsageCycleHandler,
		routing.JSON[getUsageCycleResponse](200),
	)
}

func (server *handler) getUsageCycleHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "usage:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	ctx := request.Context()
	id := request.PathValue("cycleID")
	customer := httpboundary.Principal(request).Role == domain.RoleUser
	var detail domain.UsageCycleDetail
	var err error
	if customer {
		detail.Cycle, err = server.Responder.Store.GetUsageCycle(ctx, id)
	} else {
		detail, err = server.Responder.Store.GetUsageCycleDetail(ctx, id)
	}
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := server.AuthorizeServerAction(request, detail.Cycle.ServerID, domain.ActionServerUsageRead); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if customer {
		visible, err := server.Responder.Store.UsageCycleOwnedByCurrentAssignment(ctx,
			detail.Cycle.ID, httpboundary.RequestTime())
		if err != nil {
			server.WriteError(w, request, err)
			return
		}
		if !visible {
			server.WriteError(w, request, control.ErrForbidden)
			return
		}
		httpboundary.WriteJSON(w, http.StatusOK, usageCycleView{Cycle: newCustomerCycle(detail.Cycle)})
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, detail)
}

type exportUsageCycleView struct {
	SchemaVersion int                      `json:"schema_version"`
	Cycle         domain.UsageCycle        `json:"cycle"`
	LineItems     []domain.UsageLineItem   `json:"line_items"`
	Adjustments   []domain.UsageAdjustment `json:"adjustments"`
}

// The Panel omits export controls. Keep the endpoint available for API consumers.
func exportUsageCycleRoute(r *routes.Blueprint, h *handler) {
	r.Get("/cycles/{cycleID}/export", "", h.exportUsageCycleHandler,
		routing.JSON[exportUsageCycleView](200),
	)
}

func (server *handler) exportUsageCycleHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "usage:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	detail, err := server.Responder.Store.GetUsageCycleDetail(request.Context(), request.PathValue("cycleID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := server.AuthorizeServerAction(request, detail.Cycle.ServerID, domain.ActionServerUsageRead); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if httpboundary.Principal(request).Role == domain.RoleUser {
		visible, err := server.Responder.Store.UsageCycleOwnedByCurrentAssignment(request.Context(),
			detail.Cycle.ID, httpboundary.RequestTime())
		if err != nil {
			server.WriteError(w, request, err)
			return
		}
		if !visible {
			server.WriteError(w, request, control.ErrForbidden)
			return
		}
	}
	if detail.Cycle.State != domain.UsageCycleStateFinalized {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorConflict, Message: "only a finalized Usage Cycle can be exported", Status: http.StatusConflict})
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, exportUsageCycleView{SchemaVersion: 1, Cycle: detail.Cycle, LineItems: detail.LineItems, Adjustments: detail.Adjustments})
}

func getUsageEvidenceRoute(r *routes.Blueprint, h *handler) {
	r.Get("/cycles/{cycleID}/evidence", "", h.getUsageEvidenceHandler,
		routing.JSON[domain.UsageCycleEvidence](200),
	)
}

func (server *handler) getUsageEvidenceHandler(w http.ResponseWriter, request *http.Request) {
	evidence, err := server.usageEvidence(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, evidence)
}

type exportUsageEvidenceView struct {
	SchemaVersion int                       `json:"schema_version"`
	Evidence      domain.UsageCycleEvidence `json:"evidence"`
}

// Retained for API consumers and usage reconciliation tooling.
func exportUsageEvidenceRoute(r *routes.Blueprint, h *handler) {
	r.Get("/cycles/{cycleID}/evidence/export", "", h.exportUsageEvidenceHandler,
		routing.JSON[exportUsageEvidenceView](200),
	)
}

func (server *handler) exportUsageEvidenceHandler(w http.ResponseWriter, request *http.Request) {
	evidence, err := server.usageEvidence(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, exportUsageEvidenceView{SchemaVersion: 1, Evidence: evidence})
}

func (server *handler) usageEvidence(request *http.Request) (domain.UsageCycleEvidence, error) {
	if err := httpboundary.RequireScope(request, "usage:read"); err != nil {
		return domain.UsageCycleEvidence{}, err
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator", "support"); err != nil {
		return domain.UsageCycleEvidence{}, err
	}
	cycle, err := server.Responder.Store.GetUsageCycle(request.Context(), request.PathValue("cycleID"))
	if err != nil {
		return domain.UsageCycleEvidence{}, err
	}
	if err := server.AuthorizeServerAction(request, cycle.ServerID, domain.ActionServerUsageRead); err != nil {
		return domain.UsageCycleEvidence{}, err
	}
	resolution := request.URL.Query().Get("resolution")
	if resolution == "" {
		resolution = "day"
	}
	through := cycle.EndsAt
	if now := httpboundary.RequestTime(); through.After(now) {
		through = now
	}
	from := cycle.StartedAt
	if resolution == "raw" && through.Sub(from) > 24*time.Hour {
		from = through.Add(-24 * time.Hour)
	}
	if raw := request.URL.Query().Get("from"); raw != "" {
		from, err = time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return domain.UsageCycleEvidence{}, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "from is invalid", Status: http.StatusBadRequest}
		}
	}
	if raw := request.URL.Query().Get("through"); raw != "" {
		through, err = time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return domain.UsageCycleEvidence{}, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "through is invalid", Status: http.StatusBadRequest}
		}
	}
	return server.Responder.Store.GetUsageCycleEvidence(request.Context(), cycle.ID, resolution, from, through)
}
