package serverid

import (
	"encoding/json"
	"net/http"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

type passwordResetInput struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Generate bool   `json:"generate"`
}

type serverRebindInput struct {
	InventoryID        string `json:"inventory_id"`
	ExpectedGeneration uint64 `json:"expected_generation"`
}

type finishServerMigrationView struct {
	Operation httpresource.OperationView `json:"operation"`
	Reused    bool                       `json:"reused"`
}

func finishServerMigrationRoute(r *routes.Blueprint, h *handler) {
	r.Post("/migration-completions", "", h.finishServerMigrationHandler,
		routing.Body[struct{}](),
		routing.JSON[finishServerMigrationView](200, 202),
		routing.Idempotency(),
	)
}

func (server *handler) finishServerMigrationHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input map[string]any
	if err := httpboundary.DecodeJSON(request, &input); err != nil || len(input) != 0 {
		if err == nil {
			err = httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "migration completion accepts an empty object",
				Status: http.StatusBadRequest}
		}
		server.WriteError(w, request, err)
		return
	}
	operation, reused, err := server.servers.FinishMigration(request.Context(), httpboundary.Principal(request),
		control.MigrationFinishRequest{ServerID: domain.ServerID(request.PathValue("serverID")),
			IdempotencyKey: key, RequestID: httpboundary.RequestID(request.Context())})
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusAccepted
	if reused {
		status = http.StatusOK
	}
	httpresource.WriteOperationResult(w, request, status, operation, reused)
}

type rebindServerView struct {
	Operation httpresource.OperationView `json:"operation"`
	Reused    bool                       `json:"reused"`
}

func rebindServerRoute(r *routes.Blueprint, h *handler) {
	r.Post("/rebinds", "", h.rebindServerHandler,
		routing.Body[serverRebindInput](),
		routing.JSON[rebindServerView](200, 202),
		routing.Idempotency(),
	)
}

func (server *handler) rebindServerHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input serverRebindInput
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	operation, reused, err := server.servers.SubmitRebind(request.Context(), httpboundary.Principal(request),
		control.RebindRequest{ServerID: domain.ServerID(request.PathValue("serverID")),
			InventoryID: input.InventoryID, ExpectedGeneration: input.ExpectedGeneration,
			IdempotencyKey: key, RequestID: httpboundary.RequestID(request.Context())})
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusAccepted
	if reused {
		status = http.StatusOK
	}
	httpresource.WriteOperationResult(w, request, status, operation, reused)
}

type resetServerPasswordView resetServerPasswordResponse[httpresource.OperationView]

type resetServerPasswordResponse[T any] struct {
	Operation T      `json:"operation"`
	Reused    bool   `json:"reused"`
	Password  string `json:"password,omitempty"`
}

func resetServerPasswordRoute(r *routes.Blueprint, h *handler) {
	r.Post("/password-resets", "", h.resetServerPasswordHandler,
		routing.Body[passwordResetInput](),
		routing.JSON[resetServerPasswordView](200, 202),
		routing.Idempotency(),
	)
}

func (server *handler) resetServerPasswordHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input passwordResetInput
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	password := []byte(input.Password)
	input.Password = ""
	defer clear(password)
	actor := httpboundary.Principal(request)
	result, err := server.servers.SubmitPasswordReset(request.Context(), actor,
		control.PasswordResetRequest{
			ServerID: domain.ServerID(request.PathValue("serverID")), Username: input.Username,
			Password: password, Generate: input.Generate, IdempotencyKey: key, RequestID: httpboundary.RequestID(request.Context()),
		})
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	if len(result.Password) == 0 {
		httpresource.WriteOperationSubmission(w, request, result.Operation, result.Reused)
		return
	}
	defer clear(result.Password)
	w.Header().Set("Cache-Control", "no-store")
	if actor.Role == domain.RoleUser {
		httpboundary.WriteJSON(w, http.StatusAccepted, resetServerPasswordResponse[httpresource.ServerProductOperation]{
			Operation: httpresource.ProductOperation(result.Operation), Password: string(result.Password),
		})
		return
	}
	httpboundary.WriteJSON(w, http.StatusAccepted, resetServerPasswordResponse[domain.Operation]{
		Operation: result.Operation, Password: string(result.Password),
	})
}

type revealServerCredentialView struct {
	Credential domain.ServerCredential `json:"credential"`
	Password   string                  `json:"password"`
}

func revealServerCredentialRoute(r *routes.Blueprint, h *handler) {
	r.Post("/credential-reveals", "", h.revealServerCredentialHandler,
		routing.JSON[revealServerCredentialView](200),
	)
}

func (server *handler) revealServerCredentialHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	actor := httpboundary.Principal(request)
	credential, plaintext, err := server.servers.RevealCredential(request.Context(), actor,
		domain.ServerID(request.PathValue("serverID")), httpboundary.RequestID(request.Context()))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	defer clear(plaintext)
	httpboundary.WriteJSON(w, http.StatusOK, revealServerCredentialView{Credential: credential, Password: string(plaintext)})
}

type submitServerActionView serverActionContinuation[httpresource.OperationView]

type serverActionContinuation[T any] struct {
	Operation    T             `json:"operation"`
	Reused       bool          `json:"reused"`
	Continuation domain.Action `json:"continuation"`
}

type reinstallActionInput struct {
	domain.ReinstallServerIntent
	Password string `json:"password,omitempty"`
}

type submitServerActionInput = routing.Either[reinstallActionInput, routing.Either[domain.EnterRescueIntent, routing.Either[domain.MigrateServerIntent, struct{}]]]

type submitServerActionResponse = routing.Either[submitServerActionView, httpresource.OperationSubmission]

func submitServerActionRoute(r *routes.Blueprint, h *handler) {
	r.Post("/actions/{action}", "", h.submitServerActionHandler,
		routing.Body[submitServerActionInput](),
		routing.JSON[submitServerActionResponse](200, 202),
		routing.Idempotency(),
	)
}

func (server *handler) submitServerActionHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "servers:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	action, ok := httpresource.PublicServerAction(request.PathValue("action"))
	if !ok {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorNotFound, Message: "Server action is not available", Status: http.StatusNotFound})
		return
	}
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var rawInput json.RawMessage
	var password []byte
	if action == domain.ActionServerReinstall {
		var input reinstallActionInput
		if err := httpboundary.DecodeJSON(request, &input); err != nil || input.ImageID == "" {
			if err == nil {
				err = httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "a system image is required", Status: http.StatusBadRequest}
			}
			server.WriteError(w, request, err)
			return
		}
		password = []byte(input.Password)
		input.Password = ""
		defer clear(password)
		rawInput, err = json.Marshal(input.ReinstallServerIntent)
		if err != nil {
			server.WriteError(w, request, err)
			return
		}
	} else if action == domain.ActionServerRescueEnter {
		var input domain.EnterRescueIntent
		if err := httpboundary.DecodeJSON(request, &input); err != nil || input.ImageRevisionID == "" {
			if err == nil {
				err = httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "image_revision_id is required", Status: http.StatusBadRequest}
			}
			server.WriteError(w, request, err)
			return
		}
		rawInput, err = json.Marshal(input)
		if err != nil {
			server.WriteError(w, request, err)
			return
		}
	} else if action == domain.ActionServerMigrate {
		var input domain.MigrateServerIntent
		if err := httpboundary.DecodeJSON(request, &input); err != nil || input.TargetHostID <= 0 ||
			input.ExpectedRevision == "" ||
			(input.Mode != domain.MigrationCold && input.Mode != domain.MigrationHybrid &&
				input.Mode != domain.PVEMigrationOffline && input.Mode != domain.PVEMigrationOnline && input.Mode != domain.PVEMigrationRestart) {
			if err == nil {
				err = httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "target_host_id, expected_revision, and mode are required", Status: http.StatusBadRequest}
			}
			server.WriteError(w, request, err)
			return
		}
		rawInput, err = json.Marshal(input)
		if err != nil {
			server.WriteError(w, request, err)
			return
		}
	} else {
		var input map[string]any
		if err := httpboundary.DecodeJSON(request, &input); err != nil {
			server.WriteError(w, request, err)
			return
		}
		if len(input) != 0 {
			server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorValidationFailed, Message: "this action accepts an empty object", Status: http.StatusBadRequest})
			return
		}
		rawInput = json.RawMessage(`{}`)
	}
	actor := httpboundary.Principal(request)
	serverID := domain.ServerID(request.PathValue("serverID"))
	if actor.Role == domain.RoleAdministrator && (action == domain.ActionServerStart || action == domain.ActionServerReboot) {
		// An explicit saved target takes precedence over automatic Host defaults.
		// Applying defaults first would invalidate the target's base revision.
		changes, err := server.Responder.Store.PendingHardwareChanges(request.Context(), serverID)
		if err != nil {
			server.WriteError(w, request, err)
			return
		}
		var plan control.NativeConfigRolloutPlan
		var pending bool
		var planErr error
		if len(changes) == 0 {
			plan, pending, planErr = server.configurations.PendingNativePlan(request.Context(), actor, serverID)
		}
		if planErr != nil {
			server.WriteError(w, request, planErr)
			return
		}
		if pending {
			operation, reused, err := server.configurations.SubmitPendingNative(request.Context(), actor,
				control.NativeConfigRolloutRequest{ServerID: serverID, PendingRevision: plan.PendingRevisionID,
					PlanDigest: plan.Plan.Digest, IdempotencyKey: key, RequestID: httpboundary.RequestID(request.Context()),
					Continue: action})
			if err != nil {
				server.WriteError(w, request, err)
				return
			}
			status := http.StatusAccepted
			if reused {
				status = http.StatusOK
			}
			httpboundary.WriteJSON(w, status, serverActionContinuation[domain.Operation]{Operation: operation, Reused: reused, Continuation: action})
			return
		}
	}
	operation, reused, err := server.servers.SubmitAction(request.Context(), actor, control.ServerActionRequest{
		ServerID: serverID, Action: action, Password: password,
		Input: rawInput, IdempotencyKey: key, RequestID: httpboundary.RequestID(request.Context()),
	})
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusAccepted
	if reused {
		status = http.StatusOK
	}
	httpresource.WriteOperationResult(w, request, status, operation, reused)
}
