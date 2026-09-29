package system

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"fmt"
	"net/http"
	"time"

	"github.com/Ithildur/EiluneKit/http/routes"
	"github.com/Ithildur/virtoka/internal/domain"
	"github.com/Ithildur/virtoka/internal/panel/httpboundary"
	"github.com/Ithildur/virtoka/internal/panel/routing"
	"github.com/Ithildur/virtoka/internal/panel/store"
	"github.com/invopop/jsonschema"
)

type settingUpdate struct {
	Value            json.RawMessage `json:"value"`
	ExpectedRevision uint64          `json:"expected_revision"`
}

type settingsView struct {
	Settings []domain.SystemSetting `json:"settings"`
}

type appearanceView store.Appearance

type appearanceImage string

func (appearanceImage) JSONSchema() *jsonschema.Schema {
	return &jsonschema.Schema{Type: "string", Format: "binary"}
}

func appearanceRoute(r *routes.Blueprint, h *handler) {
	r.Get("/appearance", "", h.appearanceHandler, routes.Auth(routes.AuthPublic),
		routing.JSON[appearanceView](200),
		routing.Empty(http.StatusNotModified),
	)
	r.Get("/appearance/{asset}", "", h.appearanceImageHandler, routes.Auth(routes.AuthPublic),
		routes.Respond("200", routes.Response{Description: "Site logo or browser icon.", Content: routes.Content{
			"image/png":  routes.SchemaOf[appearanceImage](""),
			"image/jpeg": routes.SchemaOf[appearanceImage](""),
		}}),
		routing.Empty(http.StatusNotModified),
		routing.Query("hash"),
	)
}

func (server *handler) appearanceHandler(w http.ResponseWriter, request *http.Request) {
	snapshot, err := server.Responder.Store.Appearance(request.Context())
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	body, err := jsonv2.Marshal(snapshot)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Del("Pragma")
	w.Header().Set("ETag", fmt.Sprintf(`"%x"`, sha256.Sum256(body)))
	http.ServeContent(w, request, "", time.Time{}, bytes.NewReader(body))
}

func (server *handler) appearanceImageHandler(w http.ResponseWriter, request *http.Request) {
	snapshot, err := server.Responder.Store.Appearance(request.Context())
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	asset := request.PathValue("asset")
	image, exists := snapshot.Image(asset)
	if !exists || (asset == "logo" && request.URL.Query().Has("hash") && request.URL.Query().Get("hash") != image.Hash) {
		server.WriteError(w, request, store.ErrNotFound)
		return
	}
	w.Header().Set("Content-Type", image.MediaType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=0, must-revalidate")
	if asset == "favicon" {
		w.Header().Set("Cache-Control", "public, max-age=86400")
	} else if request.URL.Query().Has("hash") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	w.Header().Del("Pragma")
	w.Header().Set("ETag", `"`+image.Hash+`"`)
	http.ServeContent(w, request, "", time.Time{}, bytes.NewReader(image.Content))
}

func settingsRoute(r *routes.Blueprint, h *handler) {
	r.Get("/settings", "", h.settingsHandler,
		routing.JSON[settingsView](200),
	)
}

func (server *handler) settingsHandler(w http.ResponseWriter, request *http.Request) {
	if err := requireSettingsRead(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	settings, err := server.Responder.Store.ListSystemSettings(request.Context())
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	for index := range settings {
		settings[index] = imageSettingURL(settings[index])
	}
	httpboundary.WriteJSON(w, http.StatusOK, settingsView{Settings: settings})
}

func statusRoute(r *routes.Blueprint, h *handler) {
	r.Get("/status", "", h.statusHandler, routing.JSON[domain.PlatformStatus](200))
}

func (server *handler) statusHandler(w http.ResponseWriter, request *http.Request) {
	if err := requireSettingsRead(request); err != nil {
		server.WriteError(w, request, err)
		return
	}
	status, err := server.Responder.Store.PlatformStatus(request.Context())
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, status)
}

func requireSettingsRead(request *http.Request) error {
	if err := httpboundary.RequireScope(request, "settings:read"); err != nil {
		return err
	}
	return httpboundary.RequireRole(request, "administrator", "operator", "viewer")
}

type updateSettingView struct {
	Setting domain.SystemSetting `json:"setting"`
	Reused  bool                 `json:"reused"`
}

type virtualizationSettingsUpdate struct {
	Virtualization *settingUpdate `json:"virtualization,omitempty"`
	KSM            *settingUpdate `json:"ksm,omitempty"`
}

type virtualizationSettingsView struct {
	Virtualization *domain.SystemSetting `json:"virtualization,omitempty"`
	KSM            *domain.SystemSetting `json:"ksm,omitempty"`
	Reused         bool                  `json:"reused"`
}

func updateVirtualizationSettingsRoute(r *routes.Blueprint, h *handler) {
	r.Patch("/virtualization-settings", "", h.updateVirtualizationSettingsHandler,
		routing.Body[virtualizationSettingsUpdate](), routing.JSON[virtualizationSettingsView](200), routing.Idempotency())
}

func (server *handler) updateVirtualizationSettingsHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "settings:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if err := httpboundary.RequireRole(request, "administrator"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input virtualizationSettingsUpdate
	if err := httpboundary.DecodeJSON(request, &input); err != nil {
		server.WriteError(w, request, err)
		return
	}
	if input.Virtualization == nil && input.KSM == nil {
		server.WriteError(w, request, fmt.Errorf("%w: no settings supplied", store.ErrInvalid))
		return
	}
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var result virtualizationSettingsView
	err = server.Responder.Store.Write(request.Context(), func(tx *store.PlatformTx) error {
		commandInput, err := jsonv2.Marshal(input)
		if err != nil {
			return err
		}
		receipt, err := tx.CommandReceipt(request.Context(), store.CommandRequest{PrincipalID: httpboundary.Principal(request).ID, Method: "PATCH", Scope: "/api/v1/system/virtualization-settings", Key: key, Input: commandInput, ExpiresAt: time.Now().UTC().Add(7 * 24 * time.Hour)})
		if err != nil {
			return err
		}
		if receipt.Reused {
			if err := jsonv2.Unmarshal(receipt.Response, &result); err != nil {
				return err
			}
			result.Reused = true
			return nil
		}
		for _, entry := range []struct {
			key    string
			input  *settingUpdate
			output **domain.SystemSetting
		}{{"virtualization_defaults", input.Virtualization, &result.Virtualization}, {"ksm_enabled", input.KSM, &result.KSM}} {
			if entry.input == nil {
				continue
			}
			setting, updateErr := tx.UpdateSystemSetting(request.Context(), entry.key, entry.input.ExpectedRevision, entry.input.Value, httpboundary.Principal(request).ID)
			err = updateErr
			if err != nil {
				return err
			}
			*entry.output = &setting
			before, _ := jsonv2.Marshal(map[string]uint64{"revision": entry.input.ExpectedRevision})
			after, _ := jsonv2.Marshal(entry.output)
			_, err = tx.AppendAudit(request.Context(), store.AuditCreate{RequestID: httpboundary.RequestID(request.Context()), Actor: domain.PrincipalRef{Kind: httpboundary.Principal(request).Kind, ID: httpboundary.Principal(request).ID, Role: httpboundary.Principal(request).Role}, Action: "system_setting.update", Resource: domain.ResourceRef{Kind: domain.ResourceKindSystemSetting, ID: entry.key}, Before: before, After: after, Result: domain.AuditSucceeded})
			if err != nil {
				return err
			}
		}
		response, err := jsonv2.Marshal(result)
		if err != nil {
			return err
		}
		return tx.CommitCommand(request.Context(), receipt, 200, response)
	})
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, result)
}

func updateSettingRoute(r *routes.Blueprint, h *handler) {
	r.Patch("/settings/{key}", "", h.updateSettingHandler,
		routing.Body[settingUpdate](),
		routing.JSON[updateSettingView](200),
		routing.Idempotency(),
	)
}

func (server *handler) updateSettingHandler(w http.ResponseWriter, request *http.Request) {
	if err := httpboundary.RequireScope(request, "settings:write"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	settingKey := request.PathValue("key")
	if settingKey == "emergency_dual_control" {
		if err := httpboundary.RequireRole(request, "administrator"); err != nil {
			server.WriteError(w, request, err)
			return
		}
		if !httpboundary.Principal(request).HasActionAuthentication(time.Now().UTC(), 10*time.Minute) {
			server.WriteError(w, request, httpboundary.Error{Code: httpboundary.HTTPErrorRecentAuthenticationRequired,
				Message: "recent browser authentication is required", Status: http.StatusForbidden})
			return
		}
	} else if settingKey == "site_name" || settingKey == "site_logo" || settingKey == "site_favicon" || settingKey == "accent_rgb" || settingKey == "panel_timezone" || settingKey == "ksm_enabled" || settingKey == "traffic_policy_defaults" || settingKey == "virtualization_defaults" || settingKey == "remote_vnc_enabled" {
		if err := httpboundary.RequireRole(request, "administrator"); err != nil {
			server.WriteError(w, request, err)
			return
		}
	} else if err := httpboundary.RequireRole(request, "administrator", "operator"); err != nil {
		server.WriteError(w, request, err)
		return
	}
	var input settingUpdate
	var decodeErr error
	if settingKey == "site_logo" || settingKey == "site_favicon" {
		decodeErr = httpboundary.DecodeJSONWithStringLimit(request, &input, 350_000)
	} else {
		decodeErr = httpboundary.DecodeJSON(request, &input)
	}
	if decodeErr != nil {
		server.WriteError(w, request, decodeErr)
		return
	}
	key, err := httpboundary.IdempotencyKey(request)
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	var setting domain.SystemSetting
	reused := false
	err = server.Responder.Store.Write(request.Context(), func(tx *store.PlatformTx) error {
		commandInput, err := json.Marshal(input)
		if err != nil {
			return err
		}
		if settingKey == "site_logo" || settingKey == "site_favicon" {
			var image string
			if err := jsonv2.Unmarshal(input.Value, &image); err != nil {
				return fmt.Errorf("%w: image value must be a string", store.ErrInvalid)
			}
			// Receipts and audit entries retain identity and revisions, not image payloads.
			commandInput, err = jsonv2.Marshal(struct {
				Digest           string `json:"digest"`
				ExpectedRevision uint64 `json:"expected_revision"`
			}{fmt.Sprintf("%x", sha256.Sum256([]byte(image))), input.ExpectedRevision})
			if err != nil {
				return err
			}
		}
		receipt, err := tx.CommandReceipt(request.Context(), store.CommandRequest{
			PrincipalID: httpboundary.Principal(request).ID, Method: "PATCH",
			Scope: "/api/v1/system/settings/" + settingKey,
			Key:   key, Input: commandInput, ExpiresAt: time.Now().UTC().Add(7 * 24 * time.Hour),
		})
		if err != nil {
			return err
		}
		if receipt.Reused {
			reused = true
			return json.Unmarshal(receipt.Response, &setting)
		}
		setting, err = tx.UpdateSystemSetting(request.Context(), settingKey, input.ExpectedRevision, input.Value, httpboundary.Principal(request).ID)
		if err != nil {
			return err
		}
		setting = imageSettingURL(setting)
		before, _ := json.Marshal(map[string]uint64{"revision": input.ExpectedRevision})
		after, _ := json.Marshal(setting)
		_, err = tx.AppendAudit(request.Context(), store.AuditCreate{
			RequestID: httpboundary.RequestID(request.Context()),
			Actor:     domain.PrincipalRef{Kind: httpboundary.Principal(request).Kind, ID: httpboundary.Principal(request).ID, Role: httpboundary.Principal(request).Role},
			Action:    "system_setting.update", Resource: domain.ResourceRef{Kind: domain.ResourceKindSystemSetting, ID: setting.Key},
			Before: before, After: after, Result: domain.AuditSucceeded,
		})
		if err != nil {
			return err
		}
		response, err := json.Marshal(setting)
		if err != nil {
			return err
		}
		return tx.CommitCommand(request.Context(), receipt, 200, response)
	})
	if err != nil {
		server.WriteError(w, request, err)
		return
	}
	httpboundary.WriteJSON(w, http.StatusOK, updateSettingView{Setting: setting, Reused: reused})
}

func imageSettingURL(setting domain.SystemSetting) domain.SystemSetting {
	if setting.Key != "site_logo" && setting.Key != "site_favicon" {
		return setting
	}
	if string(setting.Value) != `""` {
		asset := "logo"
		if setting.Key == "site_favicon" {
			asset = "favicon"
		}
		setting.Value, _ = jsonv2.Marshal(fmt.Sprintf("/api/v1/system/appearance/%s?v=%d", asset, setting.Revision))
	}
	return setting
}
