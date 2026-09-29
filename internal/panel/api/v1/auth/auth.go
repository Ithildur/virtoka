package auth

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"image/png"
	"net/http"
	"strings"
	"time"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	platformauth "github.com/Ithildur/virtoka/internal/panel/auth"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
	"github.com/Ithildur/virtoka/internal/panel/store"
	"github.com/boombuler/barcode"
	"github.com/boombuler/barcode/qr"
)

type loginRequest struct {
	Account             string `json:"account"`
	Password            string `json:"password"`
	SecondFactor        string `json:"second_factor,omitempty"`
	WithoutMFAConfirmed bool   `json:"without_mfa_confirmed,omitzero"`
}

type sessionVerifyRequest struct {
	Password     string `json:"password"`
	SecondFactor string `json:"second_factor,omitempty"`
}

func verifySessionRoute(r *routes.Blueprint, h *handler) {
	r.Post("/session/verify", "", h.verifySessionHandler, routing.Body[sessionVerifyRequest](), routing.Empty(204))
}

func (server *handler) verifySessionHandler(w http.ResponseWriter, request *http.Request) {
	identity := httpboundary.SessionIdentity(request)
	if !identity.CookieAuth {
		server.WriteError(w, request, control.ErrForbidden)
		return
	}
	var input sessionVerifyRequest
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	principal, err := server.Responder.Store.PasswordPrincipalByID(request.Context(), identity.Session.PrincipalKind, identity.Session.PrincipalID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			err = platformauth.ErrInvalidCredentials
		}
		server.WriteError(w, request, err)
		return
	}
	account := strings.ToLower(strings.TrimSpace(principal.Email))
	client := httpboundary.RemoteAddress(request)
	now := time.Now().UTC()
	if !server.loginLimiter.Allow("ip:"+client, now) || !server.loginLimiter.Allow("account:"+account, now) {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorRateLimited, Message: "too many authentication attempts", Status: http.StatusTooManyRequests})
		return
	}
	factorLimiter, factorScope := server.mfaLimiter, "totp-login:"
	if looksLikeRecoveryCode(input.SecondFactor) {
		factorLimiter, factorScope = server.recoveryLimiter, "recovery-login:"
	}
	if input.SecondFactor != "" && !factorLimiter.Allow(factorScope+client+":"+account, now) {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorRateLimited, Message: "too many authentication attempts", Status: http.StatusTooManyRequests})
		return
	}
	_, err = server.auth.Login(request.Context(), platformauth.LoginRequest{Account: account, Password: input.Password, SecondFactor: input.SecondFactor, RequestID: httpboundary.RequestID(request.Context()), Session: &identity.Session})
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	server.loginLimiter.Reset("ip:"+client, "account:"+account)
	if input.SecondFactor != "" {
		factorLimiter.Reset(factorScope + client + ":" + account)
	}
	w.WriteHeader(http.StatusNoContent)
}

type mfaEnrollmentStartRequest struct {
	Account  string `json:"account"`
	Password string `json:"password"`
}

type mfaEnrollmentConfirmRequest struct {
	ChallengeToken        string `json:"challenge_token"`
	Code                  string `json:"code"`
	GenerateRecoveryCodes *bool  `json:"generate_recovery_codes,omitzero"`
}

type passwordChangeRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

type accountProfileChangeRequest struct {
	Email     string `json:"email"`
	LastName  string `json:"last_name"`
	FirstName string `json:"first_name"`
}

type apiTokenRequest struct {
	Name      string     `json:"name"`
	Scopes    []string   `json:"scopes"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

type loginView struct {
	Principal domain.AuthPrincipal `json:"principal"`
}

func loginRoute(r *routes.Blueprint, h *handler) {
	r.Post("/login", "", h.loginHandler, routes.Auth(routes.AuthPublic),
		routing.Body[loginRequest](),
		routing.JSON[loginView](200),
	)
}

func (server *handler) loginHandler(w http.ResponseWriter, request *http.Request) {
	if request.Header.Get("Origin") != server.origin {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorForbidden, Message: "request origin is not trusted", Status: http.StatusForbidden})
		return
	}
	var input loginRequest
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	now := time.Now().UTC()
	account := strings.ToLower(strings.TrimSpace(input.Account))
	client := httpboundary.RemoteAddress(request)
	if !server.loginLimiter.Allow("ip:"+httpboundary.RemoteAddress(request), now) ||
		!server.loginLimiter.Allow("account:"+account, now) {
		server.AuditDenied(request, "auth.loginHandler.rate_limited", "login-rate-limit")
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorRateLimited, Message: "too many authentication attempts", Status: http.StatusTooManyRequests})
		return
	}
	factorLimiter := server.mfaLimiter
	factorScope := "totp-login:"
	if looksLikeRecoveryCode(input.SecondFactor) {
		factorLimiter = server.recoveryLimiter
		factorScope = "recovery-login:"
	}
	if input.SecondFactor != "" && !factorLimiter.Allow(factorScope+client+":"+account, now) {
		server.AuditDenied(request, "auth.second_factor.rate_limited", account)
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorRateLimited, Message: "too many authentication attempts", Status: http.StatusTooManyRequests})
		return
	}
	result, err := server.auth.Login(request.Context(), platformauth.LoginRequest{
		Account: input.Account, Password: input.Password, SecondFactor: input.SecondFactor,
		WithoutMFAConfirmed: input.WithoutMFAConfirmed,
		RequestID:           httpboundary.RequestID(request.Context()),
	})
	if err != nil {
		if errors.Is(err, platformauth.ErrMFAChoiceRequired) {
			server.loginLimiter.Reset("ip:"+httpboundary.RemoteAddress(request), "account:"+account)
		}
		server.WriteError(w, request, err)
		return
	}
	server.loginLimiter.Reset("ip:"+httpboundary.RemoteAddress(request), "account:"+account)
	if input.SecondFactor != "" {
		factorLimiter.Reset(factorScope + client + ":" + account)
	}
	server.SetSessionCookies(w, result.SessionToken, result.CSRFToken)
	httpboundary.WriteJSON(w, http.StatusOK, loginView{Principal: result.Principal})
}

func startMFAEnrollmentRoute(r *routes.Blueprint, h *handler) {
	r.Post("/mfa/enrollment", "", h.startMFAEnrollmentHandler, routes.Auth(routes.AuthPublic),
		routing.Body[mfaEnrollmentStartRequest](),
		routing.JSON[platformauth.MFAEnrollmentStartResult](201),
	)
}

func (server *handler) startMFAEnrollmentHandler(w http.ResponseWriter, request *http.Request) {
	if request.Header.Get("Origin") != server.origin {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorForbidden, Message: "request origin is not trusted", Status: http.StatusForbidden})
		return
	}
	var input mfaEnrollmentStartRequest
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	now := time.Now().UTC()
	account := strings.ToLower(strings.TrimSpace(input.Account))
	if !server.mfaLimiter.Allow("enroll-ip:"+httpboundary.RemoteAddress(request), now) ||
		!server.mfaLimiter.Allow("enroll-account:"+account, now) {
		server.AuditDenied(request, "mfa.enrollment.rate_limited", "mfa-enrollment-rate-limit")
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorRateLimited, Message: "too many authentication attempts", Status: http.StatusTooManyRequests})
		return
	}
	result, err := server.auth.StartMFAEnrollment(request.Context(), platformauth.MFAEnrollmentStartRequest{
		Account: input.Account, Password: input.Password, RequestID: httpboundary.RequestID(request.Context()),
	})
	input.Password = ""
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	code, err := qr.Encode(result.URI, qr.M, qr.Auto)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	code, err = barcode.Scale(code, 256, 256)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var image bytes.Buffer
	if err = png.Encode(&image, code); err != nil {
		server.WriteError(w, request, err)
		return
	}
	result.QRCode = "data:image/png;base64," + base64.StdEncoding.EncodeToString(image.Bytes())
	server.mfaLimiter.Reset("enroll-ip:"+httpboundary.RemoteAddress(request), "enroll-account:"+account)
	httpboundary.WriteJSON(w, http.StatusCreated, result)
}

func confirmMFAEnrollmentRoute(r *routes.Blueprint, h *handler) {
	r.Post("/mfa/enrollment/confirm", "", h.confirmMFAEnrollmentHandler, routes.Auth(routes.AuthPublic),
		routing.Body[mfaEnrollmentConfirmRequest](),
		routing.JSON[platformauth.MFAEnrollmentConfirmResult](200),
	)
}

func (server *handler) confirmMFAEnrollmentHandler(w http.ResponseWriter, request *http.Request) {
	if request.Header.Get("Origin") != server.origin {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorForbidden, Message: "request origin is not trusted", Status: http.StatusForbidden})
		return
	}
	var input mfaEnrollmentConfirmRequest
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	now := time.Now().UTC()
	challengeKey := mfaEnrollmentRateKey(input.ChallengeToken)
	if !server.mfaLimiter.Allow("confirm-ip:"+httpboundary.RemoteAddress(request), now) ||
		!server.mfaLimiter.Allow(challengeKey, now) {
		server.AuditDenied(request, "mfa.enrollment.confirm.rate_limited", "mfa-enrollment-rate-limit")
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorRateLimited, Message: "too many authentication attempts", Status: http.StatusTooManyRequests})
		return
	}
	result, err := server.auth.ConfirmMFAEnrollment(request.Context(), platformauth.MFAEnrollmentConfirmRequest{
		ChallengeToken: input.ChallengeToken, Code: input.Code,
		GenerateRecoveryCodes: input.GenerateRecoveryCodes == nil || *input.GenerateRecoveryCodes,
		RequestID:             httpboundary.RequestID(request.Context()),
	})
	input.ChallengeToken = ""
	input.Code = ""
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	server.mfaLimiter.Reset("confirm-ip:"+httpboundary.RemoteAddress(request), challengeKey)
	httpboundary.WriteJSON(w, http.StatusOK, result)
}

func mfaEnrollmentRateKey(token string) string {
	hash := sha256.Sum256([]byte(token))
	return fmt.Sprintf("mfa-challenge:%x", hash[:8])
}

func looksLikeRecoveryCode(value string) bool {
	if len(value) != 35 {
		return false
	}
	for index, character := range value {
		if index == 8 || index == 17 || index == 26 {
			if character != '-' {
				return false
			}
			continue
		}
		if character < '0' || character > '9' && character < 'a' || character > 'f' {
			return false
		}
	}
	return true
}

type sessionView struct {
	Principal domain.AuthPrincipal `json:"principal"`
}

func sessionRoute(r *routes.Blueprint, h *handler) {
	r.Get("/session", "", h.sessionHandler,
		routing.JSON[sessionView](200),
	)
}

func (server *handler) sessionHandler(w http.ResponseWriter, request *http.Request) {
	httpboundary.WriteJSON(w, http.StatusOK, sessionView{Principal: httpboundary.AccountPrincipal(request)})
}

func impersonateRoute(r *routes.Blueprint, h *handler) {
	r.Post("/session/impersonate", "Open the customer portal as an administrator", h.impersonateHandler,
		routes.Parameters(routes.Parameter{Name: httpboundary.ImpersonationHeader, In: routes.ParameterHeader, Required: true, Schema: routes.SchemaOf[string]("")}),
		routing.JSON[sessionView](200),
	)
}

func (server *handler) impersonateHandler(w http.ResponseWriter, request *http.Request) {
	principal := httpboundary.AccountPrincipal(request)
	if !principal.Impersonating() {
		server.WriteError(w, request, control.ErrForbidden)
		return
	}
	if err := server.auditImpersonation(request, principal, "user.impersonation.start"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, sessionView{Principal: principal})
}

func (server *handler) auditImpersonation(request *http.Request, principal domain.AuthPrincipal, action string) error {
	ctx := request.Context()
	return server.Responder.Store.Write(ctx, func(tx *store.PlatformTx) error {
		_, err := tx.AppendAudit(ctx, store.AuditCreate{
			RequestID: httpboundary.RequestID(ctx), Action: action, Result: domain.AuditSucceeded,
			Actor:    domain.PrincipalRef{Kind: principal.Kind, ID: principal.ID, Role: principal.Role},
			Resource: domain.ResourceRef{Kind: domain.ResourceKindUser, ID: principal.ID},
		})
		return err
	})
}

type renewSessionView struct {
	Principal domain.AuthPrincipal `json:"principal"`
}

func renewSessionRoute(r *routes.Blueprint, h *handler) {
	r.Post("/session", "", h.renewSessionHandler,
		routing.DuringMaintenance(),
		routing.JSON[renewSessionView](200),
	)
}

func (server *handler) renewSessionHandler(w http.ResponseWriter, request *http.Request) {
	identity := httpboundary.SessionIdentity(request)
	if !identity.CookieAuth {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorForbidden, Message: "ticket renewal requires a browser session", Status: http.StatusForbidden})
		return
	}
	cookie, err := request.Cookie(server.SessionCookie)
	if err != nil {
		server.WriteError(w, request, platformauth.ErrInvalidCredentials)
		return
	}
	renewal, err := server.auth.RenewSession(request.Context(), identity.Session, cookie.Value)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	if renewal.SessionToken != "" {
		server.SetSessionCookies(w, renewal.SessionToken, renewal.CSRFToken)
	}
	httpboundary.WriteJSON(w, http.StatusOK, renewSessionView{Principal: identity.Principal})
}

type accountProfileView struct {
	Principal   domain.AuthPrincipal `json:"principal"`
	User        *domain.User         `json:"user,omitzero"`
	TokenScopes []string             `json:"token_scopes"`
}

func accountProfileRoute(r *routes.Blueprint, h *handler) {
	r.Get("/profile", "", h.accountProfileHandler,
		routing.JSON[accountProfileView](200),
	)
}

func (server *handler) accountProfileHandler(w http.ResponseWriter, request *http.Request) {
	identity := httpboundary.AccountPrincipal(request)
	response := accountProfileView{Principal: identity, TokenScopes: []string{}}
	if identity.Kind == domain.PrincipalKindUser {
		user, err := server.Responder.Store.GetPlatformUser(request.Context(), domain.UserID(identity.ID))
		if err != nil {
			server.WriteError(w, request, err)
			return
		}
		response.User = &user
		response.TokenScopes = store.APITokenScopes(identity.Role, httpboundary.Principal(request).Role)
	}
	httpboundary.WriteJSON(w, http.StatusOK, response)
}

func changePasswordRoute(r *routes.Blueprint, h *handler) {
	r.Post("/password", "", h.changePasswordHandler,
		routing.Body[passwordChangeRequest](),
		routing.Empty(204),
	)
}

func (server *handler) changePasswordHandler(w http.ResponseWriter, request *http.Request) {
	identity := httpboundary.Principal(request)
	if !server.loginLimiter.Allow("password-change:"+identity.ID, time.Now().UTC()) {
		server.AuditDenied(request, "auth.password.rate_limited", identity.ID)
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorRateLimited, Message: "too many password change attempts", Status: http.StatusTooManyRequests})
		return
	}
	var input passwordChangeRequest
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	err := server.auth.ChangePassword(request.Context(), identity, platformauth.PasswordChange{
		CurrentPassword: input.CurrentPassword, NewPassword: input.NewPassword,
		RequestID: httpboundary.RequestID(request.Context()),
	})
	input.CurrentPassword = ""
	input.NewPassword = ""
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	server.loginLimiter.Reset("password-change:" + identity.ID)
	if !identity.Impersonating() {
		server.ClearSessionCookies(w)
	}
	w.WriteHeader(http.StatusNoContent)
}

type changeAccountProfileView struct {
	User domain.User `json:"user"`
}

func changeAccountProfileRoute(r *routes.Blueprint, h *handler) {
	r.Patch("/profile", "", h.changeAccountProfileHandler,
		routing.Body[accountProfileChangeRequest](),
		routing.JSON[changeAccountProfileView](200),
	)
}

func (server *handler) changeAccountProfileHandler(w http.ResponseWriter, request *http.Request) {
	var input accountProfileChangeRequest
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	user, err := server.auth.ChangeProfile(request.Context(), httpboundary.Principal(request), platformauth.ProfileChange{
		Email: input.Email, LastName: input.LastName, FirstName: input.FirstName,
		RequestID: httpboundary.RequestID(request.Context()),
	})
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, changeAccountProfileView{User: user})
}

func logoutRoute(r *routes.Blueprint, h *handler) {
	r.Post("/logout", "", h.logoutHandler,
		routing.DuringMaintenance(),
		routing.Empty(204),
	)
}

func (server *handler) logoutHandler(w http.ResponseWriter, request *http.Request) {
	identity := httpboundary.SessionIdentity(request)
	if !identity.CookieAuth {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorForbidden, Message: "logout requires a browser session", Status: http.StatusForbidden})
		return
	}
	if identity.Principal.Impersonating() {
		if err := server.auditImpersonation(request, identity.Principal, "user.impersonation.stop"); err != nil {
			server.WriteError(w, request, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err := server.auth.Logout(request.Context(), identity.Principal, httpboundary.RequestID(request.Context())); err != nil {
		server.WriteError(w, request, err)
		return
	}
	server.ClearSessionCookies(w)
	w.WriteHeader(http.StatusNoContent)
}

func createAPITokenRoute(r *routes.Blueprint, h *handler) {
	r.Post("/tokens", "", h.createAPITokenHandler,
		routing.Body[apiTokenRequest](),
		routing.JSON[platformauth.APITokenResult](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) createAPITokenHandler(w http.ResponseWriter, request *http.Request) {
	identity := httpboundary.Principal(request)
	if identity.Kind == domain.PrincipalKindAPIToken || identity.SessionID == "" {
		server.WriteError(w, request, control.ErrForbidden)
		return
	}
	if !identity.HasRecentSession(time.Now().UTC(), 10*time.Minute) {
		server.WriteError(w, request, control.ErrRecentAuthentication)
		return
	}
	if !server.tokenLimiter.Allow("principal:"+identity.ID, time.Now().UTC()) {
		server.AuditDenied(request, "api_token.create.rate_limited", identity.ID)
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorRateLimited, Message: "too many API token requests", Status: http.StatusTooManyRequests})
		return
	}
	var input apiTokenRequest
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	result, err := server.auth.CreateAPIToken(request.Context(), identity, platformauth.APITokenRequest{
		Name: input.Name, Scopes: input.Scopes, ExpiresAt: input.ExpiresAt,
		RequestID:      httpboundary.RequestID(request.Context()),
		IdempotencyKey: key,
	})
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusCreated
	if result.Reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, result)
}

func listAPITokensRoute(r *routes.Blueprint, h *handler) {
	r.Get("/tokens", "", h.listAPITokensHandler,
		routing.JSON[httpboundary.Page[domain.APIToken]](200),
		routing.Query("cursor", "limit"),
	)
}

func (server *handler) listAPITokensHandler(w http.ResponseWriter, request *http.Request) {
	identity := httpboundary.Principal(request)
	if identity.SessionID == "" {
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorForbidden, Message: "API token management requires a browser session", Status: http.StatusForbidden})
		return
	}
	after, limit, err := httpboundary.Pagination(request, 50, 200)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	tokens, err := server.auth.ListAPITokens(request.Context(), identity, after, limit)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	next := ""
	if len(tokens) == limit {
		next = tokens[len(tokens)-1].ID
	}
	httpboundary.WriteJSON(w, http.StatusOK, httpboundary.Page[domain.APIToken]{Items: tokens, NextCursor: next})
}

func revokeAPITokenRoute(r *routes.Blueprint, h *handler) {
	r.Delete("/tokens/{tokenID}", "", h.revokeAPITokenHandler,
		routing.Empty(204),
		routing.Idempotency(),
	)
}

func (server *handler) revokeAPITokenHandler(w http.ResponseWriter, request *http.Request) {
	identity := httpboundary.Principal(request)
	if identity.Kind == domain.PrincipalKindAPIToken || identity.SessionID == "" {
		server.WriteError(w, request, control.ErrForbidden)
		return
	}
	if !identity.HasRecentSession(time.Now().UTC(), 10*time.Minute) {
		server.WriteError(w, request, control.ErrRecentAuthentication)
		return
	}
	if !server.tokenLimiter.Allow("principal:"+identity.ID, time.Now().UTC()) {
		server.AuditDenied(request, "api_token.revoke.rate_limited", identity.ID)
		server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorRateLimited, Message: "too many API token requests", Status: http.StatusTooManyRequests})
		return
	}
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	if _, err := server.auth.RevokeAPIToken(request.Context(), identity, request.PathValue("tokenID"), httpboundary.RequestID(request.Context()), key); err != nil {
		server.WriteError(w, request, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
