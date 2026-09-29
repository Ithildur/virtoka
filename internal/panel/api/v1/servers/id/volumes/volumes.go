package volumes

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

type serverVolumeView struct {
	domain.ServerVolume
	AllowedActions []domain.Action `json:"allowed_actions"`
}

type serverProductVolumeView struct {
	ID               string                 `json:"id"`
	Role             string                 `json:"role"`
	DeviceIndex      uint8                  `json:"device_index"`
	SizeBytes        domain.Bytes           `json:"size_bytes"`
	PendingSizeBytes *domain.Bytes          `json:"pending_size_bytes,omitzero"`
	Lifecycle        domain.VolumeLifecycle `json:"lifecycle"`
	CreatedAt        time.Time              `json:"created_at"`
	UpdatedAt        time.Time              `json:"updated_at"`
	AllowedActions   []domain.Action        `json:"allowed_actions"`
}

type volumeDeleteInput struct {
	Mode domain.VolumeDeleteMode `json:"mode"`
}

type volumeGrowthInput struct {
	RequestedSize domain.Bytes `json:"requested_size"`
}

type volumeCreateInput struct {
	Storage   domain.StorageRef `json:"storage"`
	SizeBytes domain.Bytes      `json:"size_bytes"`
}

type listServerVolumesResponse = routing.Either[httpresource.ResourcePage[serverProductVolumeView], httpresource.ResourcePage[serverVolumeView]]

func listServerVolumesRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.listServerVolumesHandler,
		routing.JSON[listServerVolumesResponse](200),
	)
}

func (server *handler) listServerVolumesHandler(w http.ResponseWriter, request *http.Request) {
	summary, actions, err := server.AuthorizeServerWithActions(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	items, err := server.Responder.Store.ListServerVolumes(request.Context(), summary.Server.ID)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	access, err := server.NativeResourceAccess(request, summary)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	pageActions := make([]domain.Action, 0, 5)
	if httpboundary.HasAction(actions, domain.ActionServerVolumeCreate) && (access == nil || access.VolumeCreate) {
		pageActions = append(pageActions, domain.ActionServerVolumeCreate)
	}
	itemActions := make([][]domain.Action, len(items))
	for index, item := range items {
		for _, action := range actions {
			if volumeActionAllowed(action, item, access) {
				itemActions[index] = append(itemActions[index], action)
				if !httpboundary.HasAction(pageActions, action) {
					pageActions = append(pageActions, action)
				}
			}
		}
	}
	if httpboundary.Principal(request).Role == domain.RoleUser {
		views := make([]serverProductVolumeView, len(items))
		for index, item := range items {
			views[index] = serverProductVolumeView{ID: item.ID, Role: item.Role,
				DeviceIndex: item.DeviceIndex, SizeBytes: item.SizeBytes,
				PendingSizeBytes: item.PendingSizeBytes, Lifecycle: item.Lifecycle,
				CreatedAt: item.CreatedAt, UpdatedAt: item.UpdatedAt,
				AllowedActions: itemActions[index]}
		}
		httpboundary.WriteJSON(w, http.StatusOK, httpresource.ResourcePage[serverProductVolumeView]{Items: views, AllowedActions: pageActions})
		return
	}
	views := make([]serverVolumeView, len(items))
	for index, item := range items {
		views[index] = serverVolumeView{ServerVolume: item, AllowedActions: itemActions[index]}
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpresource.ResourcePage[serverVolumeView]{Items: views, AllowedActions: pageActions})
}

func createServerVolumeRoute(r *routes.Blueprint, h *handler) {
	r.Post("", "", h.createServerVolumeHandler,
		routing.Body[volumeCreateInput](),
		routing.JSON[httpresource.OperationSubmission](200, 202),
		routing.Idempotency(),
	)
}

func (server *handler) createServerVolumeHandler(w http.ResponseWriter, request *http.Request) {
	var input volumeCreateInput
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	server.changeServerVolume(w, request, control.VolumeChangeRequest{Change: domain.VolumeCreateAttach,
		Storage: input.Storage, SizeBytes: input.SizeBytes})
}

type attachServerVolumeInput struct{}

func attachServerVolumeRoute(r *routes.Blueprint, h *handler) {
	r.Post("/{volumeID}/attachments", "", h.attachServerVolumeHandler,
		routing.Body[attachServerVolumeInput](),
		routing.JSON[httpresource.OperationSubmission](200, 202),
		routing.Idempotency(),
	)
}

func (server *handler) attachServerVolumeHandler(w http.ResponseWriter, request *http.Request) {
	var input attachServerVolumeInput
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	server.changeServerVolume(w, request, control.VolumeChangeRequest{Change: domain.VolumeAttach,
		VolumeID: request.PathValue("volumeID")})
}

func detachServerVolumeRoute(r *routes.Blueprint, h *handler) {
	r.Delete("/{volumeID}/attachment", "", h.detachServerVolumeHandler, routing.JSON[httpresource.OperationSubmission](200, 202), routing.Idempotency())
}

func (server *handler) detachServerVolumeHandler(w http.ResponseWriter, request *http.Request) {
	server.changeServerVolume(w, request, control.VolumeChangeRequest{Change: domain.VolumeDetach,
		VolumeID: request.PathValue("volumeID")})
}

func deleteServerVolumeRoute(r *routes.Blueprint, h *handler) {
	r.Delete("/{volumeID}", "", h.deleteServerVolumeHandler,
		routing.Body[volumeDeleteInput](),
		routing.JSON[httpresource.OperationSubmission](200, 202),
		routing.Idempotency(),
	)
}

func (server *handler) deleteServerVolumeHandler(w http.ResponseWriter, request *http.Request) {
	var input volumeDeleteInput
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	server.changeServerVolume(w, request, control.VolumeChangeRequest{Change: domain.VolumeDelete,
		VolumeID: request.PathValue("volumeID"), DeleteMode: input.Mode})
}

func (server *handler) changeServerVolume(w http.ResponseWriter, request *http.Request,
	input control.VolumeChangeRequest) {
	if err := httpboundary.RequireScope(request, "servers:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	input.ServerID = domain.ServerID(request.PathValue("serverID"))
	input.IdempotencyKey, input.RequestID = key, httpboundary.RequestID(request.Context())
	operation, reused, err := server.servers.SubmitVolumeChange(request.Context(), httpboundary.Principal(request), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpresource.WriteOperationSubmission(w, request, operation, reused)
}

func growServerVolumeRoute(r *routes.Blueprint, h *handler) {
	r.Post("/{volumeID}/growths", "", h.growServerVolumeHandler,
		routing.Body[volumeGrowthInput](),
		routing.JSON[httpresource.OperationSubmission](200, 202),
		routing.Idempotency(),
	)
}

func (server *handler) growServerVolumeHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input volumeGrowthInput
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	operation, reused, err := server.servers.SubmitVolumeGrowth(request.Context(), httpboundary.Principal(request),
		control.VolumeGrowthRequest{ServerID: domain.ServerID(request.PathValue("serverID")),
			VolumeID: request.PathValue("volumeID"), RequestedSize: input.RequestedSize,
			IdempotencyKey: key, RequestID: httpboundary.RequestID(request.Context())})
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpresource.WriteOperationSubmission(w, request, operation, reused)
}

func volumeActionAllowed(action domain.Action, volume domain.ServerVolume,
	access *store.NativeResourceAccess) bool {
	if access == nil {
		return action == domain.ActionServerVolumeGrow && volume.Lifecycle == domain.VolumeLifecycleActive &&
			(volume.Role == "system" || volume.Role == "data") ||
			action == domain.ActionServerVolumeAttach && volume.Role == "data" && volume.Lifecycle == domain.VolumeLifecycleDetached ||
			action == domain.ActionServerVolumeDetach && volume.Role == "data" && volume.Lifecycle == domain.VolumeLifecycleActive ||
			action == domain.ActionServerVolumeDelete && volume.Role == "data" && volume.Lifecycle == domain.VolumeLifecycleDetached
	}
	item := access.Volumes[volume.ID]
	switch action {
	case domain.ActionServerVolumeGrow:
		return item.Grow
	case domain.ActionServerVolumeAttach:
		return item.Attach
	case domain.ActionServerVolumeDetach:
		return item.Detach
	case domain.ActionServerVolumeDelete:
		return item.Delete
	default:
		return false
	}
}
