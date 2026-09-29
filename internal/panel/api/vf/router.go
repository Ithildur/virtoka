// Package vf adapts VirtFusion's WHMCS wire contract to the Panel services.
package vf

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/auth"
	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// Prefix is the upstream location used by the WHMCS virtual host.
const Prefix = "/api/vf/v1"

// Describe adds the bearer-only security and legacy error envelopes to the resolved routes.
func Describe(route *routes.Route) {
	if route.Auth == routes.AuthRequired {
		routes.Security(routes.SecurityRequirement{{Name: "apiToken", Type: routes.SecurityHTTP, Scheme: "bearer", BearerFormat: "opaque API token"}})(route)
	}
	routing.Empty(401)(route)
	routing.JSON[message](403, 404)(route)
	routing.JSON[validation](422)(route)
	if route.Auth == routes.AuthRequired {
		routing.JSON[throttled](429)(route)
	}
	routes.Respond("default", routes.Response{Description: "VirtFusion API error", Content: routes.Content{"application/json": routes.SchemaOf[message]("")}})(route)
}

type handler struct {
	db         *store.Platform
	management *control.ManagementService
	servers    *control.ServerService
	configs    *control.ConfigurationService
	auth       *auth.Service
	cookies    httpboundary.Cookies
}

// Routes declares the endpoints consumed by the Direct Provisioning module.
func Routes(db *store.Platform, management *control.ManagementService, servers *control.ServerService, configs *control.ConfigurationService, authentication *auth.Service, cookies httpboundary.Cookies) *routes.Blueprint {
	r := routes.NewBlueprint(routes.DefaultAuth(routes.AuthRequired))
	h := &handler{db, management, servers, configs, authentication, cookies}
	r.Get("/users/{ref}/byExtRelation", "", h.user, routing.Query("relStr"), routing.JSON[data[userView]](200))
	r.Post("/users", "", h.createUser, routing.Body[createUser](), routing.JSON[data[userView]](201))
	r.Post("/users/{ref}/byExtRelation/resetPassword", "", h.resetPassword, routing.Query("relStr"), routing.JSON[data[credential]](201))
	r.Post("/users/{ref}/serverAuthenticationTokens/{id}", "", h.loginTokens, routing.Query("relStr"), routing.JSON[data[loginResponse]](200))
	r.Get("/servers/{id}", "", h.server, routing.JSON[data[serverView]](200))
	r.Post("/servers", "", h.createServer, routing.Body[createServerRequest](), routing.JSON[data[serverView]](201))
	r.Get("/token_authenticate/", "", h.redeem, routes.Auth(routes.AuthPublic), routing.Query("1", "2"), routing.Empty(303))
	r.Post("/servers/{id}/suspend", "", h.action(domain.ActionServerSuspend), routing.Empty(204), routing.JSON[message](409, 423))
	r.Post("/servers/{id}/unsuspend", "", h.action(domain.ActionServerUnsuspend), routing.Empty(204), routing.JSON[message](409, 423))
	r.Delete("/servers/{id}", "", h.action(domain.ActionServerDestroy), routing.Empty(204), routing.JSON[message](423))
	r.Put("/servers/{id}/package/{package}", "", h.changePackage, routing.JSON[packageChange](200), routing.JSON[validation](423))
	return r
}

type packageChange struct {
	Info []string `json:"info"`
}

func (h *handler) changePackage(w http.ResponseWriter, r *http.Request) {
	id, err := h.serverID(r)
	if err != nil {
		failure(w, r, err, "server not found")
		return
	}
	pkg, err := strconv.ParseInt(r.PathValue("package"), 10, 64)
	if err != nil || pkg <= 0 {
		failure(w, r, store.ErrNotFound, "package not found")
		return
	}
	ctx := r.Context()
	revision, err := h.db.VFPackageRevision(ctx, pkg)
	if err != nil {
		failure(w, r, err, "package not found")
		return
	}
	facts, err := h.db.ServerAccessFacts(ctx, id, time.Now().UTC(), httpboundary.AccountPrincipal(r))
	if err != nil {
		failure(w, r, err, "server not found")
		return
	}
	if facts.Server.Suspended {
		httpboundary.WriteJSON(w, 423, validation{[]string{"server suspended"}})
		return
	}
	if facts.ActiveOperationLock || facts.Server.AdministrativeState == domain.AdministrativeStateHeld {
		httpboundary.WriteJSON(w, 423, validation{[]string{"pending tasks in queue"}})
		return
	}
	result, _, err := h.management.ChangePlan(ctx, httpboundary.AccountPrincipal(r), command(r), id, control.PlanChange{PlanRevisionID: revision, Reason: "WHMCS ChangePackage"}, h.configs)
	if err != nil {
		failure(w, r, err, "server not found")
		return
	}
	info := []string{}
	if result.RetainsQoS {
		info = append(info, "Existing network and disk I/O limits were retained.")
	}
	httpboundary.WriteJSON(w, 200, packageChange{Info: info})
}

func (h *handler) redeem(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodHead {
		w.Header().Set("Allow", http.MethodGet)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	session, id, err := h.auth.RedeemVFLogin(r.Context(), q.Get("1"), q.Get("2"), httpboundary.RequestID(r.Context()))
	if errors.Is(err, auth.ErrInvalidCredentials) {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if err != nil {
		failure(w, r, err, "user not found")
		return
	}
	h.cookies.SetSessionCookies(w, session.SessionToken, session.CSRFToken)
	http.Redirect(w, r, "/servers/"+url.PathEscape(string(id)), http.StatusSeeOther)
}

type data[T any] struct {
	Data T `json:"data"`
}

type message struct {
	Message string `json:"msg"`
}

type validation struct {
	Errors []string `json:"errors"`
}

type throttled struct {
	Errors     []string `json:"errors"`
	RetryAfter int      `json:"retry_after_seconds,omitempty"`
}

// BearerAuth shares the API request and authentication-failure limits across VF routes.
func BearerAuth(service *auth.Service) routes.Middleware {
	const rpm = 5000
	requests := httpboundary.NewLimiter(rpm, time.Minute, 4096)
	failures := httpboundary.NewLimiter(10, time.Minute, 4096)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			now, peer := time.Now(), httpboundary.RemoteAddress(r)
			if reset := failures.RetryAt(peer, now); !reset.IsZero() {
				seconds := int(math.Ceil(reset.Sub(now).Seconds()))
				w.Header().Set("Retry-After", strconv.Itoa(seconds))
				httpboundary.WriteJSON(w, 429, throttled{[]string{"Too many authentication attempts. Try again later."}, seconds})
				return
			}
			bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !ok || bearer == "" {
				failures.Allow(peer, now)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			actor, err := service.AuthenticateAPIToken(r.Context(), bearer)
			if errors.Is(err, auth.ErrInvalidCredentials) {
				failures.Allow(peer, now)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if err != nil {
				failure(w, r, err, "")
				return
			}
			failures.Reset(peer)
			allowed, remaining, reset := requests.Take(actor.TokenID, now)
			w.Header().Set("X-RateLimit-Limit", strconv.Itoa(rpm))
			w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(remaining))
			w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10))
			if !allowed {
				w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(reset.Sub(now).Seconds()))))
				httpboundary.WriteJSON(w, 429, throttled{Errors: []string{"Too Many Requests"}})
				return
			}
			resource, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, Prefix+"/"), "/")
			scope := resource + ":write"
			if r.Method == http.MethodGet || r.Method == http.MethodHead {
				scope = resource + ":read"
			}
			if actor.Role != domain.RoleAdministrator || !actor.HasScope(scope) {
				failure(w, r, control.ErrForbidden, "")
				return
			}
			ctx := context.WithValue(r.Context(), httpboundary.PrincipalKey, httpboundary.Identity{Principal: actor})
			next.ServeHTTP(w, r.WithContext(routes.WithAuthenticated(ctx)))
		})
	}
}

func failure(w http.ResponseWriter, r *http.Request, err error, missing string) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		httpboundary.WriteJSON(w, 404, message{missing})
	case errors.Is(err, control.ErrForbidden):
		httpboundary.WriteJSON(w, 403, message{"the API token does not have the necessary permissions"})
	case errors.Is(err, store.ErrInvalid), errors.Is(err, store.ErrConflict), errors.Is(err, control.ErrValidation):
		httpboundary.WriteJSON(w, 422, validation{[]string{httpboundary.ClassifyError(err).Message}})
	default:
		status := httpboundary.ClassifyError(err).Status
		if status >= 500 {
			slog.ErrorContext(r.Context(), "VirtFusion API request failed", "request_id", httpboundary.RequestID(r.Context()), "error", err)
		}
		httpboundary.WriteJSON(w, status, message{http.StatusText(status)})
	}
}

func command(r *http.Request) control.Command {
	id := httpboundary.RequestID(r.Context())
	return control.Command{RequestID: id, Key: id}
}

func (h *handler) serverID(r *http.Request) (domain.ServerID, error) {
	number, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || number < 1 {
		return "", store.ErrNotFound
	}
	return h.db.VFServerID(r.Context(), number)
}

func (h *handler) action(action domain.Action) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := h.serverID(r)
		if err != nil {
			failure(w, r, err, "server not found")
			return
		}
		actor, cmd := httpboundary.AccountPrincipal(r), command(r)
		facts, err := h.db.ServerAccessFacts(r.Context(), id, time.Now().UTC(), actor)
		if err != nil {
			failure(w, r, err, "server not found")
			return
		}
		if facts.ActiveOperationLock || facts.Server.AdministrativeState == domain.AdministrativeStateHeld {
			httpboundary.WriteJSON(w, 423, message{"pending tasks in queue"})
			return
		}
		if action == domain.ActionServerSuspend && facts.Server.Suspended {
			httpboundary.WriteJSON(w, 409, message{"server already suspended"})
			return
		}
		if action == domain.ActionServerUnsuspend && !facts.Server.Suspended {
			httpboundary.WriteJSON(w, 409, message{"server not suspended"})
			return
		}
		if facts.InstallationPending && action != domain.ActionServerDestroy {
			err = h.management.SuspendPreallocation(r.Context(), actor, cmd, id, action == domain.ActionServerSuspend)
		} else {
			_, _, err = h.servers.SubmitAction(r.Context(), actor, control.ServerActionRequest{
				ServerID: id, RequestID: cmd.RequestID, IdempotencyKey: cmd.Key, Action: action, BillingLifecycle: true,
			})
		}
		if err != nil {
			failure(w, r, err, "server not found")
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}
