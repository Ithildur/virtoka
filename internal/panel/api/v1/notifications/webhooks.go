package notifications

import (
	"github.com/Ithildur/EiluneKit/http/routes"
	domain "github.com/Ithildur/virtoka/internal/domain"
	"net/http"

	"github.com/Ithildur/virtoka/internal/panel/control"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
)

func listWebhooksRoute(r *routes.Blueprint, h *handler) {
	r.Get("/webhooks", "", h.listWebhooksHandler,
		routing.JSON[[]domain.WebhookEndpoint](200),
	)
}

func (server *handler) listWebhooksHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "settings:read"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	endpoints, err := server.notifications.ListWebhooks(request.Context(), httpboundary.Principal(request))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, endpoints)
}

func getMailSettingsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/email", "", h.getMailSettingsHandler,
		routing.JSON[domain.MailSettings](200),
	)
}

func (server *handler) getMailSettingsHandler(w http.ResponseWriter, request *http.Request) {
	settings, err := server.notifications.GetMailSettings(request.Context(), httpboundary.Principal(request))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, settings)
}

type setMailSettingsView struct {
	Settings domain.MailSettings `json:"settings"`
	Reused   bool                `json:"reused"`
}

func setMailSettingsRoute(r *routes.Blueprint, h *handler) {
	r.Put("/email", "", h.setMailSettingsHandler,
		routing.Body[control.MailSettingsChange](),
		routing.JSON[setMailSettingsView](200),
		routing.Idempotency(),
	)
}

func (server *handler) setMailSettingsHandler(w http.ResponseWriter, request *http.Request) {
	var input control.MailSettingsChange
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	settings, reused, err := server.notifications.SetMailSettings(request.Context(), httpboundary.Principal(request),
		control.Command{Key: key, RequestID: httpboundary.RequestID(request.Context())}, input)
	input.Password = ""
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, setMailSettingsView{Settings: settings, Reused: reused})
}

type listMailTemplatesView struct {
	Items []domain.MailTemplate `json:"items"`
}

func listMailTemplatesRoute(r *routes.Blueprint, h *handler) {
	r.Get("/email/templates", "", h.listMailTemplatesHandler,
		routing.JSON[listMailTemplatesView](200),
	)
}

func (server *handler) listMailTemplatesHandler(w http.ResponseWriter, request *http.Request) {
	items, err := server.notifications.ListMailTemplates(request.Context(), httpboundary.Principal(request))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, listMailTemplatesView{Items: items})
}

type setMailTemplateView struct {
	Template domain.MailTemplate `json:"template"`
	Reused   bool                `json:"reused"`
}

func setMailTemplateRoute(r *routes.Blueprint, h *handler) {
	r.Put("/email/templates/{eventKind}/{locale}", "", h.setMailTemplateHandler,
		routing.Body[control.MailTemplateChange](),
		routing.JSON[setMailTemplateView](200),
		routing.Idempotency(),
	)
}

func (server *handler) setMailTemplateHandler(w http.ResponseWriter, request *http.Request) {
	var input control.MailTemplateChange
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	item, reused, err := server.notifications.SetMailTemplate(request.Context(), httpboundary.Principal(request), command,
		request.PathValue("eventKind"), request.PathValue("locale"), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, setMailTemplateView{Template: item, Reused: reused})
}

type resetMailTemplateView struct {
	Template domain.MailTemplate `json:"template"`
	Reused   bool                `json:"reused"`
}

func resetMailTemplateRoute(r *routes.Blueprint, h *handler) {
	r.Delete("/email/templates/{eventKind}/{locale}", "", h.resetMailTemplateHandler,
		routing.JSON[resetMailTemplateView](200),
		routing.Idempotency(),
	)
}

func (server *handler) resetMailTemplateHandler(w http.ResponseWriter, request *http.Request) {
	command, err := httpboundary.CommandFromRequest(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	item, reused, err := server.notifications.ResetMailTemplate(request.Context(), httpboundary.Principal(request), command,
		request.PathValue("eventKind"), request.PathValue("locale"))
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, resetMailTemplateView{Template: item, Reused: reused})
}

type createWebhookView struct {
	Webhook domain.WebhookEndpoint `json:"webhook"`
	Reused  bool                   `json:"reused"`
}

func createWebhookRoute(r *routes.Blueprint, h *handler) {
	r.Post("/webhooks", "", h.createWebhookHandler,
		routing.Body[control.WebhookCreate](),
		routing.JSON[createWebhookView](200, 201),
		routing.Idempotency(),
	)
}

func (server *handler) createWebhookHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "settings:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input control.WebhookCreate
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	endpoint, reused, err := server.notifications.CreateWebhook(request.Context(), httpboundary.Principal(request),
		control.Command{Key: key, RequestID: httpboundary.RequestID(request.Context())}, input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	status := http.StatusCreated
	if reused {
		status = http.StatusOK
	}
	httpboundary.WriteJSON(w, status, createWebhookView{Webhook: endpoint, Reused: reused})
}

type setWebhookStateView struct {
	Webhook domain.WebhookEndpoint `json:"webhook"`
	Reused  bool                   `json:"reused"`
}

func setWebhookStateRoute(r *routes.Blueprint, h *handler) {
	r.Post("/webhooks/{webhookID}/state", "", h.setWebhookStateHandler,
		routing.Body[control.WebhookState](),
		routing.JSON[setWebhookStateView](200),
		routing.Idempotency(),
	)
}

func (server *handler) setWebhookStateHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "settings:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input control.WebhookState
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	endpoint, reused, err := server.notifications.SetWebhookEnabled(request.Context(), httpboundary.Principal(request),
		control.Command{Key: key, RequestID: httpboundary.RequestID(request.Context())}, request.PathValue("webhookID"), input)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, setWebhookStateView{Webhook: endpoint, Reused: reused})
}
