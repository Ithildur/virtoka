package serverid

import (
	"net/http"
	"strings"
	"time"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

type hardwareChangesView[T any] struct {
	Items []T `json:"items"`
}

type customerHardwareChange struct {
	ID          domain.OperationID           `json:"id"`
	Type        domain.OperationType         `json:"type"`
	Changes     []domain.ConfigurationChange `json:"changes,omitempty"`
	DeviceIndex *uint8                       `json:"device_index,omitzero"`
	Volume      *customerVolumeChange        `json:"volume,omitzero"`
	Growth      *customerVolumeGrowth        `json:"growth,omitzero"`
	NIC         *customerNICChange           `json:"nic,omitzero"`
	CreatedAt   time.Time                    `json:"created_at"`
	Applying    bool                         `json:"applying"`
}

type customerVolumeChange struct {
	Change    domain.VolumeChange `json:"change"`
	SizeBytes domain.Bytes        `json:"size_bytes,omitzero"`
}

type customerVolumeGrowth struct {
	RequestedSize domain.Bytes `json:"requested_size"`
}

type customerNICChange struct {
	Change          domain.NICChange `json:"change"`
	FirewallEnabled bool             `json:"firewall_enabled"`
}

func newCustomerHardwareChange(change domain.HardwareChange) customerHardwareChange {
	view := customerHardwareChange{
		ID: change.ID, Type: change.Type, Changes: change.Changes, DeviceIndex: change.DeviceIndex,
		CreatedAt: change.CreatedAt, Applying: change.Applying,
	}
	if v := change.Volume; v != nil {
		view.Volume = &customerVolumeChange{Change: v.Change, SizeBytes: v.SizeBytes}
		if change.VolumeTarget != nil {
			view.Volume.SizeBytes = change.VolumeTarget.SizeBytes
		}
	}
	if change.Growth != nil {
		view.Growth = &customerVolumeGrowth{RequestedSize: change.Growth.RequestedSize}
	}
	if nic := change.NIC; nic != nil {
		view.NIC = &customerNICChange{Change: nic.Change, FirewallEnabled: nic.FirewallEnabled}
	}
	return view
}

type hardwareChangesResponse = routing.Either[hardwareChangesView[customerHardwareChange], hardwareChangesView[domain.HardwareChange]]

func listHardwareChangesRoute(r *routes.Blueprint, h *handler) {
	r.Get("/hardware-changes", "", h.listHardwareChangesHandler, routing.JSON[hardwareChangesResponse](200))
}

func (server *handler) listHardwareChangesHandler(w http.ResponseWriter, request *http.Request) {
	serverID, err := server.AuthorizeServerRead(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	items, err := server.Responder.Store.PendingHardwareChanges(request.Context(), serverID)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	for index := range items {
		if items[index].Configuration == nil {
			continue
		}
		state, err := server.Responder.Store.NativeConfigState(request.Context(), serverID)
		if err != nil {
			server.WriteError(w, request, err)
			return
		}
		items[index].Changes = control.SavedConfigurationChanges(state.Committed.Config, *items[index].Configuration.Desired.Native)
	}
	if httpboundary.Principal(request).Role == domain.RoleUser {
		views := make([]customerHardwareChange, len(items))
		for i, change := range items {
			views[i] = newCustomerHardwareChange(change)
		}
		httpboundary.WriteJSON(w, http.StatusOK, hardwareChangesView[customerHardwareChange]{Items: views})
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, hardwareChangesView[domain.HardwareChange]{Items: items})
}

func discardHardwareChangeRoute(r *routes.Blueprint, h *handler) {
	r.Delete("/hardware-changes/{changeID}", "", h.discardHardwareChangeHandler,
		routing.Query("field"), routing.Empty(http.StatusNoContent),
	)
}

func (server *handler) discardHardwareChangeHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	summary, actions, err := server.AuthorizeServerWithActions(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	items, err := server.Responder.Store.PendingHardwareChanges(request.Context(), summary.Server.ID)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	for _, item := range items {
		if string(item.ID) != request.PathValue("changeID") {
			continue
		}
		field := request.URL.Query().Get("field")
		required := []domain.Action{hardwareChangeAction(item)}
		if item.VolumeTarget != nil || item.NICTarget != nil || item.MediaTarget != nil {
			if field != "" {
				required = nil
			}
			if len(item.Changes) != 0 {
				required = nil
				for _, change := range item.Changes {
					if field == "" || field == change.Field {
						required = append(required, hardwareFieldAction(change))
					}
				}
			}
		}
		if len(required) == 0 {
			server.WriteError(w, request, store.ErrInvalid)
			return
		}
		for _, action := range required {
			if action == "" || !httpboundary.HasAction(actions, action) {
				server.WriteError(w, request, control.ErrForbidden)
				return
			}
		}
		principal := httpboundary.Principal(request)
		err := server.Responder.Store.DiscardHardwareChange(request.Context(), summary.Server.ID, item.ID, request.URL.Query().Get("field"), summary.OwnerID,
			domain.PrincipalRef{Kind: principal.Kind, ID: principal.ID, Role: principal.Role}, httpboundary.RequestID(request.Context()))
		if err != nil {
			server.WriteError(w, request, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	server.WriteError(w, request, store.ErrNotFound)
}

func hardwareFieldAction(field domain.ConfigurationChange) domain.Action {
	switch field.Field {
	case "media.image":
		if field.After == "" {
			return domain.ActionServerMediaEject
		}
		return domain.ActionServerMediaMount
	case "volume.present":
		return domain.ActionServerVolumeDelete
	case "volume.size_bytes":
		return domain.ActionServerVolumeGrow
	case "volume.attached":
		if field.After == true {
			return domain.ActionServerVolumeAttach
		}
		return domain.ActionServerVolumeDetach
	case "nic.present":
		return domain.ActionServerNICDelete
	case "nic.firewall":
		return domain.ActionServerNICUpdate
	case "nic.ipv4", "nic.ipv6":
		return domain.ActionServerNICReaddress
	default:
		if strings.HasPrefix(field.Field, "address/") || strings.HasPrefix(field.Field, "block/") {
			return domain.ActionServerNICReaddress
		}
		return ""
	}
}

func hardwareChangeAction(change domain.HardwareChange) domain.Action {
	switch change.Type {
	case domain.OperationTypeServerMediaMount:
		return domain.ActionServerMediaMount
	case domain.OperationTypeServerMediaEject:
		return domain.ActionServerMediaEject
	case domain.OperationTypeServerConfigure:
		return domain.ActionServerConfigure
	case domain.OperationTypeServerVolumeGrow:
		return domain.ActionServerVolumeGrow
	case domain.OperationTypeServerVolumeChange:
		if change.Volume != nil {
			switch change.Volume.Change {
			case domain.VolumeCreateAttach:
				return domain.ActionServerVolumeCreate
			case domain.VolumeAttach:
				return domain.ActionServerVolumeAttach
			case domain.VolumeDetach:
				return domain.ActionServerVolumeDetach
			case domain.VolumeDelete:
				return domain.ActionServerVolumeDelete
			}
		}
	case domain.OperationTypeServerNICChange:
		if change.NIC != nil {
			switch change.NIC.Change {
			case domain.NICCreate:
				return domain.ActionServerNICCreate
			case domain.NICUpdate:
				return domain.ActionServerNICUpdate
			case domain.NICDelete:
				return domain.ActionServerNICDelete
			default:
				return domain.ActionServerNICReaddress
			}
		}
	}
	return ""
}
