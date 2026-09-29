package hostid

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/enrollment"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type hostKeyConfirmation struct {
	Fingerprint string `json:"fingerprint"`
}

type hostEndpointChange struct {
	SSHAddress string `json:"ssh_address"`
	SSHPort    uint16 `json:"ssh_port"`
}

type hostEnrollmentCredential struct {
	Password               string `json:"password,omitempty"`
	PrivateKey             string `json:"private_key,omitempty"`
	AllowExperimentalARM64 bool   `json:"allow_experimental_arm64,omitzero"`
}

type hostMaintenanceRequest struct {
	Maintenance *bool `json:"maintenance"`
}

type startNodePairingView struct {
	Pairing enrollment.PairingWindow `json:"pairing"`
}

func startNodePairingRoute(r *routes.Blueprint, h *handler) {
	r.Post("/pairing", "", h.startNodePairingHandler,
		routing.Body[enrollment.PairingOptions](),
		routing.JSON[startNodePairingView](201),
	)
}

func (server *handler) startNodePairingHandler(w http.ResponseWriter, request *http.Request) {
	hostID, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := server.requirePairingAdministrator(request, hostID); err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input enrollment.PairingOptions
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	window, err := server.enrollment.StartPairing(request.Context(), hostID, input, httpresource.EnrollmentAudit(request))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusCreated, startNodePairingView{Pairing: window})
}

type getNodePairingView struct {
	Pairing *enrollment.PairingWindow `json:"pairing" jsonschema:"nullable"`
}

func getNodePairingRoute(r *routes.Blueprint, h *handler) {
	r.Get("/pairing", "", h.getNodePairingHandler,
		routing.JSON[getNodePairingView](200),
	)
}

func (server *handler) getNodePairingHandler(w http.ResponseWriter, request *http.Request) {
	hostID, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := server.requirePairingReader(request, hostID); err != nil {
		server.WriteError(w, request, err)
		return
	}
	window, err := server.enrollment.Pairing(hostID)
	if err != nil {
		if errors.Is(err, enrollment.ErrPairingNotFound) {
			httpboundary.WriteJSON(w, http.StatusOK, getNodePairingView{})
			return
		}
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, getNodePairingView{Pairing: &window})
}

func downloadManualPackageRoute(r *routes.Blueprint, h *handler) {
	r.Post("/manual-package", "", h.downloadManualPackageHandler,
		routing.Body[enrollment.PairingOptions](),
		routing.Download("application/gzip"),
	)
}

func (server *handler) downloadManualPackageHandler(w http.ResponseWriter, request *http.Request) {
	if err := requireHostEnrollment(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	hostID, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input enrollment.PairingOptions
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	pkg, err := server.enrollment.BuildManualPackage(request.Context(), hostID, input, httpresource.EnrollmentAudit(request))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	defer func() {
		if err := pkg.Close(); err != nil {
			server.Responder.Logger.Error("remove temporary manual Node package", "host_id", hostID, "error", err)
		}
	}()
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", pkg.Name))
	w.Header().Set("Content-Length", fmt.Sprint(pkg.Size))
	http.ServeContent(w, request, pkg.Name, time.Time{}, pkg)
}

func cancelNodePairingRoute(r *routes.Blueprint, h *handler) {
	r.Delete("/pairing", "", h.cancelNodePairingHandler,
		routing.Empty(204),
	)
}

func (server *handler) cancelNodePairingHandler(w http.ResponseWriter, request *http.Request) {
	hostID, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := server.requirePairingAdministrator(request, hostID); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := server.enrollment.CancelPairing(request.Context(), hostID, httpresource.EnrollmentAudit(request)); err != nil {
		if errors.Is(err, enrollment.ErrPairingNotFound) {
			server.NotFoundHandler(w, request)
			return
		}
		server.WriteError(w, request, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (server *handler) requirePairingAdministrator(request *http.Request, hostID domain.HostID) error {
	host, err := server.Responder.Store.GetHost(request.Context(), hostID)
	if err != nil {
		return err
	}
	if host.Lifecycle == domain.HostLifecyclePending {
		return requireHostEnrollment(request)
	}
	if err := httpboundary.RequireScope(request, "hosts:write"); err != nil {
		return err
	}
	if err := httpboundary.RequireRole(request, "administrator"); err != nil {
		return err
	}
	if !httpboundary.Principal(request).HasActionAuthentication(time.Now().UTC(), 10*time.Minute) {
		return httpboundary.Error{Code: httpboundary.HTTPErrorRecentAuthenticationRequired,
			Message: "recent browser authentication is required", Status: http.StatusForbidden}
	}
	return nil
}

func (server *handler) requirePairingReader(request *http.Request, hostID domain.HostID) error {
	host, err := server.Responder.Store.GetHost(request.Context(), hostID)
	if err != nil {
		return err
	}
	if host.Lifecycle == domain.HostLifecyclePending {
		return requireHostEnrollment(request)
	}
	if err := httpboundary.RequireScope(request, "hosts:write"); err != nil {
		return err
	}
	return httpboundary.RequireRole(request, "administrator")
}

type changeHostEndpointView struct {
	Host httpresource.HostSummary `json:"host"`
}

func changeHostEndpointRoute(r *routes.Blueprint, h *handler) {
	r.Patch("/management-endpoint", "", h.changeHostEndpointHandler,
		routing.Body[hostEndpointChange](),
		routing.JSON[changeHostEndpointView](200),
	)
}

func (server *handler) changeHostEndpointHandler(w http.ResponseWriter, request *http.Request) {
	if err := requireHostEnrollment(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	hostID, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input hostEndpointChange
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	host, err := server.enrollment.ChangeHostEndpoint(request.Context(), hostID, domain.SSHAddress{
		Host: input.SSHAddress, Port: input.SSHPort,
	}, httpresource.EnrollmentAudit(request))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, changeHostEndpointView{Host: server.HostSummary(host)})
}

type probeHostKeyView struct {
	Host        httpresource.HostSummary `json:"host"`
	Fingerprint string                   `json:"fingerprint"`
}

type hostEnrollmentChange struct {
	ProviderProfile domain.ProviderProfile `json:"provider_profile"`
	SSHAddress      string                 `json:"ssh_address"`
	SSHPort         uint16                 `json:"ssh_port"`
}

func changeHostEnrollmentRoute(r *routes.Blueprint, h *handler) {
	r.Patch("/enrollment", "", h.changeHostEnrollmentHandler,
		routing.Body[hostEnrollmentChange](),
		routing.JSON[changeHostEndpointView](200),
	)
}

func (server *handler) changeHostEnrollmentHandler(w http.ResponseWriter, request *http.Request) {
	if err := requireHostEnrollment(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	id, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input hostEnrollmentChange
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	host, err := server.enrollment.ChangeHostEnrollment(request.Context(), id, input.ProviderProfile,
		domain.SSHAddress{Host: input.SSHAddress, Port: input.SSHPort}, httpresource.EnrollmentAudit(request))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, changeHostEndpointView{Host: server.HostSummary(host)})
}

func probeHostKeyRoute(r *routes.Blueprint, h *handler) {
	r.Post("/enrollment/host-key/probe", "", h.probeHostKeyHandler,
		routing.JSON[probeHostKeyView](200),
	)
}

func (server *handler) probeHostKeyHandler(w http.ResponseWriter, request *http.Request) {
	if err := requireHostEnrollment(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpresource.DecodeEmptyObject(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	id, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	host, err := server.enrollment.ProbeHostKey(request.Context(), id, httpresource.EnrollmentAudit(request))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, probeHostKeyView{Host: server.HostSummary(host), Fingerprint: host.PendingFingerprint})
}

type confirmHostKeyView struct {
	Host httpresource.HostSummary `json:"host"`
}

func confirmHostKeyRoute(r *routes.Blueprint, h *handler) {
	r.Post("/enrollment/host-key/confirm", "", h.confirmHostKeyHandler,
		routing.Body[hostKeyConfirmation](),
		routing.JSON[confirmHostKeyView](200),
	)
}

func (server *handler) confirmHostKeyHandler(w http.ResponseWriter, request *http.Request) {
	if err := requireHostEnrollment(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	id, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input hostKeyConfirmation
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	host, err := server.enrollment.ConfirmHostKey(request.Context(), id, input.Fingerprint, httpresource.EnrollmentAudit(request))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, confirmHostKeyView{Host: server.HostSummary(host)})
}

type enrollHostView struct {
	Host httpresource.HostSummary `json:"host"`
}

func enrollHostRoute(r *routes.Blueprint, h *handler) {
	r.Post("/enrollment/install", "", h.enrollHostHandler,
		routing.Body[hostEnrollmentCredential](),
		routing.JSON[enrollHostView](200),
	)
}

func (server *handler) enrollHostHandler(w http.ResponseWriter, request *http.Request) {
	if err := requireHostEnrollment(request); err != nil {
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
	// Reject before decoding the one-call credential. An unconfirmed Host key
	// is not a legal secret-receiving state, even if a client submits a body.
	if err := enrollment.ValidateSSHEnrollment(host); err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input hostEnrollmentCredential
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	credential := enrollment.BootstrapCredential{
		Password: []byte(input.Password), PrivateKey: []byte(input.PrivateKey),
	}
	input.Password = ""
	input.PrivateKey = ""
	defer clear(credential.Password)
	defer clear(credential.PrivateKey)
	releaseVersion, _, err := server.Responder.Store.CurrentRelease(request.Context())
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	if releaseVersion == "" {
		server.WriteError(w, request, fmt.Errorf("platform release is not initialized"))
		return
	}
	host, err = server.enrollment.Enroll(request.Context(), id, releaseVersion, credential,
		enrollment.EnrollOptions{AllowExperimentalARM64: input.AllowExperimentalARM64}, httpresource.EnrollmentAudit(request))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, enrollHostView{Host: server.HostSummary(host)})
}

type repairHostControlIdentityView struct {
	Host httpresource.HostSummary `json:"host"`
}

func repairHostControlIdentityRoute(r *routes.Blueprint, h *handler) {
	r.Post("/control-identity-repairs", "", h.repairHostControlIdentityHandler,
		routing.Body[hostEnrollmentCredential](),
		routing.JSON[repairHostControlIdentityView](200),
	)
}

func (server *handler) repairHostControlIdentityHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "hosts:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	actor := httpboundary.Principal(request)
	if !actor.HasActionAuthentication(time.Now().UTC(), 10*time.Minute) {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorRecentAuthenticationRequired,
			Message: "recent browser authentication is required", Status: http.StatusForbidden})
		return
	}
	hostID, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	host, err := server.Responder.Store.GetHost(request.Context(), hostID)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	// Do not materialize a root credential for a Host outside the exact repair
	// state. The service repeats the check under its per-Host lock.
	if host.Lifecycle != domain.HostLifecycleEnrolled ||
		host.HostKeyState != domain.HostKeyConfirmed || host.InstallationID == "" || host.SSHHostKey == "" {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorConflict,
			Message: "Host is not eligible for control identity repair", Status: http.StatusConflict})
		return
	}
	var input hostEnrollmentCredential
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	credential := enrollment.BootstrapCredential{
		Password: []byte(input.Password), PrivateKey: []byte(input.PrivateKey),
	}
	input.Password = ""
	input.PrivateKey = ""
	defer clear(credential.Password)
	defer clear(credential.PrivateKey)
	releaseVersion, _, err := server.Responder.Store.CurrentRelease(request.Context())
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	if releaseVersion == "" {
		server.WriteError(w, request, fmt.Errorf("platform release is not initialized"))
		return
	}
	host, err = server.enrollment.RepairControlIdentity(request.Context(), hostID,
		releaseVersion, credential, httpresource.EnrollmentAudit(request))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, repairHostControlIdentityView{Host: server.HostSummary(host)})
}

func rotateHostIdentityRoute(r *routes.Blueprint, h *handler) {
	r.Post("/identity-rotations", "", h.rotateHostIdentityHandler,
		routing.JSON[domain.Operation](202),
		routing.Idempotency(),
	)
}

func (server *handler) rotateHostIdentityHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "hosts:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	actor := httpboundary.Principal(request)
	if !actor.HasActionAuthentication(time.Now().UTC(), 10*time.Minute) {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorRecentAuthenticationRequired, Message: "recent browser authentication is required", Status: http.StatusForbidden})
		return
	}
	hostID, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	operation, err := server.enrollment.RotateIdentity(request.Context(), hostID, key,
		enrollment.AuditContext{RequestID: httpboundary.RequestID(request.Context()), Actor: domain.PrincipalRef{
			Kind: actor.Kind, ID: actor.ID, Role: actor.Role,
		}})
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusAccepted, operation)
}

func setHostMaintenanceRoute(r *routes.Blueprint, h *handler) {
	r.Patch("/maintenance", "", h.setHostMaintenanceHandler,
		routing.Body[hostMaintenanceRequest](),
		routing.JSON[domain.Host](200),
	)
}

func (server *handler) setHostMaintenanceHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "hosts:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator", "operator"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input hostMaintenanceRequest
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if input.Maintenance == nil {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "maintenance is required", Status: http.StatusBadRequest})
		return
	}
	hostID, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	host, err := server.enrollment.SetHostMaintenance(request.Context(), hostID, *input.Maintenance, httpresource.EnrollmentAudit(request))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, server.ConnectedHost(host))
}

type removeHostRequest struct {
	ConfirmOffline bool `json:"confirm_offline,omitzero"`
}

func removeHostRoute(r *routes.Blueprint, h *handler) {
	r.Post("/remove", "", h.removeHostHandler,
		routing.Body[removeHostRequest](),
		routing.JSON[domain.Operation](202),
		routing.Idempotency(),
	)
}

func (server *handler) removeHostHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "hosts:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input removeHostRequest
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	hostID, err := httpboundary.PositiveHostID(request.PathValue("hostID"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	host, err := server.Responder.Store.GetHost(request.Context(), hostID)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	if host.Lifecycle == domain.HostLifecycleEnrolled && !input.ConfirmOffline && !server.ConnectedHost(host).Connected {
		server.WriteError(w, request, enrollment.ErrHostOffline)
		return
	}
	operation, err := server.enrollment.RemoveHost(request.Context(), hostID, key, input.ConfirmOffline, httpresource.EnrollmentAudit(request))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusAccepted, operation)
}

func requireHostEnrollment(request *http.Request) error {
	if err := httpboundary.RequireScope(request, "hosts:write"); err != nil {
		return err
	}
	return httpboundary.RequireRole(request, "administrator", "operator")
}
