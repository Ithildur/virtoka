package system

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/routing"
	"github.com/Ithildur/virtoka/internal/panel/store"
	panelupdate "github.com/Ithildur/virtoka/internal/panel/update"
	releasepkg "github.com/Ithildur/virtoka/internal/release"
	"github.com/Ithildur/virtoka/internal/version"
)

type panelUpdateView struct {
	PanelVersion       string                 `json:"panel_version"`
	BundledNodeVersion string                 `json:"bundled_node_version"`
	InstalledDigest    string                 `json:"installed_digest"`
	Channel            version.Channel        `json:"channel"`
	LatestVersion      string                 `json:"latest_version,omitempty"`
	UpdateAvailable    bool                   `json:"update_available"`
	DiscoveryError     string                 `json:"discovery_error,omitempty"`
	Job                panelupdate.Status     `json:"job"`
	Nodes              []panelUpdateNodeState `json:"nodes"`
}

type panelUpdateNodeState struct {
	ID           domain.HostID `json:"id"`
	Name         string        `json:"name"`
	Version      string        `json:"version"`
	Current      bool          `json:"current"`
	UpdateState  string        `json:"update_state,omitempty"`
	AttemptCount int           `json:"attempt_count"`
	LastError    string        `json:"last_error,omitempty"`
}

func getPanelUpdateRoute(r *routes.Blueprint, h *handler) {
	r.Get("/update", "", h.getPanelUpdateHandler,
		routing.JSON[panelUpdateView](200),
		routing.Query("channel"),
	)
}

func (server *handler) getPanelUpdateHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "settings:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator", "viewer"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	channel, err := version.ParseChannel(request.URL.Query().Get("channel"))
	if request.URL.Query().Get("channel") == "" {
		channel = version.ChannelRelease
		err = nil
	}
	if err != nil {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "update channel is invalid",
			Status: http.StatusUnprocessableEntity, Cause: err})
		return
	}
	view, err := server.panelUpdateView(request, channel)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, view)
}

func (server *handler) panelUpdateView(request *http.Request, channel version.Channel) (panelUpdateView, error) {
	_, digest, err := server.Responder.Store.CurrentRelease(request.Context())
	if err != nil {
		return panelUpdateView{}, err
	}
	view := panelUpdateView{
		PanelVersion: version.String(), BundledNodeVersion: version.NodeString(),
		InstalledDigest: digest, Channel: channel,
		Job: panelupdate.Status{State: panelupdate.StateIdle}, Nodes: make([]panelUpdateNodeState, 0),
	}
	if server.panelUpdates == nil {
		view.DiscoveryError = "Panel update executor is not installed"
	} else {
		view.Job, err = server.panelUpdates.Status()
		if err != nil {
			return panelUpdateView{}, err
		}
		check, checkErr := server.panelUpdates.Check(request.Context(), channel, version.String(), version.NodeString())
		if checkErr != nil {
			view.DiscoveryError = checkErr.Error()
		} else {
			view.LatestVersion = check.LatestVersion
			view.UpdateAvailable = check.UpdateAvailable
		}
	}
	updateStates := make(map[int64]struct {
		state    string
		attempts int
		error    string
	})
	if view.Job.UpdateID != "" {
		update, updateErr := server.Responder.Store.GetReleaseUpdate(request.Context(), view.Job.UpdateID)
		if updateErr != nil && !errors.Is(updateErr, store.ErrNotFound) {
			return panelUpdateView{}, updateErr
		}
		if updateErr == nil {
			for _, host := range update.Hosts {
				updateStates[host.HostID] = struct {
					state    string
					attempts int
					error    string
				}{state: string(host.State), attempts: host.AttemptCount, error: host.LastError}
			}
		}
	}
	var after domain.HostID
	for {
		hosts, listErr := server.Responder.Store.ListHosts(request.Context(), "", after, 200)
		if listErr != nil {
			return panelUpdateView{}, listErr
		}
		for _, host := range hosts {
			after = host.ID
			if host.Lifecycle != domain.HostLifecycleEnrolled {
				continue
			}
			updateState := updateStates[int64(host.ID)]
			view.Nodes = append(view.Nodes, panelUpdateNodeState{ID: host.ID, Name: host.Name, Version: host.Version,
				Current:     host.Version == version.NodeString() && host.ReleaseDigest == digest,
				UpdateState: updateState.state, AttemptCount: updateState.attempts, LastError: updateState.error})
		}
		if len(hosts) < 200 {
			break
		}
	}
	return view, nil
}

type startPanelUpdateView struct {
	Job panelupdate.Status `json:"job"`
}

func startPanelUpdateRoute(r *routes.Blueprint, h *handler) {
	r.Post("/update", "", h.startPanelUpdateHandler,
		routing.Body[panelupdate.QueueInput](),
		routing.JSON[startPanelUpdateView](202),
		routing.Idempotency(),
	)
}

func (server *handler) startPanelUpdateHandler(w http.ResponseWriter, request *http.Request) {
	if err := server.requirePanelUpdateWrite(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if server.panelUpdates == nil {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorUpdateUnavailable, Message: "Panel update executor is unavailable",
			Status: http.StatusServiceUnavailable, Cause: panelupdate.ErrUnavailable})
		return
	}
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input panelupdate.QueueInput
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	input.IdempotencyKey = key
	actor := httpboundary.AccountPrincipal(request)
	input.Actor = domain.PrincipalRef{Kind: actor.Kind, ID: actor.ID, Role: actor.Role}
	status, err := server.panelUpdates.Queue(input)
	if err != nil {
		server.writePanelUpdateError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusAccepted, startPanelUpdateView{Job: status})
}

type recoverPanelUpdateView struct {
	Job panelupdate.Status `json:"job"`
}

func recoverPanelUpdateRoute(r *routes.Blueprint, h *handler) {
	r.Post("/update/recover", "", h.recoverPanelUpdateHandler,
		routing.DuringMaintenance(),
		routing.JSON[recoverPanelUpdateView](202),
		routing.Idempotency(),
	)
}

func (server *handler) recoverPanelUpdateHandler(w http.ResponseWriter, request *http.Request) {
	if err := server.requirePanelUpdateWrite(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if server.panelUpdates == nil {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorUpdateUnavailable, Message: "Panel update executor is unavailable",
			Status: http.StatusServiceUnavailable, Cause: panelupdate.ErrUnavailable})
		return
	}
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	actor := httpboundary.AccountPrincipal(request)
	actorRef := domain.PrincipalRef{Kind: actor.Kind, ID: actor.ID, Role: actor.Role}
	status, err := server.panelUpdates.Recover(key, actorRef)
	if err != nil {
		server.writePanelUpdateError(w, request, err)
		return
	}
	if auditErr := server.Responder.Store.Write(request.Context(), func(tx *store.PlatformTx) error {
		after, _ := json.Marshal(map[string]any{"update_id": status.UpdateID, "job_id": status.ID})
		_, err := tx.AppendAudit(request.Context(), store.AuditCreate{
			RequestID: httpboundary.RequestID(request.Context()), Actor: actorRef,
			Action:   "release.update.recovery_requested",
			Resource: domain.ResourceRef{Kind: domain.ResourceKindRelease, ID: status.TargetVersion},
			After:    after, Result: domain.AuditAccepted,
		})
		return err
	}); auditErr != nil {
		server.Responder.Logger.Error("record Panel update recovery audit", "error", auditErr)
	}
	httpboundary.WriteJSON(w, http.StatusAccepted, recoverPanelUpdateView{Job: status})
}

type retryNodeUpdateView struct {
	Node releasepkg.UpdateHost `json:"node"`
}

func retryNodeUpdateRoute(r *routes.Blueprint, h *handler) {
	r.Post("/update/nodes/{hostID}/retry", "", h.retryNodeUpdateHandler,
		routing.JSON[retryNodeUpdateView](202),
	)
}

func (server *handler) retryNodeUpdateHandler(w http.ResponseWriter, request *http.Request) {
	if err := server.requirePanelUpdateWrite(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpresource.DecodeEmptyObject(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	hostID, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	actor := httpboundary.AccountPrincipal(request)
	actorRef := domain.PrincipalRef{Kind: actor.Kind, ID: actor.ID, Role: actor.Role}
	var delivery releasepkg.UpdateHost
	err = server.Responder.Store.Write(request.Context(), func(tx *store.PlatformTx) error {
		host, err := tx.RetryCurrentReleaseUpdateHost(request.Context(), int64(hostID))
		if err != nil {
			return err
		}
		delivery = host
		after, err := json.Marshal(host)
		if err != nil {
			return err
		}
		_, err = tx.AppendAudit(request.Context(), store.AuditCreate{
			RequestID: httpboundary.RequestID(request.Context()), Actor: actorRef,
			Action:   "release.update.retry",
			Resource: domain.ResourceRef{Kind: domain.ResourceKindHost, ID: fmt.Sprint(hostID)},
			After:    after, Result: domain.AuditAccepted,
		})
		return err
	})
	if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrConflict) {
		err = httpboundary.Error{Code: httpboundary.HTTPErrorConflict, Message: "Node update is not retryable", Status: http.StatusConflict, Cause: err}
	}
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusAccepted, retryNodeUpdateView{Node: delivery})
}

func (server *handler) requirePanelUpdateWrite(request *http.Request) error {
	if err := httpboundary.RequireScope(request, "settings:write"); err != nil {
		return err
	}
	if err := httpboundary.RequireRole(request, "administrator"); err != nil {
		return err
	}
	if !httpboundary.Principal(request).HasActionAuthentication(time.Now().UTC(), 10*time.Minute) {
		return httpboundary.Error{Code: httpboundary.HTTPErrorRecentAuthenticationRequired, Message: "recent browser authentication is required",
			Status: http.StatusForbidden}
	}
	return nil
}

func (server *handler) writePanelUpdateError(w http.ResponseWriter, request *http.Request, err error) {
	switch {
	case errors.Is(err, panelupdate.ErrRunning):
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorUpdateRunning, Message: "a Panel update is already running",
			Status: http.StatusConflict, Cause: err})
	case errors.Is(err, panelupdate.ErrAlreadyCurrent):
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorAlreadyCurrent, Message: "the selected release is already installed",
			Status: http.StatusConflict, Cause: err})
	case errors.Is(err, panelupdate.ErrIdempotencyConflict):
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorConflict, Message: "the Idempotency-Key belongs to another update request",
			Status: http.StatusConflict, Cause: err})
	case errors.Is(err, panelupdate.ErrUnavailable), errors.Is(err, store.ErrNotFound):
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorUpdateUnavailable, Message: "Panel update executor is unavailable",
			Status: http.StatusServiceUnavailable, Cause: err})
	default:
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "Panel update request is invalid",
			Status: http.StatusUnprocessableEntity, Cause: err})
	}
}
