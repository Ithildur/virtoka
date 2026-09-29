package userid

import (
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/httpresource"
	"github.com/Ithildur/virtoka/internal/panel/routing"
	"github.com/Ithildur/virtoka/internal/panel/security"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

func getUserRoute(r *routes.Blueprint, h *handler) {
	r.Get("", "", h.getUserHandler,
		routing.JSON[domain.User](200),
	)
}

func (server *handler) getUserHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "users:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	id := domain.UserID(request.PathValue("userID"))
	actor := httpboundary.Principal(request)
	if actor.Role == domain.RoleUser && domain.UserID(actor.ID) != id ||
		actor.Role != domain.RoleUser && actor.Role != domain.RoleAdministrator && actor.Role != domain.RoleOperator && actor.Role != domain.RoleSupport && actor.Role != domain.RoleViewer {
		server.WriteError(w, request, control.ErrForbidden)
		return
	}
	if number, err := strconv.ParseInt(string(id), 10, 64); err == nil && actor.Role == domain.RoleAdministrator {
		id, err = server.Responder.Store.VFUserID(request.Context(), number)
		if err != nil {
			server.WriteError(w, request, err)
			return
		}
	}
	user, err := server.Responder.Store.GetPlatformUser(request.Context(), id)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, user)
}

func listUserGroupsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/groups", "", h.listUserGroupsHandler,
		routing.JSON[httpboundary.Page[domain.Group]](200),
		routing.Query("cursor", "limit"),
	)
}

func (server *handler) listUserGroupsHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "users:read"); err != nil {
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
	groups, err := server.Responder.Store.ListGroups(request.Context(),
		store.GroupFilter{UserID: domain.UserID(request.PathValue("userID"))}, domain.GroupID(after), limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(groups) == limit {
		next = string(groups[len(groups)-1].ID)
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.Group]{Items: groups, NextCursor: next})
}

func getUserMFARoute(r *routes.Blueprint, h *handler) {
	r.Get("/mfa", "", h.getUserMFAHandler,
		routing.JSON[store.MFAStatus](200),
	)
}

func (server *handler) getUserMFAHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "users:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	id := domain.UserID(request.PathValue("userID"))
	actor := httpboundary.Principal(request)
	if actor.Role == domain.RoleUser && domain.UserID(actor.ID) != id ||
		actor.Role != domain.RoleUser && actor.Role != domain.RoleAdministrator && actor.Role != domain.RoleOperator && actor.Role != domain.RoleSupport && actor.Role != domain.RoleViewer {
		server.WriteError(w, request, control.ErrForbidden)
		return
	}
	status, err := server.Responder.Store.UserMFAStatus(request.Context(), id)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, status)
}

type replaceUserRecoveryCodesView struct {
	MFA           store.MFAStatus `json:"mfa"`
	RecoveryCodes []string        `json:"recovery_codes"`
	Reused        bool            `json:"reused"`
}

func replaceUserRecoveryCodesRoute(r *routes.Blueprint, h *handler) {
	r.Post("/mfa/recovery-codes", "", h.replaceUserRecoveryCodesHandler,
		routing.JSON[replaceUserRecoveryCodesView](200),
		routing.Idempotency(),
	)
}

func (server *handler) replaceUserRecoveryCodesHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "users:write"); err != nil {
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
	if err := httpresource.DecodeEmptyObject(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	userID := domain.UserID(request.PathValue("userID"))
	codes := make([]string, 0, 10)
	var status store.MFAStatus
	reused := false
	err = server.Responder.Store.Write(request.Context(), func(tx *store.PlatformTx) error {
		receipt, err := tx.CommandReceipt(request.Context(), store.CommandRequest{
			PrincipalID: actor.ID, Method: http.MethodPost,
			Scope: "/api/v1/users/" + string(userID) + "/mfa/recovery-codes",
			Key:   command.Key, Input: json.RawMessage(`{}`), ExpiresAt: time.Now().UTC().Add(7 * 24 * time.Hour),
		})
		if err != nil {
			return err
		}
		if receipt.Reused {
			reused = true
			return json.Unmarshal(receipt.Response, &status)
		}
		hashes := make([][sha256.Size]byte, 10)
		for index := range hashes {
			code, err := security.NewRecoveryCode()
			if err != nil {
				return err
			}
			codes = append(codes, code)
			hashes[index] = security.RecoveryCodeHash(code)
		}
		status, err = tx.ReplaceUserRecoveryCodes(request.Context(), userID, hashes)
		if err != nil {
			return err
		}
		_, err = tx.AppendAudit(request.Context(), store.AuditCreate{
			RequestID: command.RequestID,
			Actor:     domain.PrincipalRef{Kind: actor.Kind, ID: actor.ID, Role: actor.Role},
			Action:    "mfa.recovery_codes.replace",
			Resource:  domain.ResourceRef{Kind: domain.ResourceKindUser, ID: string(userID)},
			After:     json.RawMessage(`{"remaining_recovery_codes":10}`), Result: domain.AuditSucceeded,
		})
		if err != nil {
			return err
		}
		response, err := json.Marshal(status)
		if err != nil {
			return err
		}
		return tx.CommitCommand(request.Context(), receipt, http.StatusOK, response)
	})
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, replaceUserRecoveryCodesView{MFA: status, RecoveryCodes: codes, Reused: reused})
}

type changeUserRoleView struct {
	User   domain.User `json:"user"`
	Reused bool        `json:"reused"`
}

func changeUserRoleRoute(r *routes.Blueprint, h *handler) {
	r.Post("/role", "", h.changeUserRoleHandler,
		routing.Body[control.UserRoleChange](),
		routing.JSON[changeUserRoleView](200),
		routing.Idempotency(),
	)
}

func (server *handler) changeUserRoleHandler(w http.ResponseWriter, request *http.Request) {
	var input control.UserRoleChange
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	user, reused, err := server.management.ChangeUserRole(request.Context(), httpboundary.Principal(request), command,
		domain.UserID(request.PathValue("userID")), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, changeUserRoleView{User: user, Reused: reused})
}

type changeUserProfileView struct {
	User   domain.User `json:"user"`
	Reused bool        `json:"reused"`
}

func changeUserProfileRoute(r *routes.Blueprint, h *handler) {
	r.Patch("", "", h.changeUserProfileHandler,
		routing.Body[control.UserProfileChange](),
		routing.JSON[changeUserProfileView](200),
		routing.Idempotency(),
	)
}

func (server *handler) changeUserProfileHandler(w http.ResponseWriter, request *http.Request) {
	var input control.UserProfileChange
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	user, reused, err := server.management.ChangeUserProfile(request.Context(), httpboundary.Principal(request), command,
		domain.UserID(request.PathValue("userID")), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, changeUserProfileView{User: user, Reused: reused})
}

type resetUserPasswordView struct {
	User   domain.User `json:"user"`
	Reused bool        `json:"reused"`
}

func resetUserPasswordRoute(r *routes.Blueprint, h *handler) {
	r.Post("/password-reset", "", h.resetUserPasswordHandler,
		routing.Body[control.UserPasswordReset](),
		routing.JSON[resetUserPasswordView](200),
		routing.Idempotency(),
	)
}

func (server *handler) resetUserPasswordHandler(w http.ResponseWriter, request *http.Request) {
	var input control.UserPasswordReset
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		input.Password = ""
		server.WriteError(w, request, err)
		return
	}
	user, reused, err := server.management.ResetUserPassword(request.Context(), httpboundary.Principal(request), command,
		domain.UserID(request.PathValue("userID")), input)
	input.Password = ""
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, resetUserPasswordView{User: user, Reused: reused})
}

type changeUserLifecycleView struct {
	User   domain.User `json:"user"`
	Reused bool        `json:"reused"`
}

func changeUserLifecycleRoute(r *routes.Blueprint, h *handler) {
	r.Post("/lifecycle", "", h.changeUserLifecycleHandler,
		routing.Body[control.UserLifecycleChange](),
		routing.JSON[changeUserLifecycleView](200),
		routing.Idempotency(),
	)
}

func (server *handler) changeUserLifecycleHandler(w http.ResponseWriter, request *http.Request) {
	var input control.UserLifecycleChange
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	user, reused, err := server.management.ChangeUserLifecycle(request.Context(), httpboundary.Principal(request), command,
		domain.UserID(request.PathValue("userID")), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, changeUserLifecycleView{User: user, Reused: reused})
}
