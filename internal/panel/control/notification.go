package control

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/outbound"
	"github.com/Ithildur/virtoka/internal/panel/store"
)

// NotificationService owns auditable webhook configuration, not delivery.
type NotificationService struct {
	store *store.Platform
	now   func() time.Time
}

// WebhookCreate is the public configuration contract. Secret is caller-
// generated base64url and is never returned or persisted in plaintext.
type WebhookCreate struct {
	Name       string   `json:"name"`
	URL        string   `json:"url"`
	EventKinds []string `json:"event_kinds"`
	Secret     string   `json:"secret"`
}

// WebhookState changes only delivery eligibility.
type WebhookState struct {
	Enabled bool `json:"enabled"`
}

// MailSettingsChange configures the built-in mail delivery engine. An empty
// password preserves the currently stored encrypted credential.
type MailSettingsChange struct {
	Driver     domain.MailDriver  `json:"driver"`
	Host       string             `json:"host"`
	Port       uint16             `json:"port"`
	FromEmail  string             `json:"from_email"`
	FromName   string             `json:"from_name"`
	Username   string             `json:"username"`
	Password   string             `json:"password,omitempty"`
	TLSMode    domain.MailTLSMode `json:"tls_mode"`
	EventKinds []string           `json:"event_kinds"`
}

type MailTemplateChange struct {
	Subject string `json:"subject"`
	Body    string `json:"body"`
}

type MailPreferenceChange struct {
	Locale             string   `json:"locale"`
	DisabledEventKinds []string `json:"disabled_event_kinds"`
}

// NewNotificationService constructs the narrow webhook configuration service.
func NewNotificationService(platform *store.Platform) (*NotificationService, error) {
	if platform == nil {
		return nil, fmt.Errorf("notification store is required")
	}
	return &NotificationService{store: platform, now: time.Now}, nil
}

// ListWebhooks returns no HMAC material.
func (service *NotificationService) ListWebhooks(ctx context.Context, actor domain.AuthPrincipal) ([]domain.WebhookEndpoint, error) {
	if !actor.HasScope("settings:read") || actor.Role != domain.RoleAdministrator && actor.Role != domain.RoleOperator && actor.Role != domain.RoleSupport && actor.Role != domain.RoleViewer {
		return nil, ErrForbidden
	}
	return service.store.ListWebhookEndpoints(ctx)
}

// GetMailSettings returns no SMTP password material.
func (service *NotificationService) GetMailSettings(ctx context.Context, actor domain.AuthPrincipal) (domain.MailSettings, error) {
	if !actor.HasScope("settings:read") || actor.Role != domain.RoleAdministrator && actor.Role != domain.RoleOperator && actor.Role != domain.RoleSupport && actor.Role != domain.RoleViewer {
		return domain.MailSettings{}, ErrForbidden
	}
	return service.store.GetMailSettings(ctx)
}

// SetMailSettings stores SMTP credentials encrypted and audits only non-secret
// configuration fields.
func (service *NotificationService) SetMailSettings(ctx context.Context, actor domain.AuthPrincipal,
	command Command, input MailSettingsChange) (domain.MailSettings, bool, error) {
	if !actor.HasScope("settings:write") || actor.Role != domain.RoleAdministrator && actor.Role != domain.RoleOperator {
		return domain.MailSettings{}, false, ErrForbidden
	}
	if command.RequestID == "" || command.Key == "" {
		return domain.MailSettings{}, false, ErrValidation
	}
	// Command receipts persist only the digest, not this input. The password
	// must participate so a changed credential cannot replay an old success.
	rawInput, err := json.Marshal(input)
	if err != nil {
		return domain.MailSettings{}, false, err
	}
	defer clear(rawInput)
	password := []byte(input.Password)
	defer clear(password)
	var settings domain.MailSettings
	reused := false
	err = service.store.Write(ctx, func(tx *store.PlatformTx) error {
		receipt, err := tx.CommandReceipt(ctx, store.CommandRequest{PrincipalID: actor.ID,
			Method: "PUT", Scope: "/api/v1/notifications/email", Key: command.Key,
			Input: rawInput, ExpiresAt: service.now().UTC().Add(7 * 24 * time.Hour)})
		if err != nil {
			return err
		}
		if receipt.Reused {
			reused = true
			return json.Unmarshal(receipt.Response, &settings)
		}
		before, err := tx.GetMailSettings(ctx)
		if err != nil {
			return err
		}
		settings, err = tx.SetMailSettings(ctx, store.MailSettingsUpdate{
			Driver: input.Driver, Host: input.Host, Port: input.Port,
			FromEmail: input.FromEmail, FromName: input.FromName, Username: input.Username,
			Password: password, TLSMode: input.TLSMode, EventKinds: input.EventKinds,
		})
		if err != nil {
			return err
		}
		before.HasPassword = false
		after := settings
		after.HasPassword = false
		before.SupportedEventKinds = nil
		after.SupportedEventKinds = nil
		beforeJSON, _ := json.Marshal(before)
		afterJSON, _ := json.Marshal(after)
		if _, err := tx.AppendAudit(ctx, store.AuditCreate{RequestID: command.RequestID,
			Actor: principalRef(actor), Action: "mail.settings.change",
			Resource: domain.ResourceRef{Kind: domain.ResourceKindSystemSetting, ID: "email"},
			Before:   beforeJSON, After: afterJSON, Result: domain.AuditSucceeded}); err != nil {
			return err
		}
		response, err := json.Marshal(settings)
		if err != nil {
			return err
		}
		return tx.CommitCommand(ctx, receipt, 200, response)
	})
	return settings, reused, err
}

func (service *NotificationService) ListMailTemplates(ctx context.Context, actor domain.AuthPrincipal) ([]domain.MailTemplate, error) {
	if !actor.HasScope("settings:read") || actor.Role != domain.RoleAdministrator && actor.Role != domain.RoleOperator && actor.Role != domain.RoleViewer {
		return nil, ErrForbidden
	}
	return service.store.ListMailTemplates(ctx)
}

func (service *NotificationService) SetMailTemplate(ctx context.Context, actor domain.AuthPrincipal, command Command,
	eventKind, locale string, input MailTemplateChange) (domain.MailTemplate, bool, error) {
	if !actor.HasScope("settings:write") || actor.Role != domain.RoleAdministrator && actor.Role != domain.RoleOperator {
		return domain.MailTemplate{}, false, ErrForbidden
	}
	if command.Key == "" || command.RequestID == "" {
		return domain.MailTemplate{}, false, ErrValidation
	}
	return runCommand(ctx, &ManagementService{store: service.store, now: service.now}, actor, command, "PUT",
		"/api/v1/notifications/email/templates/"+eventKind+"/"+locale, input, 200,
		func(tx *store.PlatformTx) (domain.MailTemplate, error) {
			before, err := storeTemplate(ctx, tx, eventKind, locale)
			if err != nil {
				return domain.MailTemplate{}, err
			}
			after, err := tx.SetMailTemplateOverride(ctx, eventKind, locale, input.Subject, input.Body, actor.ID)
			if err != nil {
				return domain.MailTemplate{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "mail.template.change",
				domain.ResourceRef{Kind: domain.ResourceKindSystemSetting, ID: "mail-template:" + eventKind + ":" + locale}, before, after); err != nil {
				return domain.MailTemplate{}, err
			}
			return after, nil
		})
}

func (service *NotificationService) ResetMailTemplate(ctx context.Context, actor domain.AuthPrincipal, command Command,
	eventKind, locale string) (domain.MailTemplate, bool, error) {
	if !actor.HasScope("settings:write") || actor.Role != domain.RoleAdministrator && actor.Role != domain.RoleOperator {
		return domain.MailTemplate{}, false, ErrForbidden
	}
	if command.Key == "" || command.RequestID == "" {
		return domain.MailTemplate{}, false, ErrValidation
	}
	return runCommand(ctx, &ManagementService{store: service.store, now: service.now}, actor, command, "DELETE",
		"/api/v1/notifications/email/templates/"+eventKind+"/"+locale, map[string]any{}, 200,
		func(tx *store.PlatformTx) (domain.MailTemplate, error) {
			before, err := storeTemplate(ctx, tx, eventKind, locale)
			if err != nil {
				return domain.MailTemplate{}, err
			}
			after, err := tx.DeleteMailTemplateOverride(ctx, eventKind, locale)
			if err != nil {
				return domain.MailTemplate{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "mail.template.reset",
				domain.ResourceRef{Kind: domain.ResourceKindSystemSetting, ID: "mail-template:" + eventKind + ":" + locale}, before, after); err != nil {
				return domain.MailTemplate{}, err
			}
			return after, nil
		})
}

func storeTemplate(ctx context.Context, tx *store.PlatformTx, eventKind, locale string) (domain.MailTemplate, error) {
	items, err := tx.ListMailTemplates(ctx)
	if err != nil {
		return domain.MailTemplate{}, err
	}
	for _, item := range items {
		if item.EventKind == eventKind && item.Locale == locale {
			return item, nil
		}
	}
	return domain.MailTemplate{}, store.ErrNotFound
}

func (service *NotificationService) GetMailPreference(ctx context.Context, actor domain.AuthPrincipal, userID domain.UserID) (domain.MailPreference, error) {
	if actor.Kind == domain.PrincipalKindAPIToken || userID == "" {
		return domain.MailPreference{}, ErrForbidden
	}
	if actor.Role == domain.RoleUser && actor.ID != string(userID) || actor.Role != domain.RoleUser && actor.Role != domain.RoleAdministrator && actor.Role != domain.RoleOperator && actor.Role != domain.RoleSupport && actor.Role != domain.RoleViewer {
		return domain.MailPreference{}, ErrForbidden
	}
	return service.store.GetMailPreference(ctx, userID)
}

func (service *NotificationService) SetMailPreference(ctx context.Context, actor domain.AuthPrincipal, command Command,
	userID domain.UserID, input MailPreferenceChange) (domain.MailPreference, bool, error) {
	if actor.Kind != domain.PrincipalKindUser || command.Key == "" || command.RequestID == "" || userID == "" {
		return domain.MailPreference{}, false, ErrForbidden
	}
	if actor.ID != string(userID) && actor.Role != domain.RoleAdministrator {
		return domain.MailPreference{}, false, ErrForbidden
	}
	return runCommand(ctx, &ManagementService{store: service.store, now: service.now}, actor, command, "PUT",
		"/api/v1/users/"+string(userID)+"/notifications", input, 200,
		func(tx *store.PlatformTx) (domain.MailPreference, error) {
			before, err := tx.GetMailPreference(ctx, userID)
			if err != nil {
				return domain.MailPreference{}, err
			}
			after, err := tx.SetMailPreference(ctx, userID, input.Locale, input.DisabledEventKinds)
			if err != nil {
				return domain.MailPreference{}, err
			}
			if err := auditMutation(ctx, tx, actor, command.RequestID, "user.mail_preference.change",
				domain.ResourceRef{Kind: domain.ResourceKindUser, ID: string(userID)}, before, after); err != nil {
				return domain.MailPreference{}, err
			}
			return after, nil
		})
}

// CreateWebhook encrypts a caller-retained HMAC secret and stores an exact
// idempotent non-secret response.
func (service *NotificationService) CreateWebhook(ctx context.Context, actor domain.AuthPrincipal, command Command, input WebhookCreate) (domain.WebhookEndpoint, bool, error) {
	if actor.Role != domain.RoleAdministrator && actor.Role != domain.RoleOperator {
		return domain.WebhookEndpoint{}, false, ErrForbidden
	}
	canonicalURL, err := outbound.ValidatePublicHTTPSURL(input.URL)
	if err != nil {
		return domain.WebhookEndpoint{}, false, ErrValidation
	}
	secret, err := base64.RawURLEncoding.DecodeString(input.Secret)
	if err != nil || len(secret) < 32 || len(secret) > 128 {
		return domain.WebhookEndpoint{}, false, ErrValidation
	}
	defer clear(secret)
	input.URL = canonicalURL
	rawInput, err := json.Marshal(input)
	if err != nil {
		return domain.WebhookEndpoint{}, false, err
	}
	var endpoint domain.WebhookEndpoint
	reused := false
	err = service.store.Write(ctx, func(tx *store.PlatformTx) error {
		receipt, err := tx.CommandReceipt(ctx, store.CommandRequest{PrincipalID: actor.ID,
			Method: "POST", Scope: "/api/v1/notifications/webhooks", Key: command.Key,
			Input: rawInput, ExpiresAt: service.now().UTC().Add(7 * 24 * time.Hour)})
		if err != nil {
			return err
		}
		if receipt.Reused {
			reused = true
			return json.Unmarshal(receipt.Response, &endpoint)
		}
		endpoint, err = tx.CreateWebhookEndpoint(ctx, store.WebhookEndpointCreate{
			Name: input.Name, URL: canonicalURL, EventKinds: input.EventKinds, Secret: secret,
		})
		if err != nil {
			return err
		}
		after, _ := json.Marshal(map[string]any{"id": endpoint.ID, "name": endpoint.Name,
			"url": endpoint.URL, "event_kinds": endpoint.EventKinds, "enabled": endpoint.Enabled})
		if _, err := tx.AppendAudit(ctx, store.AuditCreate{RequestID: command.RequestID,
			Actor: principalRef(actor), Action: "webhook.create",
			Resource: domain.ResourceRef{Kind: domain.ResourceKindSystemSetting, ID: endpoint.ID},
			After:    after, Result: domain.AuditSucceeded}); err != nil {
			return err
		}
		response, err := json.Marshal(endpoint)
		if err != nil {
			return err
		}
		return tx.CommitCommand(ctx, receipt, 201, response)
	})
	return endpoint, reused, err
}

// SetWebhookEnabled makes disablement explicit and auditable.
func (service *NotificationService) SetWebhookEnabled(ctx context.Context, actor domain.AuthPrincipal, command Command,
	id string, input WebhookState) (domain.WebhookEndpoint, bool, error) {
	if actor.Role != domain.RoleAdministrator && actor.Role != domain.RoleOperator || id == "" {
		return domain.WebhookEndpoint{}, false, ErrForbidden
	}
	rawInput, _ := json.Marshal(input)
	var endpoint domain.WebhookEndpoint
	reused := false
	err := service.store.Write(ctx, func(tx *store.PlatformTx) error {
		receipt, err := tx.CommandReceipt(ctx, store.CommandRequest{PrincipalID: actor.ID,
			Method: "POST", Scope: "/api/v1/notifications/webhooks/" + id + "/state",
			Key: command.Key, Input: rawInput, ExpiresAt: service.now().UTC().Add(7 * 24 * time.Hour)})
		if err != nil {
			return err
		}
		if receipt.Reused {
			reused = true
			return json.Unmarshal(receipt.Response, &endpoint)
		}
		endpoint, err = tx.SetWebhookEndpointEnabled(ctx, id, input.Enabled)
		if err != nil {
			return err
		}
		after, _ := json.Marshal(map[string]bool{"enabled": endpoint.Enabled})
		if _, err := tx.AppendAudit(ctx, store.AuditCreate{RequestID: command.RequestID,
			Actor: principalRef(actor), Action: "webhook.state",
			Resource: domain.ResourceRef{Kind: domain.ResourceKindSystemSetting, ID: id},
			After:    after, Result: domain.AuditSucceeded}); err != nil {
			return err
		}
		response, err := json.Marshal(endpoint)
		if err != nil {
			return err
		}
		return tx.CommitCommand(ctx, receipt, 200, response)
	})
	return endpoint, reused, err
}
