package httpresource

import (
	"errors"
	"net/http"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// ResourcePage pairs a resource collection with the actions available to the caller.
type ResourcePage[T any] struct {
	Items          []T             `json:"items"`
	AllowedActions []domain.Action `json:"allowed_actions"`
}

// RequireProviderRead checks the infrastructure scope and role required to read providers.
func (server *Access) RequireProviderRead(request *http.Request) error {
	if err := httpboundary.RequireScope(request, "providers:read"); err != nil {
		return err
	}
	return httpboundary.RequireRole(request, "administrator", "operator", "support", "viewer")
}

// RequireHostRead checks the infrastructure scope and role required to read Hosts.
func (server *Access) RequireHostRead(request *http.Request) error {
	if err := httpboundary.RequireScope(request, "hosts:read"); err != nil {
		return err
	}
	return httpboundary.RequireRole(request, "administrator", "operator", "support", "viewer")
}

// AuthorizeServerRead returns the requested Server ID after checking read access.
func (server *Access) AuthorizeServerRead(request *http.Request) (domain.ServerID, error) {
	id := domain.ServerID(request.PathValue("serverID"))
	if err := control.AuthorizeServerReads(request.Context(), server.Store, httpboundary.Principal(request),
		[]domain.ServerID{id}, httpboundary.RequestTime()); err != nil {
		return "", err
	}
	return id, nil
}

// AuthorizeServerWithActions returns an authorized Server summary and its available actions.
func (server *Access) AuthorizeServerWithActions(request *http.Request) (domain.ServerSummary,
	[]domain.Action, error) {
	serverID, actions, err := server.AuthorizeServerActions(request)
	if err != nil {
		return domain.ServerSummary{}, nil, err
	}
	summary, err := server.Store.GetServerSummary(request.Context(), serverID)
	if err != nil {
		return domain.ServerSummary{}, nil, err
	}
	return summary, actions, nil
}

// AuthorizeServerActions checks read access and returns the actions available on the requested Server.
func (server *Access) AuthorizeServerActions(request *http.Request) (domain.ServerID, []domain.Action, error) {
	if err := httpboundary.RequireScope(request, "servers:read"); err != nil {
		return "", nil, err
	}
	serverID := domain.ServerID(request.PathValue("serverID"))
	facts, err := server.Store.ServerAccessFacts(request.Context(), serverID, httpboundary.RequestTime(), httpboundary.Principal(request))
	if err != nil {
		return "", nil, err
	}
	actions := control.AllowedServerActions(httpboundary.Principal(request), facts)
	if !httpboundary.HasAction(actions, domain.ActionServerRead) {
		return "", nil, control.ErrForbidden
	}
	return serverID, actions, nil
}

// AuthorizeServer authorizes a Server action and returns its current summary.
func (server *Access) AuthorizeServer(request *http.Request, action domain.Action) (domain.ServerSummary, error) {
	if err := httpboundary.RequireScope(request, "servers:read"); err != nil {
		return domain.ServerSummary{}, err
	}
	serverID := domain.ServerID(request.PathValue("serverID"))
	if err := server.AuthorizeServerAction(request, serverID, action); err != nil {
		return domain.ServerSummary{}, err
	}
	return server.Store.GetServerSummary(request.Context(), serverID)
}

// AuthorizeServerAction checks the action against current access facts for a Server.
func (server *Access) AuthorizeServerAction(request *http.Request, serverID domain.ServerID, action domain.Action) error {
	facts, err := server.Store.ServerAccessFacts(request.Context(), serverID, httpboundary.RequestTime(), httpboundary.Principal(request))
	if err != nil {
		return err
	}
	return control.AuthorizeServer(httpboundary.Principal(request), facts, action)
}

// NativeResourceAccess loads Native resource constraints when the Server uses that provider.
func (server *Access) NativeResourceAccess(request *http.Request,
	summary domain.ServerSummary) (*store.NativeResourceAccess, error) {
	if summary.Server.Kind != domain.ServerKindNativeQEMU {
		return nil, nil
	}
	access, err := server.Store.NativeServerResourceAccess(request.Context(), summary.Server.ID)
	if errors.Is(err, store.ErrNotFound) {
		return &store.NativeResourceAccess{}, nil
	}
	if err != nil {
		return nil, err
	}
	return &access, nil
}

// OperationSubmission describes the caller-visible operation result schema.
type OperationSubmission operationSubmission[OperationView]

type operationSubmission[T any] struct {
	Operation T    `json:"operation"`
	Reused    bool `json:"reused"`
}

// WriteOperationResult writes an operation and its idempotency result at status.
func WriteOperationResult(w http.ResponseWriter, request *http.Request, status int, operation domain.Operation, reused bool) {
	if httpboundary.Principal(request).Role == domain.RoleUser {
		httpboundary.WriteJSON(w, status, operationSubmission[ServerProductOperation]{Operation: ProductOperation(operation), Reused: reused})
		return
	}
	httpboundary.WriteJSON(w, status, operationSubmission[domain.Operation]{Operation: operation, Reused: reused})
}

// WriteOperationSubmission writes a new or reused operation.
func WriteOperationSubmission(w http.ResponseWriter, request *http.Request, operation domain.Operation, reused bool) {
	status := http.StatusAccepted
	if reused {
		status = http.StatusOK
	}
	WriteOperationResult(w, request, status, operation, reused)
}
