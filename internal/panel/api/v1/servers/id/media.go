package serverid

import (
	"net/http"
	"time"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/routing"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

type serverMediaView struct {
	domain.ServerMediaAssignment
	AllowedActions []domain.Action `json:"allowed_actions"`
}

type serverProductMediaView struct {
	AssignmentID   string                      `json:"assignment_id"`
	Slot           uint8                       `json:"slot"`
	State          domain.MediaAssignmentState `json:"state"`
	ImageName      string                      `json:"image_name"`
	SizeBytes      domain.Bytes                `json:"size_bytes"`
	MountedAt      *time.Time                  `json:"mounted_at,omitempty"`
	AllowedActions []domain.Action             `json:"allowed_actions"`
}

type serverProductMediaOption struct {
	ImageName  string                 `json:"image_name"`
	RevisionID domain.ImageRevisionID `json:"revision_id"`
	Revision   uint64                 `json:"revision"`
	SizeBytes  domain.Bytes           `json:"size_bytes"`
}

type mediaMountInput struct {
	ImageRevisionID domain.ImageRevisionID `json:"image_revision_id"`
	Slot            uint8                  `json:"slot"`
}

type listServerMediaResponse = routing.Either[httpresource.ResourcePage[serverMediaView], httpresource.ResourcePage[serverProductMediaView]]

func listServerMediaRoute(r *routes.Blueprint, h *handler) {
	r.Get("/media", "", h.listServerMediaHandler,
		routing.JSON[listServerMediaResponse](200),
	)
}

func (server *handler) listServerMediaHandler(w http.ResponseWriter, request *http.Request) {
	summary, actions, err := server.AuthorizeServerWithActions(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	items, err := server.Responder.Store.ListServerMedia(request.Context(), summary.Server.ID)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	access, err := server.NativeResourceAccess(request, summary)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	pageActions := make([]domain.Action, 0, 2)
	if httpboundary.HasAction(actions, domain.ActionServerMediaMount) && (access == nil || access.MediaMount) {
		pageActions = append(pageActions, domain.ActionServerMediaMount)
	}
	itemActions := make([][]domain.Action, len(items))
	for index, item := range items {
		if httpboundary.HasAction(actions, domain.ActionServerMediaEject) &&
			(access == nil || access.Media[item.AssignmentID].Eject) {
			itemActions[index] = []domain.Action{domain.ActionServerMediaEject}
			if !httpboundary.HasAction(pageActions, domain.ActionServerMediaEject) {
				pageActions = append(pageActions, domain.ActionServerMediaEject)
			}
		}
	}
	if httpboundary.Principal(request).Role == domain.RoleUser {
		views := make([]serverProductMediaView, len(items))
		for index, item := range items {
			views[index] = serverProductMediaView{AssignmentID: item.AssignmentID,
				Slot: item.Slot, State: item.State, ImageName: item.Image.Name,
				SizeBytes: item.ImageRevision.SizeBytes, MountedAt: item.MountedAt,
				AllowedActions: itemActions[index]}
		}
		httpboundary.WriteJSON(w, http.StatusOK, httpresource.ResourcePage[serverProductMediaView]{Items: views, AllowedActions: pageActions})
		return
	}
	views := make([]serverMediaView, len(items))
	for index, item := range items {
		views[index] = serverMediaView{ServerMediaAssignment: item, AllowedActions: itemActions[index]}
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpresource.ResourcePage[serverMediaView]{Items: views, AllowedActions: pageActions})
}

type listServerMediaOptionsResponse = routing.Either[httpboundary.Page[domain.ServerMediaOption], httpboundary.Page[serverProductMediaOption]]

func listServerMediaOptionsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/media-options", "", h.listServerMediaOptionsHandler,
		routing.JSON[listServerMediaOptionsResponse](200),
		routing.Query("cursor", "limit"),
	)
}

func (server *handler) listServerMediaOptionsHandler(w http.ResponseWriter, request *http.Request) {
	summary, err := server.AuthorizeServer(request, domain.ActionServerMediaMount)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	after, limit, err := httpboundary.Pagination(request, 50, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	items, err := server.Responder.Store.ListServerMediaOptions(request.Context(), summary.Server.ID,
		summary.PlanRevisionID, domain.ImageRevisionID(after), limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(items) == limit {
		next = string(items[len(items)-1].RevisionID)
	}
	if httpboundary.Principal(request).Role == domain.RoleUser {
		views := make([]serverProductMediaOption, len(items))
		for index, item := range items {
			views[index] = serverProductMediaOption{ImageName: item.ImageName,
				RevisionID: item.RevisionID, Revision: item.Revision, SizeBytes: item.SizeBytes}
		}
		httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[serverProductMediaOption]{Items: views, NextCursor: next})
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.ServerMediaOption]{Items: items, NextCursor: next})
}

func listServerReinstallImagesRoute(r *routes.Blueprint, h *handler) {
	r.Get("/reinstall-images", "", h.listServerReinstallImagesHandler, routing.JSON[store.ReinstallImages](200))
}

func (server *handler) listServerReinstallImagesHandler(w http.ResponseWriter, request *http.Request) {
	summary, err := server.AuthorizeServer(request, domain.ActionServerReinstall)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	items, err := server.Responder.Store.ServerReinstallImages(request.Context(), summary.Server.ID)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, items)
}

type listServerSSHKeyOptionsView struct {
	Items []domain.UserSSHKey `json:"items"`
}

func listServerSSHKeyOptionsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/ssh-key-options", "", h.listServerSSHKeyOptionsHandler,
		routing.JSON[listServerSSHKeyOptionsView](200),
	)
}

func (server *handler) listServerSSHKeyOptionsHandler(w http.ResponseWriter, request *http.Request) {
	summary, actions, err := server.AuthorizeServerWithActions(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	if !httpboundary.HasAction(actions, domain.ActionServerInstall) && !httpboundary.HasAction(actions, domain.ActionServerReinstall) {
		server.WriteError(w, request, control.ErrForbidden)
		return
	}
	items, err := server.Responder.Store.ListUserSSHKeys(request.Context(), summary.OwnerID)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, listServerSSHKeyOptionsView{Items: items})
}

func listServerRescueImagesRoute(r *routes.Blueprint, h *handler) {
	r.Get("/rescue-images", "", h.listServerRescueImagesHandler,
		routing.JSON[httpboundary.Page[domain.RescueImageOption]](200),
		routing.Query("cursor", "limit"),
	)
}

func (server *handler) listServerRescueImagesHandler(w http.ResponseWriter, request *http.Request) {
	summary, err := server.AuthorizeServer(request, domain.ActionServerRescueEnter)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	after, limit, err := httpboundary.Pagination(request, 50, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	options, err := server.Responder.Store.ListRescueImageOptions(request.Context(), summary.Server.ID,
		domain.ImageRevisionID(after), limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(options) == limit {
		next = string(options[len(options)-1].RevisionID)
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.RescueImageOption]{Items: options, NextCursor: next})
}

func mountServerMediaRoute(r *routes.Blueprint, h *handler) {
	r.Post("/media-mounts", "", h.mountServerMediaHandler,
		routing.Body[mediaMountInput](),
		routing.JSON[httpresource.OperationSubmission](200, 202),
		routing.Idempotency(),
	)
}

func (server *handler) mountServerMediaHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input mediaMountInput
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	operation, reused, err := server.servers.SubmitMediaMount(request.Context(), httpboundary.Principal(request),
		control.MediaMountRequest{ServerID: domain.ServerID(request.PathValue("serverID")),
			ImageRevisionID: input.ImageRevisionID, Slot: input.Slot,
			IdempotencyKey: key, RequestID: httpboundary.RequestID(request.Context())})
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpresource.WriteOperationSubmission(w, request, operation, reused)
}

type ejectServerMediaInput struct{}

func ejectServerMediaRoute(r *routes.Blueprint, h *handler) {
	r.Post("/media/{assignmentID}/eject", "", h.ejectServerMediaHandler,
		routing.Body[ejectServerMediaInput](),
		routing.JSON[httpresource.OperationSubmission](200, 202),
		routing.Idempotency(),
	)
}

func (server *handler) ejectServerMediaHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input ejectServerMediaInput
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	operation, reused, err := server.servers.SubmitMediaEject(request.Context(), httpboundary.Principal(request),
		control.MediaEjectRequest{ServerID: domain.ServerID(request.PathValue("serverID")),
			AssignmentID: request.PathValue("assignmentID"), IdempotencyKey: key,
			RequestID: httpboundary.RequestID(request.Context())})
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpresource.WriteOperationSubmission(w, request, operation, reused)
}
